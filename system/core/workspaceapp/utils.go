package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"slices"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
	"app.modules/internal/logging"
)

// IsSeatExist 席番号1～max-seatsの席かどうかを判定。tx が nil でなければトランザクション内で設定を読む。
func (app *WorkspaceApp) IsSeatExist(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error) {
	realtimeConstants, err := app.Repository.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return false, fmt.Errorf("in ReadSystemConstantsConfig: %w", err)
	}
	if isMemberSeat {
		return 1 <= seatID && seatID <= realtimeConstants.MemberMaxSeats, nil
	} else {
		return 1 <= seatID && seatID <= realtimeConstants.MaxSeats, nil
	}
}

// IfSeatVacant 席番号がseatIDの席が空いているかどうか。
func (app *WorkspaceApp) IfSeatVacant(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error) {
	_, err := app.Repository.ReadSeat(ctx, tx, seatID, isMemberSeat)
	if err != nil {
		if status.Code(err) == codes.NotFound { // その座席のドキュメントは存在しない
			// maxSeats以内かどうか
			isExist, err := app.IsSeatExist(ctx, tx, seatID, isMemberSeat)
			if err != nil {
				return false, fmt.Errorf("in IsSeatExist: %w", err)
			}
			return isExist, nil
		}
		return false, fmt.Errorf("in ReadSeat: %w", err)
	}
	// ここまで来ると指定された番号の席が使われてるということ
	return false, nil
}

// readUserIfRegistered は処理中の本人のユーザー文書を返す。未登録なら false を返す。
func (app *WorkspaceApp) readUserIfRegistered(ctx context.Context, tx *firestore.Transaction) (repository.UserDoc, bool, error) {
	user, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return repository.UserDoc{}, false, nil
		}
		return repository.UserDoc{}, false, fmt.Errorf("in ReadUser: %w", err)
	}
	return user, true, nil
}

// defaultWorkMin は、時間の指定がない入室の作業時間（分）を返す。
func (app *WorkspaceApp) defaultWorkMin(user repository.UserDoc) int {
	if user.DefaultStudyMin == 0 {
		return app.Configs.Constants.DefaultWorkTimeMin
	}
	return user.DefaultStudyMin
}

// IsUserInRoom 登録済みかに関わらず、そのユーザーがルーム内にいるかを返す。
//
// トランザクション内で検索するため、判定からコミットまでに本人の席が変わった場合（未入室から入室した場合を含む）は
// トランザクションが再試行される。「未入室」の判定も「入室中」の判定も、コミット時点の状態と一致する。
func (app *WorkspaceApp) IsUserInRoom(ctx context.Context, tx *firestore.Transaction, userID string) (isInMemberRoom bool, isInGeneralRoom bool, returnErr error) {
	isInMemberRoom = true
	isInGeneralRoom = true
	if _, err := app.Repository.ReadSeatWithUserID(ctx, tx, userID, true); err != nil {
		if status.Code(err) == codes.NotFound {
			isInMemberRoom = false
		} else {
			return false, false, fmt.Errorf("in ReadSeatWithUserID: %w", err)
		}
	}
	if _, err := app.Repository.ReadSeatWithUserID(ctx, tx, userID, false); err != nil {
		if status.Code(err) == codes.NotFound {
			isInGeneralRoom = false
		} else {
			return false, false, fmt.Errorf("in ReadSeatWithUserID: %w", err)
		}
	}
	if isInGeneralRoom && isInMemberRoom {
		return false, false, errors.New("isInGeneralRoom && isInMemberRoom")
	}
	return isInMemberRoom, isInGeneralRoom, nil
}

func (app *WorkspaceApp) CreateUser(ctx context.Context, tx *firestore.Transaction) error {
	slog.Info(utils.NameOf(app.CreateUser))
	userData := repository.UserDoc{
		DailyTotalStudySec: 0,
		TotalStudySec:      0,
		RegistrationDate:   app.currentTime(),
	}
	if err := app.Repository.CreateUser(ctx, tx, app.ProcessedUserID, userData); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (app *WorkspaceApp) GetLiveChatPosition(ctx context.Context) (repository.LiveChatPosition, error) {
	position, err := app.Repository.ReadLiveChatPosition(ctx)
	if err != nil {
		return repository.LiveChatPosition{}, fmt.Errorf("read live chat position: %w", err)
	}
	return position, nil
}

func (app *WorkspaceApp) SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error {
	if err := app.Repository.UpdateLiveChatPosition(ctx, position); err != nil {
		return fmt.Errorf("update live chat position: %w", err)
	}
	return nil
}

// markBotActiveTimeout は、動いていることの記録1回の期限。記録が詰まっても、チャットの再試行や停止を長く待たせない。
const markBotActiveTimeout = 10 * time.Second

// MarkBotActive は、取得位置を保存しない回にも、Bot が動いていることを配信監視へ伝える。
// 書けなくても Bot の処理には影響しないため、ログにだけ残す。
func (app *WorkspaceApp) MarkBotActive(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, markBotActiveTimeout)
	defer cancel()
	if err := app.Repository.MarkBotActive(ctx); err != nil {
		slog.WarnContext(ctx, "failed to mark the bot active", logging.ErrorClassAttrs("mark_active_failed", err)...)
	}
}

// CurrentSeat はユーザーが現在座っている席を返す。IsUserInRoom と同じくトランザクション内で検索する。
func (app *WorkspaceApp) CurrentSeat(ctx context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (repository.SeatDoc, error) {
	seat, err := app.Repository.ReadSeatWithUserID(ctx, tx, userID, isMemberSeat)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return repository.SeatDoc{}, studyspaceerror.ErrUserNotInTheRoom
		}
		return repository.SeatDoc{}, fmt.Errorf("in ReadSeatWithUserID: %w", err)
	}
	return seat, nil
}

func (app *WorkspaceApp) UpdateTotalWorkTime(tx *firestore.Transaction, userID string, previousUserDoc *repository.UserDoc, newWorkedTimeSec int, newDailyWorkedTimeSec int, exitDate time.Time) error {
	// 更新前の値。日次処理が前の日の分を0に戻す前の退室でも、前の日の分を当日の値に持ち越さない。
	previousTotalSec := previousUserDoc.TotalStudySec
	previousDailyTotalSec := previousUserDoc.DailyTotalStudySecAt(exitDate)
	// 更新後の値
	newTotalSec := previousTotalSec + newWorkedTimeSec
	newDailyTotalSec := previousDailyTotalSec + newDailyWorkedTimeSec

	// 累計作業時間が減少していないか確認
	if newTotalSec < previousTotalSec {
		return fmt.Errorf("newTotalSec < previousTotalSec ??!! 処理を中断します。userID: %s,newTotalSec: %d, previousTotalSec: %d", userID, newTotalSec, previousTotalSec)
	}

	if err := app.Repository.UpdateUserTotalTime(tx, userID, newTotalSec, newDailyTotalSec); err != nil {
		return fmt.Errorf("in UpdateUserTotalTime: %w", err)
	}
	return nil
}

// isInRoomForLastActive は、utils.LastActiveAt に渡す isInRoom を返す。
// 入退室の時刻で決まる利用者では、席を検索せずに false を返す。
func (app *WorkspaceApp) isInRoomForLastActive(ctx context.Context, tx *firestore.Transaction, userID string, userDoc repository.UserDoc) (bool, error) {
	if !utils.NeedsSeatToTellPresence(userDoc.LastEntered, userDoc.LastExited) {
		return false, nil
	}
	isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, userID)
	if err != nil {
		return false, fmt.Errorf("in IsUserInRoom(): %w", err)
	}
	return isInMemberRoom || isInGeneralRoom, nil
}

// GetUserRealtimeTotalStudyDurations リアルタイムの累積作業時間・当日累積作業時間を返す。
func (app *WorkspaceApp) GetUserRealtimeTotalStudyDurations(ctx context.Context, tx *firestore.Transaction, userID string) (time.Duration, time.Duration, error) {
	// 入室中ならばリアルタイムの作業時間も加算する
	realtimeDuration := time.Duration(0)
	realtimeDailyDuration := time.Duration(0)
	isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed IsUserInRoom: %w", err)
	}
	jstNow := app.currentTime() // 席の検索の後の時刻で計算する
	if isInMemberRoom || isInGeneralRoom {
		// 作業時間を計算
		currentSeat, err := app.CurrentSeat(ctx, tx, userID, isInMemberRoom)
		if err != nil {
			return 0, 0, fmt.Errorf("failed s.CurrentSeat(): %w", err)
		}
		realtimeDuration, err = utils.RealTimeTotalStudyDurationOfSeat(currentSeat, jstNow)
		if err != nil {
			return 0, 0, fmt.Errorf("in RealTimeTotalStudyDurationOfSeat: %w", err)
		}
		realtimeDailyDuration, err = utils.RealTimeDailyTotalStudyDurationOfSeat(currentSeat, jstNow)
		if err != nil {
			return 0, 0, fmt.Errorf("in RealTimeDailyTotalStudyDurationOfSeat: %w", err)
		}
	}

	userData, err := app.Repository.ReadUser(ctx, tx, userID)
	if err != nil {
		return 0, 0, fmt.Errorf("in ReadUser: %w", err)
	}

	// 累計
	totalDuration := realtimeDuration + time.Duration(userData.TotalStudySec)*time.Second

	// 当日の累計
	dailyTotalDuration := realtimeDailyDuration + time.Duration(userData.DailyTotalStudySecAt(jstNow))*time.Second

	return totalDuration, dailyTotalDuration, nil
}

// ExitAllUsersInRoom roomの全てのユーザーを退室させる。
func (app *WorkspaceApp) ExitAllUsersInRoom(ctx context.Context, isMemberRoom bool) error {
	for {
		var seats []repository.SeatDoc
		var err error
		if isMemberRoom {
			seats, err = app.Repository.ReadMemberSeats(ctx)
			if err != nil {
				return fmt.Errorf("in ReadMemberSeats: %w", err)
			}
		} else {
			seats, err = app.Repository.ReadGeneralSeats(ctx)
			if err != nil {
				return fmt.Errorf("in ReadGeneralSeats: %w", err)
			}
		}
		if len(seats) == 0 {
			break
		}
		for _, seatCandidate := range seats {
			txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
				seat, err := app.Repository.ReadSeat(ctx, tx, seatCandidate.SeatID, isMemberRoom)
				if err != nil {
					return fmt.Errorf("in ReadSeat: %w", err)
				}
				app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seatCandidate.UserProfileImageURL, false, false, isMemberRoom)
				userDoc, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
				if err != nil {
					return fmt.Errorf("in ReadUser: %w", err)
				}

				workSegments, err := app.Repository.ReadWorkStateSegmentsBySessionID(ctx, seat.SessionID)
				if err != nil {
					return fmt.Errorf("in ReadWorkStateSegmentsBySessionID: %w", err)
				}

				// 退室処理
				_, err = app.exitRoom(ctx, tx, isMemberRoom, seat, &userDoc, workSegments)
				if err != nil {
					return fmt.Errorf("failed to exitRoom for %s: %w", app.ProcessedUserID, err)
				}
				return nil
			})
			logSeatExitResult(ctx, txErr) // continue with the next seat after a failed transaction
		}
	}
	return nil
}

func logSeatExitResult(ctx context.Context, err error) {
	if err != nil {
		slog.ErrorContext(ctx, "seat exit failed", logging.ErrorClassAttrs("transaction_failed", err)...)
		return
	}
	slog.InfoContext(ctx, "seat exit completed")
}

func (app *WorkspaceApp) ListLiveChatMessages(ctx context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error) {
	page, err := app.LiveChatBot.ListMessages(ctx, position)
	if err != nil {
		return youtubebot.LiveChatPage{}, fmt.Errorf("list live chat messages: %w", err)
	}
	return page, nil
}

// MessageToLiveChat はチャットへ返信する。送信に失敗してもエラーは返さず、オーナーへ知らせる。
// 返信の文には視聴者の表示名や作業名が入るため、オーナーの Discord にも失敗のログにも、返信の文もエラー本文も出さない。
// 知らせるのは、何の処理の返信か・文字数・エラーの種類だけで、連続して失敗しても初報・まとめ・復旧の3種類に抑える。
// LogReplyFailures を呼んだ後は、オーナーへ直接知らせず、同じ項目を ERROR ログに残す。
func (app *WorkspaceApp) MessageToLiveChat(ctx context.Context, message string) {
	app.sendLiveChatReply(ctx, message, app.LiveChatBot.PostMessage)
}

// sendLiveChatReply は返信を投稿し、投稿できたかを返す。失敗は通知かログに残し、呼び出し元の処理は止めない。
func (app *WorkspaceApp) sendLiveChatReply(ctx context.Context, message string, post func(context.Context, string) error) (posted bool) {
	ctx, skipRecorder := youtubebot.WithPostSkipRecorder(ctx)
	err := post(ctx, message)
	if err == nil {
		// 配信が終わっていて投稿しなかったときも PostMessage は nil を返す。投稿できていないため、復旧とは数えない。
		if skipRecorder.Skipped() {
			return false
		}
		if notice := app.replyFailures.succeeded(); notice != "" {
			app.MessageToOwner(ctx, notice)
		}
		return true
	}
	kind := replyKindFromContext(ctx)
	replyLength := utf8.RuneCountInString(message)
	level := slog.LevelWarn
	if app.logReplyFailures {
		level = slog.LevelError
	}
	slog.Log(ctx, level, "live chat reply failed",
		append(logging.ErrorClassAttrs("reply_failed", err), "reply_kind", kind, "reply_length", replyLength)...)
	if app.logReplyFailures {
		return false
	}
	if notice := app.replyFailures.failed(kind, replyLength, logging.ErrorSummary(err)); notice != "" {
		app.MessageToOwner(ctx, notice)
	}
	return false
}

// LogReplyFailures は、返信の失敗の知らせを ERROR ログだけにする。1回の実行ごとに WorkspaceApp を作り直す Lambda が、処理の前に呼ぶ。
// 失敗の数をメモリに持ち越せず、初報・まとめ・復旧に絞れないためである。ERROR ログは error_log_notify_discord がオーナーへ送る。
func (app *WorkspaceApp) LogReplyFailures() {
	app.logReplyFailures = true
}

// LogOwnerMessages は定時バッチの開始前に設定し、MessageToOwner の出力先を実行ログに切り替える。
func (app *WorkspaceApp) LogOwnerMessages() {
	app.logOwnerMessages = true
}

func (app *WorkspaceApp) MessageToOwner(ctx context.Context, message string) {
	if app.logOwnerMessages {
		slog.InfoContext(ctx, message)
		return
	}
	if err := app.alertOwnerBot.SendMessage(ctx, message); err != nil {
		slog.ErrorContext(ctx, "failed to send message to owner", logging.ErrorClassAttrs("delivery_failed", err)...)
	}
	// これが最終連絡手段のため、エラーは返さずログのみ。
}

// MessageToOwnerOrError はOwner通知を行い、通知失敗を呼び出し元へ返す。
// 通知Lambdaのように、配送失敗自体をCloudWatch Alarmで検知したい用途で使う。
func (app *WorkspaceApp) MessageToOwnerOrError(ctx context.Context, message string) error {
	if err := app.alertOwnerBot.SendMessage(ctx, message); err != nil {
		return fmt.Errorf("send message to owner: %w", err)
	}
	return nil
}

func (app *WorkspaceApp) MessageToOwnerWithError(ctx context.Context, message string, argErr error) {
	if err := app.alertOwnerBot.SendMessageWithError(ctx, message, argErr); err != nil {
		slog.ErrorContext(ctx, "failed to send message to owner", logging.ErrorClassAttrs("delivery_failed", err)...)
	}
	// これが最終連絡手段のため、エラーは返さずログのみ。
}

func (app *WorkspaceApp) MessageToModerators(ctx context.Context, message string) error {
	if err := app.alertModeratorsBot.SendMessage(ctx, message); err != nil {
		return fmt.Errorf("send message to moderators: %w", err)
	}
	return nil
}

func (app *WorkspaceApp) LogToModerators(ctx context.Context, logMessage string) error {
	if err := app.logModeratorsBot.SendMessage(ctx, logMessage); err != nil {
		return fmt.Errorf("send moderator log: %w", err)
	}
	return nil
}

// longTimeSittingReadTimeout は、長時間の着席を確認する座席の読み取り1回の期限。応答が止まると読み取りはエラーを返さずに待ち続け、
// 確認が止まったことに誰も気づけないため、期限切れの失敗として知らせる。Bot の停止の期限（cmd/youtube-bot の drainTimeout）にも収まる長さにする。
const longTimeSittingReadTimeout = 20 * time.Second

// CheckLongTimeSitting は、長時間座り続けている利用者の席を移動する。ctx のキャンセルの扱いは OrganizeDBForceMove と同じ。
func (app *WorkspaceApp) CheckLongTimeSitting(ctx context.Context, isMemberRoom bool) error {
	// 全座席のスナップショットをとる（トランザクションなし）
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), longTimeSittingReadTimeout)
	defer cancel()
	var seatsSnapshot []repository.SeatDoc
	var err error
	if isMemberRoom {
		seatsSnapshot, err = app.Repository.ReadMemberSeats(readCtx)
	} else {
		seatsSnapshot, err = app.Repository.ReadGeneralSeats(readCtx)
	}
	if err != nil {
		return fmt.Errorf("failed to read seats: %w", err)
	}

	return app.OrganizeDBForceMove(ctx, seatsSnapshot, isMemberRoom)
}

func (app *WorkspaceApp) GetUserIDsToProcessRP(ctx context.Context) ([]string, error) {
	slog.Info(utils.NameOf(app.GetUserIDsToProcessRP))
	jstNow := app.currentTime()
	// 過去31日以内に入室したことのあるユーザーをクエリ（本当は退室したことのある人も取得したいが、クエリはORに対応してないため無視）
	_31daysAgo := jstNow.AddDate(0, 0, -31)
	iter := app.Repository.GetUsersActiveAfterDate(ctx, _31daysAgo)
	defer iter.Stop()

	var userIDs []string
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return []string{}, fmt.Errorf("in iter.Next(): %w", err)
		}
		userID := doc.Ref.ID
		userIDs = append(userIDs, userID)
	}
	return userIDs, nil
}

// MinAvailableSeatIDForUser 空いている最小の席番号を求める。該当ユーザーの入室上限にかからない、maxSeatID 番以下の席に限定する。
func (app *WorkspaceApp) MinAvailableSeatIDForUser(ctx context.Context, tx *firestore.Transaction, userID string, maxSeatID int, isMemberSeat bool) (int, error) {
	var seats []repository.SeatDoc
	var err error
	if isMemberSeat {
		seats, err = app.Repository.ReadMemberSeats(ctx)
		if err != nil {
			return -1, fmt.Errorf("in ReadMemberSeats(): %w", err)
		}
	} else {
		seats, err = app.Repository.ReadGeneralSeats(ctx)
		if err != nil {
			return -1, fmt.Errorf("in ReadGeneralSeats(): %w", err)
		}
	}

	constants, err := app.Repository.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return -1, fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

	// 使用されている座席番号リストを取得
	var usedSeatIDs []int
	for _, seat := range seats {
		usedSeatIDs = append(usedSeatIDs, seat.SeatID)
	}

	maxSeats := constants.MaxSeats
	if isMemberSeat {
		maxSeats = constants.MemberMaxSeats
	}
	maxSeats = min(maxSeats, maxSeatID)

	// 使用されていない最小の席番号を求める。1から順に探索
	searchingSeatID := 1
	for searchingSeatID <= maxSeats {
		// searchingSeatIDがusedSeatIDsに含まれているか
		isUsed := false
		for _, usedSeatID := range usedSeatIDs {
			if usedSeatID == searchingSeatID {
				isUsed = true
			}
		}
		if !isUsed {
			// 未使用かつ該当ユーザーが入室制限にかからなければ、その席番号を返す
			ifSittingTooMuch, err := app.CheckIfUserSittingTooMuchForSeat(ctx, userID, searchingSeatID, isMemberSeat)
			if err != nil {
				return -1, fmt.Errorf("in CheckIfUserSittingTooMuchForSeat(): %w", err)
			}
			if !ifSittingTooMuch {
				return searchingSeatID, nil
			}
		}
		searchingSeatID += 1
	}
	return -1, studyspaceerror.ErrNoSeatAvailable
}

func (app *WorkspaceApp) DeleteCollectionHistoryBeforeDate(ctx context.Context, date time.Time) (int, int, int, error) {
	// Firestoreでは1回のトランザクションで500件までしか削除できないため、500件ずつ回す
	var numRowsLiveChat, numRowsUserActivity, numRowsOrderHistory int

	// date以前の全てのlive chat history docsをクエリで取得
	for {
		iter := app.Repository.Get500LiveChatHistoryDocIDsBeforeDate(ctx, date)
		count, err := app.DeleteIteratorDocs(ctx, iter)
		numRowsLiveChat += count
		if err != nil {
			return 0, 0, 0, fmt.Errorf("in DeleteIteratorDocs(): %w", err)
		}
		if count == 0 {
			break
		}
	}

	// date以前の全てのuser activity docをクエリで取得
	for {
		iter := app.Repository.Get500UserActivityDocIDsBeforeDate(ctx, date)
		count, err := app.DeleteIteratorDocs(ctx, iter)
		numRowsUserActivity += count
		if err != nil {
			return 0, 0, 0, fmt.Errorf("in DeleteIteratorDocs(): %w", err)
		}
		if count == 0 {
			break
		}
	}

	// date以前の全てのorder history docをクエリで取得
	for {
		iter := app.Repository.Get500OrderHistoryDocIDsBeforeDate(ctx, date)
		count, err := app.DeleteIteratorDocs(ctx, iter)
		numRowsOrderHistory += count
		if err != nil {
			return 0, 0, 0, fmt.Errorf("in DeleteIteratorDocs(): %w", err)
		}
		if count == 0 {
			break
		}
	}

	return numRowsLiveChat, numRowsUserActivity, numRowsOrderHistory, nil
}

// DeleteIteratorDocs iterの全ドキュメントを1トランザクションで削除し、削除件数を返す。iterは最大500件とすること。
// iterは一度しか走査できないため、トランザクションの外で参照を読み切ってから削除する（リトライ時も同じ参照を削除する）。
func (app *WorkspaceApp) DeleteIteratorDocs(ctx context.Context, iter *firestore.DocumentIterator) (int, error) {
	defer iter.Stop()
	var refs []*firestore.DocumentRef
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("in iter.Next(): %w", err)
		}
		refs = append(refs, doc.Ref)
	}
	if len(refs) == 0 {
		return 0, nil
	}
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		for _, ref := range refs {
			if err := app.Repository.DeleteDocRef(ctx, tx, ref); err != nil {
				return fmt.Errorf("in DeleteDocRef(): %w", err)
			}
		}
		return nil
	})
	if txErr != nil {
		return 0, txErr
	}
	return len(refs), nil
}

// CheckIfUserSittingTooMuchForSeat は、ユーザーがその座席に対して入室制限（長時間入室）を受けているかを返す。
//
// ホワイトリスト・ブラックリストは入退室履歴から導出した判定結果のキャッシュであり、
// 呼び出し元のトランザクションの成否には依存しない。また判定は読み取りの途中で呼ばれるため、
// Firestoreの「読み取りは書き込みより前」という制約上トランザクション内の書き込みにはできない。
// そのためリストへの登録はトランザクション外で即座に行う。
//   - 呼び出し元がロールバック・エラー（例: 全候補が制限対象で ErrNoSeatAvailable）になっても、確定した制限は残す。
//   - トランザクションのリトライ時は、再試行の判定が直前に登録したレコードを読んで早期に返るため、重複登録しない。
//   - 登録はトランザクション外なので、居座りチェックと本人のコマンドなどが同時に判定すると、同じリストに有効（Until が現在より後）な
//     レコードが複数できることがある。どれも同じ判定結果なので、1件のときと同じに扱う。両方のリストに有効なレコードがあれば矛盾とする。
//     期限切れのレコードは削除バッチが消すまで残り得るため判定から除外し、新しいレコードと共存しても矛盾とみなさない。
func (app *WorkspaceApp) CheckIfUserSittingTooMuchForSeat(ctx context.Context, userID string, seatID int, isMemberSeat bool) (bool, error) {
	jstNow := app.currentTime()

	// ホワイトリスト・ブラックリストを検索
	whiteListForUserAndSeat, err := app.Repository.ReadSeatLimitsWHITEListWithSeatIDAndUserID(ctx, seatID, userID, isMemberSeat)
	if err != nil {
		return false, fmt.Errorf("in ReadSeatLimitsWHITEListWithSeatIDAndUserID(): %w", err)
	}
	blackListForUserAndSeat, err := app.Repository.ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx, seatID, userID, isMemberSeat)
	if err != nil {
		return false, fmt.Errorf("in ReadSeatLimitsBLACKListWithSeatIDAndUserID(): %w", err)
	}

	// 期限切れのレコードは OrganizeDBDeleteExpiredSeatLimits が消すまで残るため、有効なレコードだけで判定する。
	activeWhiteList := activeSeatLimits(whiteListForUserAndSeat, jstNow)
	activeBlackList := activeSeatLimits(blackListForUserAndSeat, jstNow)

	// 有効なレコードが両方にあったら矛盾なのでエラー
	if len(activeWhiteList) > 0 && len(activeBlackList) > 0 {
		return false, errors.New("len(activeWhiteList) > 0 && len(activeBlackList) > 0")
	}
	if len(activeWhiteList) > 0 {
		slog.InfoContext(ctx, "seat limit check skipped", "reason", "white_list_active")
		return false, nil
	}
	if len(activeBlackList) > 0 {
		slog.InfoContext(ctx, "seat limit check skipped", "reason", "black_list_active")
		return true, nil
	}

	totalEntryDuration, err := app.GetRecentUserSittingTimeForSeat(ctx, userID, seatID, isMemberSeat)
	if err != nil {
		return false, fmt.Errorf("in GetRecentUserSittingTimeForSeat(): %w", err)
	}

	slog.InfoContext(ctx, "seat limit evaluated")

	// 制限値と比較
	ifSittingTooMuch := int(totalEntryDuration.Minutes()) > app.Configs.Constants.RecentThresholdMin

	if !ifSittingTooMuch {
		until := jstNow.Add(time.Duration(app.Configs.Constants.RecentThresholdMin)*time.Minute - totalEntryDuration)
		if until.Sub(jstNow) > time.Duration(app.Configs.Constants.MinimumCheckLongTimeSittingIntervalMinutes)*time.Minute {
			// ホワイトリストに登録
			if err := app.Repository.CreateSeatLimitInWHITEList(ctx, seatID, userID, jstNow, until, isMemberSeat); err != nil {
				return false, fmt.Errorf("in CreateSeatLimitInWHITEList(): %w", err)
			}
			slog.InfoContext(ctx, "seat limit saved", "list", "white")
		}
	} else {
		// ブラックリストに登録
		until := jstNow.Add(time.Duration(app.Configs.Constants.LongTimeSittingPenaltyMinutes) * time.Minute)
		if err := app.Repository.CreateSeatLimitInBLACKList(ctx, seatID, userID, jstNow, until, isMemberSeat); err != nil {
			return false, fmt.Errorf("in CreateSeatLimitInBLACKList(): %w", err)
		}
		slog.InfoContext(ctx, "seat limit saved", "list", "black")
	}

	return ifSittingTooMuch, nil
}

// activeSeatLimits は、期限（Until）が now より後の有効な入室制限レコードだけを返す。
func activeSeatLimits(docs []repository.SeatLimitDoc, now time.Time) []repository.SeatLimitDoc {
	active := make([]repository.SeatLimitDoc, 0, len(docs))
	for _, doc := range docs {
		if doc.Until.After(now) {
			active = append(active, doc)
		}
	}
	return active
}

func (app *WorkspaceApp) GetRecentUserSittingTimeForSeat(ctx context.Context, userID string, seatID int, isMemberSeat bool) (time.Duration, error) {
	jstNow := app.currentTime()

	checkDurationFrom := jstNow.Add(-time.Duration(app.Configs.Constants.RecentRangeMin) * time.Minute)

	// 指定期間の該当ユーザーの該当座席への入退室ドキュメントを取得する
	enterRoomActivities, err := app.Repository.GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx, checkDurationFrom, userID, seatID, isMemberSeat)
	if err != nil {
		return 0, fmt.Errorf("in "+utils.NameOf(app.Repository.GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat)+": %w", err)
	}
	exitRoomActivities, err := app.Repository.GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx, checkDurationFrom, userID, seatID, isMemberSeat)
	if err != nil {
		return 0, fmt.Errorf("in "+utils.NameOf(app.Repository.GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat)+": %w", err)
	}

	// 入室と退室を、実際に起きた順に交互に並べる。長さ0の可能性もあることに注意
	activityOnlyEnterExitList, err := utils.OrderEnterExitActivities(enterRoomActivities, exitRoomActivities, func() (bool, error) {
		seat, err := app.Repository.ReadSeat(ctx, nil, seatID, isMemberSeat)
		if status.Code(err) == codes.NotFound {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("in ReadSeat(): %w", err)
		}
		return seat.UserID == userID, nil
	})
	if errors.Is(err, utils.ErrEnterExitNotAlternating) {
		slog.ErrorContext(ctx, "seat activities are not alternating enter/exit", "activity_count", len(enterRoomActivities)+len(exitRoomActivities))
	}
	if err != nil {
		return 0, fmt.Errorf("in OrderEnterExitActivities(): %w", err)
	}

	slog.InfoContext(ctx, "seat activity documents read", "activity_count", len(activityOnlyEnterExitList))

	// 入退室をセットで考え、合計入室時間を求める
	totalEntryDuration := time.Duration(0)
	lastEnteredTimestamp := checkDurationFrom
	for i, activity := range activityOnlyEnterExitList {
		// 時計の進んだ側が記録した入退室は、自分の現在より後になり得る。まだ過ぎていない時間は数えない。
		takenAt := activity.TakenAt
		if takenAt.After(jstNow) {
			takenAt = jstNow
		}
		if activity.ActivityType == repository.EnterRoomActivity {
			lastEnteredTimestamp = takenAt
			if i+1 == len(activityOnlyEnterExitList) { // 最後のactivityであった場合、現在時刻までの時間を加算
				totalEntryDuration += timeutil.NoNegativeDuration(jstNow.Sub(takenAt))
			}
			continue
		} else if activity.ActivityType == repository.ExitRoomActivity {
			totalEntryDuration += timeutil.NoNegativeDuration(takenAt.Sub(lastEnteredTimestamp))
		}
	}
	return totalEntryDuration, nil
}

// BanUser は、userID を YouTube でブロックする。
// 取得済みのページに残っている本人の発言（recentBlocks）と、AI の答えを待っている入室は、ブロックに失敗しても処理しない。
func (app *WorkspaceApp) BanUser(ctx context.Context, userID string) error {
	app.recentBlocks.add(userID, app.currentTime())
	app.discardWaitingOf(userID)
	if err := app.LiveChatBot.BanUser(ctx, userID); err != nil {
		return fmt.Errorf("in BanUser: %w", err)
	}
	return nil
}

// GetMenuItemByNumber メニュー番号からメニューアイテムを取得する。
func (app *WorkspaceApp) GetMenuItemByNumber(number int) (repository.MenuDoc, error) {
	if app.menuNotLoaded {
		return repository.MenuDoc{}, ErrMenuNotLoaded
	}
	if number < 1 || len(app.SortedMenuItems) < number {
		return repository.MenuDoc{}, fmt.Errorf("invalid menu number: %d, menuItems length = %d", number, len(app.SortedMenuItems))
	}
	return app.SortedMenuItems[number-1], nil
}

// GetUserRealtimeSeatAppearance リアルタイムの現在のランクを求める
func (app *WorkspaceApp) GetUserRealtimeSeatAppearance(ctx context.Context, tx *firestore.Transaction, userID string) (repository.SeatAppearance, error) {
	userDoc, err := app.Repository.ReadUser(ctx, tx, userID)
	if err != nil {
		return repository.SeatAppearance{}, fmt.Errorf("in ReadUser(): %w", err)
	}
	totalStudyDuration, _, err := app.GetUserRealtimeTotalStudyDurations(ctx, tx, userID)
	if err != nil {
		return repository.SeatAppearance{}, fmt.Errorf("in GetUserRealtimeTotalStudyDurations(): %w", err)
	}
	seatAppearance, err := utils.GetSeatAppearance(int(totalStudyDuration.Seconds()), userDoc.FavoriteColor)
	if err != nil {
		return repository.SeatAppearance{}, fmt.Errorf("in GetSeatAppearance(): %w", err)
	}
	return seatAppearance, nil
}

// RandomAvailableSeatIDForUser
// ルームの席が空いているならその中からランダムな席番号（該当ユーザーの入室上限にかからない範囲に限定）を返す。
// 席の埋まりが少ない間は、だれかの席の近く（番号が2〜4離れた席）を先に試す（prioritizeNearSeatCandidates）。
// 空席がない（または入室上限にかからない空席がない）ときは ErrNoSeatAvailable を返す。
func (app *WorkspaceApp) RandomAvailableSeatIDForUser(ctx context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (int,
	error,
) {
	var seats []repository.SeatDoc
	var err error
	if isMemberSeat {
		seats, err = app.Repository.ReadMemberSeats(ctx)
		if err != nil {
			return 0, fmt.Errorf("in ReadMemberSeats: %w", err)
		}
	} else {
		seats, err = app.Repository.ReadGeneralSeats(ctx)
		if err != nil {
			return 0, fmt.Errorf("in ReadGeneralSeats: %w", err)
		}
	}

	constants, err := app.Repository.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("in ReadSystemConstantsConfig: %w", err)
	}
	var maxSeats int
	if isMemberSeat {
		maxSeats = constants.MemberMaxSeats
	} else {
		maxSeats = constants.MaxSeats
	}

	var vacantSeatIDList []int
	for id := 1; id <= maxSeats; id++ {
		isUsed := false
		for _, seatInUse := range seats {
			if id == seatInUse.SeatID {
				isUsed = true
				break
			}
		}
		if !isUsed {
			vacantSeatIDList = append(vacantSeatIDList, id)
		}
	}

	if len(vacantSeatIDList) > 0 {
		// 入室制限にかからない席を選ぶ
		r := rand.New(rand.NewSource(app.currentTime().UnixNano()))
		r.Shuffle(len(vacantSeatIDList), func(i, j int) { vacantSeatIDList[i], vacantSeatIDList[j] = vacantSeatIDList[j], vacantSeatIDList[i] })
		vacantSeatIDList = prioritizeNearSeatCandidates(vacantSeatIDList, seats, maxSeats)
		for _, seatID := range vacantSeatIDList {
			ifSittingTooMuch, err := app.CheckIfUserSittingTooMuchForSeat(ctx, userID, seatID, isMemberSeat)
			if err != nil {
				return -1, fmt.Errorf("in CheckIfUserSittingTooMuchForSeat: %w", err)
			}
			if !ifSittingTooMuch {
				return seatID, nil
			}
		}
	}
	return 0, studyspaceerror.ErrNoSeatAvailable
}

// enterRoom ユーザーを入室させる。
func (app *WorkspaceApp) enterRoom(
	ctx context.Context,
	tx *firestore.Transaction,
	userID string,
	userDisplayName string,
	userProfileImageURL string,
	seatID int,
	isMemberSeat bool,
	workName string,
	workMin int,
	seatAppearance repository.SeatAppearance,
	menuCode string,
	state repository.SeatState,
	isContinuousActive bool,
	lastActiveAt time.Time, // 入室する前の最後の活動（utils.LastActiveAt）。連続の状態が古いかの判定に使う
	breakStartedAt time.Time, // set when moving seat
	breakUntil time.Time, // set when moving seat
	enterDate time.Time,
	sessionID string,
) (int, error) {
	exitDate := enterDate.Add(time.Duration(workMin) * time.Minute)

	var currentStateStartedAt time.Time
	var currentStateUntil time.Time
	switch state {
	case repository.WorkState:
		currentStateStartedAt = enterDate
		currentStateUntil = exitDate
	case repository.BreakState:
		currentStateStartedAt = breakStartedAt
		// 休憩の終了予定は自動退室予定（Until）を超えない。超える場合は自動退室を優先し、Until は延ばさない。
		currentStateUntil = breakUntil
		if currentStateUntil.After(exitDate) {
			currentStateUntil = exitDate
		}
	}

	newSeat := repository.SeatDoc{
		SeatID:                  seatID,
		UserID:                  userID,
		SessionID:               sessionID,
		UserDisplayName:         userDisplayName,
		UserProfileImageURL:     userProfileImageURL,
		WorkName:                workName,
		EnteredAt:               enterDate,
		Until:                   exitDate,
		Appearance:              seatAppearance,
		MenuCode:                menuCode,
		State:                   state,
		CurrentStateStartedAt:   currentStateStartedAt,
		CurrentStateUntil:       currentStateUntil,
		CurrentSegmentStartedAt: enterDate,
		CumulativeWorkSec:       0,
		DailyCumulativeWorkSec:  0,
	}
	if err := app.Repository.CreateSeat(tx, newSeat, isMemberSeat); err != nil {
		return 0, fmt.Errorf("in CreateSeat: %w", err)
	}

	// 入室時刻を記録
	if err := app.Repository.UpdateUserLastEnteredDate(tx, userID, enterDate); err != nil {
		return 0, fmt.Errorf("in UpdateUserLastEnteredDate: %w", err)
	}
	// activityログ記録
	enterActivity := repository.UserActivityDoc{
		UserID:       userID,
		ActivityType: repository.EnterRoomActivity,
		SeatID:       seatID,
		IsMemberSeat: isMemberSeat,
		TakenAt:      enterDate,
	}
	if err := app.Repository.CreateUserActivityDoc(ctx, tx, enterActivity); err != nil {
		return 0, fmt.Errorf("in CreateUserActivityDoc: %w", err)
	}
	// 久しぶりの入室であれば、isContinuousActiveをtrueに更新。
	// 連続中の状態が残っていても、最後の活動が一昨日以前なら、休んだ日をまたいで日数を数えないよう開始日を置き直す
	// （日次処理が連続の状態を戻す前に入室した場合や、日次処理が動かなかった場合）。
	if !isContinuousActive || utils.ContinuousActiveLapsed(lastActiveAt, enterDate) {
		if err := app.Repository.UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(ctx, tx, userID, true, enterDate); err != nil {
			return 0, fmt.Errorf("in UpdateUserIsContinuousActiveAndCurrentActivityStateStarted: %w", err)
		}
	}

	// 入室から自動退室予定時刻までの時間（分）
	untilExitMin := int(exitDate.Sub(enterDate).Minutes())

	return untilExitMin, nil
}

// exitRoom ユーザーを退室させる。
func (app *WorkspaceApp) exitRoom(
	ctx context.Context,
	tx *firestore.Transaction,
	isMemberSeat bool,
	previousSeat repository.SeatDoc,
	previousUserDoc *repository.UserDoc,
	previousWorkSegments []repository.WorkSegmentDoc,
) (int, error) {
	return app.exitRoomAt(ctx, tx, isMemberSeat, previousSeat, previousUserDoc, previousWorkSegments, app.timeNotBefore(ctx, previousSeat.CurrentSegmentStartedAt))
}

// exitRoomAtは座席移動で、旧区間終了と新座席入室に同じ半開区間の遷移境界を使う。
// JSTの午前0時も対象にする。
func (app *WorkspaceApp) exitRoomAt(
	ctx context.Context,
	tx *firestore.Transaction,
	isMemberSeat bool,
	previousSeat repository.SeatDoc,
	previousUserDoc *repository.UserDoc,
	previousWorkSegments []repository.WorkSegmentDoc,
	exitDate time.Time,
) (int, error) {
	// DeleteSeatや活動記録の書き込み前に準備する。
	// 同じ境界を準備済みの呼び出し元（注文と移動を伴うIn）は、トランザクションに固定した計画を再利用する。
	workSegment, err := previousSeat.GenerateWorkSegment(exitDate, isMemberSeat)
	if err != nil {
		return 0, fmt.Errorf("generate exit interval: %w", err)
	}

	addedWorkedTimeSec, addedDailyWorkedTimeSec := workedSecAtExit(previousSeat, exitDate)

	// 退室処理
	if err := app.Repository.DeleteSeat(ctx, tx, previousSeat.SeatID, isMemberSeat); err != nil {
		return 0, fmt.Errorf("in DeleteSeat: %w", err)
	}

	// DEPRECATED: activityログ記録
	exitActivity := repository.UserActivityDoc{
		UserID:       previousSeat.UserID,
		ActivityType: repository.ExitRoomActivity,
		SeatID:       previousSeat.SeatID,
		IsMemberSeat: isMemberSeat,
		TakenAt:      exitDate,
	}
	if err := app.Repository.CreateUserActivityDoc(ctx, tx, exitActivity); err != nil {
		return 0, fmt.Errorf("in CreateUserActivityDoc: %w", err)
	}
	// work segmentログ記録
	if err := app.createWorkSegment(ctx, tx, workSegment); err != nil {
		return 0, fmt.Errorf("in createWorkSegment: %w", err)
	}
	// 退室時刻を記録
	if err := app.Repository.UpdateUserLastExitedDate(tx, previousSeat.UserID, exitDate); err != nil {
		return 0, fmt.Errorf("in UpdateUserLastExitedDate: %w", err)
	}

	// 検算で許す差の下限。
	// 区間ごとに1秒未満を切り捨てるため、正しい記録でも、長さのある作業の区間の数に近い秒数まで差が出る。
	// 区間がこれより多いときは、区間の数の秒数まで許す。1秒未満の区間も切り捨てが起こるので数える。
	const minAllowedDiffSec = 10
	workSegments := append(slices.Clone(previousWorkSegments), workSegment)

	// 検算：addedWorkedTimeSec
	{
		onlyWorkSegmentSec := 0
		workSegmentCount := 0
		for _, segment := range workSegments {
			if segment.SegmentType == repository.WorkState {
				onlyWorkSegmentSec += segment.DurationSec
				if segment.EndedAt.After(segment.StartedAt) {
					workSegmentCount++
				}
			}
		}
		diffSec := onlyWorkSegmentSec - addedWorkedTimeSec
		if diffSec < 0 {
			diffSec = -diffSec
		}
		allowedDiffSec := max(minAllowedDiffSec, workSegmentCount)
		if diffSec > allowedDiffSec {
			message := fmt.Sprintf(
				"検算エラー: onlyWorkSegmentSec = %d, addedWorkedTimeSec = %d, diffSec = %d, allowedDiffSec = %d (userID=%s, seatID=%d)",
				onlyWorkSegmentSec, addedWorkedTimeSec, diffSec, allowedDiffSec, previousSeat.UserID, previousSeat.SeatID,
			)
			runAfterCommit(ctx, func(ctx context.Context) { app.MessageToOwner(ctx, message) })
		} else {
			slog.DebugContext(ctx,
				"work duration validation passed", "kind", "session",
			)
		}
	}

	// 検算：addedDailyWorkedTimeSec
	{
		onlyDailyWorkSec := 0
		dailyWorkSegmentCount := 0
		for _, segment := range workSegments {
			if segment.SegmentType != repository.WorkState {
				continue
			}
			if overlap := timeutil.OverlapInJSTDay(segment.StartedAt, segment.EndedAt, exitDate); overlap > 0 {
				onlyDailyWorkSec += int(overlap.Seconds())
				dailyWorkSegmentCount++
			}
		}
		diffDailySec := onlyDailyWorkSec - addedDailyWorkedTimeSec
		if diffDailySec < 0 {
			diffDailySec = -diffDailySec
		}
		allowedDailyDiffSec := max(minAllowedDiffSec, dailyWorkSegmentCount)
		if diffDailySec > allowedDailyDiffSec {
			message := fmt.Sprintf(
				"検算エラー: onlyDailyWorkSec = %d, addedDailyWorkedTimeSec = %d, diffDailySec = %d, allowedDailyDiffSec = %d (userID=%s, seatID=%d)",
				onlyDailyWorkSec, addedDailyWorkedTimeSec, diffDailySec, allowedDailyDiffSec, previousSeat.UserID, previousSeat.SeatID,
			)
			runAfterCommit(ctx, func(ctx context.Context) { app.MessageToOwner(ctx, message) })
		} else {
			slog.DebugContext(ctx,
				"work duration validation passed", "kind", "daily",
			)
		}
	}

	// 累計作業時間を更新
	if err := app.UpdateTotalWorkTime(tx, previousSeat.UserID, previousUserDoc, addedWorkedTimeSec, addedDailyWorkedTimeSec, exitDate); err != nil {
		return 0, fmt.Errorf("in UpdateTotalWorkTime: %w", err)
	}

	slog.InfoContext(ctx, "room exit completed")
	return addedWorkedTimeSec, nil
}

// workedSecAtExit は、seat から exitDate に退室したときに、累計と当日の累計に足す作業時間（秒）を返す。
func workedSecAtExit(seat repository.SeatDoc, exitDate time.Time) (addedSec, addedDailySec int) {
	switch seat.State {
	case repository.BreakState:
		addedSec = seat.CumulativeWorkSec
		// もし直前の休憩で日付を跨いでたら
		if timeutil.IsBeforeJSTDayOf(seat.CurrentStateStartedAt, exitDate) {
			addedDailySec = 0
		} else {
			addedDailySec = seat.DailyCumulativeWorkSec
		}
	case repository.WorkState:
		justWorkedTimeSec := int(timeutil.NoNegativeDuration(exitDate.Sub(seat.CurrentStateStartedAt)).Seconds())
		addedSec = seat.CumulativeWorkSec + justWorkedTimeSec
		// もし日付変更を跨いで入室してたら、当日の累計時間は日付変更からの時間にする
		if timeutil.IsBeforeJSTDayOf(seat.CurrentStateStartedAt, exitDate) {
			addedDailySec = timeutil.SecondsOfDay(exitDate)
		} else {
			addedDailySec = seat.DailyCumulativeWorkSec + justWorkedTimeSec
		}
	}
	return addedSec, addedDailySec
}

// systemSeatMove は、長時間入室制限や座席数の削減などシステム都合の席移動の条件を表す。
type systemSeatMove struct {
	// isTarget は、トランザクション内で読んだ現在席が移動の対象かを返す。
	// 移動の判断に使ったスナップショットは古くなりうるため、確定する試行ごとに評価する。
	isTarget func(currentSeat repository.SeatDoc, isMemberSeat bool) bool
	// announce は、移動の結果より先に、ライブチャットへ案内を投稿する。
	// 移動が確定したときだけ呼び、移動の対象でなくなっていた場合や失敗した場合は呼ばない。
	announce func()
	// maxSeatID は、移動先にしてよい最大の席番号。
	maxSeatID int
	// retriedIfNoSeat は、移動先の席がないときに呼び出し元が後でやり直すことを表す。やり直すたびに本人へエラーを返信しない。
	retriedIfNoSeat bool
	// skipErrorReply は、移動に失敗しても本人へエラーを返信しないことを表す。失敗は呼び出し元へ返す。
	skipErrorReply bool
}

// moveSeatBySystem は、app.ProcessedUser を同じ種別のルームの最小番号の空席へ移動させる。
//
// 退室済み、または move.isTarget を満たさない利用者は入室も移動もさせず、何も返信しない。
// 作業名と残り作業時間は、トランザクション内で読んだ最新の座席から引き継ぐため、オプションでは指定しない。
// メニューは moveSeat が移動元の座席のメニューコードをそのまま新しい座席へ引き継ぐ。
// ユーザーによる注文ではないため IsOrderSet は false とし、注文履歴を作らない（当日の注文回数を増やさない）。
// 移動先の席がなければ、席を変えずに studyspaceerror.ErrNoSeatAvailable を返す。
func (app *WorkspaceApp) moveSeatBySystem(ctx context.Context, isMemberSeat bool, move systemSeatMove) error {
	return app.enterOrMoveSeat(ctx, &utils.InOption{
		IsSeatIDSet:        true,
		SeatID:             0,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
		IsMemberSeat:       isMemberSeat,
	}, &move, nil)
}

// sessionIDAfterMove は、移動先の席の SessionID を返す。作業を続けたまま移るときは、移動元の SessionID から決まる値にして、
// 退室後の入り直しと見分けられるようにする（continuousWorkStartedAt）。
//
// 今の作業の始まりと同じ時刻に終わった作業の区間が同じ席にあれば、間にあった休憩は長さがなく、区間として残っていない。
// 休憩をまたいで作業が続いていたことにならないよう、このときと休憩中の移動は、つながりのない SessionID にする。
func sessionIDAfterMove(previousSeat repository.SeatDoc, previousWorkSegments []repository.WorkSegmentDoc) string {
	resumedInstantly := slices.ContainsFunc(previousWorkSegments, func(segment repository.WorkSegmentDoc) bool {
		return segment.EndedAt.Equal(previousSeat.CurrentStateStartedAt)
	})
	if previousSeat.State != repository.WorkState || resumedInstantly {
		return utils.GenerateSessionID()
	}
	return utils.MovedSessionID(previousSeat.SessionID)
}

func (app *WorkspaceApp) moveSeat(
	ctx context.Context,
	tx *firestore.Transaction,
	targetSeatID int,
	latestUserProfileImage string,
	beforeIsMemberSeat,
	afterIsMemberSeat bool,
	option utils.MinWorkOrderOption,
	previousSeat repository.SeatDoc,
	previousUserDoc *repository.UserDoc,
	previousWorkSegments []repository.WorkSegmentDoc,
	boundary ...time.Time,
) (int, int, error) {
	jstNow := app.timeNotBefore(ctx, previousSeat.CurrentSegmentStartedAt)
	if len(boundary) == 1 {
		jstNow = boundary[0]
	}

	// 値チェック
	if targetSeatID == previousSeat.SeatID && beforeIsMemberSeat == afterIsMemberSeat {
		return 0, 0, errors.New("targetSeatID == previousSeat.SeatID && beforeIsMemberSeat == afterIsMemberSeat")
	}

	// 退室
	workedTimeSec, err := app.exitRoomAt(ctx, tx, beforeIsMemberSeat, previousSeat, previousUserDoc, previousWorkSegments, jstNow)
	if err != nil {
		return 0, 0, fmt.Errorf("in exitRoom for %s: %w", app.ProcessedUserID, err)
	}

	// 入室の準備
	var workName string
	var workMin int
	if option.IsWorkNameSet {
		workName = option.WorkName
	} else {
		workName = previousSeat.WorkName
	}
	if option.IsDurationMinSet {
		workMin = option.DurationMin
	} else {
		workMin = previousSeat.RemainingWorkMin(jstNow)
	}
	newTotalStudyDuration := time.Duration(previousUserDoc.TotalStudySec+workedTimeSec) * time.Second
	newSeatAppearance, err := utils.GetSeatAppearance(int(newTotalStudyDuration.Seconds()), previousUserDoc.FavoriteColor)
	if err != nil {
		return 0, 0, fmt.Errorf("in GetSeatAppearance: %w", err)
	}

	// 入室
	untilExitMin, err := app.enterRoom(
		ctx,
		tx,
		previousSeat.UserID,
		previousSeat.UserDisplayName,
		latestUserProfileImage,
		targetSeatID,
		afterIsMemberSeat,
		workName,
		workMin,
		newSeatAppearance,
		previousSeat.MenuCode,
		previousSeat.State,
		previousUserDoc.IsContinuousActive,
		jstNow, // 席を移る人は、いま入室中（活動中）である
		previousSeat.CurrentStateStartedAt,
		previousSeat.CurrentStateUntil,
		jstNow,
		sessionIDAfterMove(previousSeat, previousWorkSegments))
	if err != nil {
		return 0, 0, fmt.Errorf("failed to enterRoom for %s: %w", previousSeat.UserID, err)
	}

	return workedTimeSec, untilExitMin, nil
}
