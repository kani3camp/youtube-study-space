package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/mybigquery"
	"app.modules/core/mystorage"
	"app.modules/core/repository"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/internal/logging"
)

// OrganizeDB 1分ごとに処理を行う。
// - 自動退室予定時刻(until)を過ぎているルーム内のユーザーを退室させる。
// - CurrentStateUntilを過ぎている休憩中のユーザーを作業再開させる。
//
// 退室・再開の案内は、席を確定した順にためるだけで投稿しない。両方のルームの OrganizeDB を終えてから
// PostOrganizeReplies を呼ぶこと。
// 期限切れの一時着席制限の掃除は遅れても影響がないため含めない。その後に OrganizeDBDeleteExpiredSeatLimits を呼ぶこと。
func (app *WorkspaceApp) OrganizeDB(ctx context.Context, isMemberRoom bool) error {
	slog.Info(utils.NameOf(app.OrganizeDB), "isMemberRoom", isMemberRoom)

	slog.Info("自動退室")
	// 全座席のスナップショットをとる（トランザクションなし）
	if err := app.OrganizeDBAutoExit(ctx, isMemberRoom); err != nil {
		return fmt.Errorf("in OrganizeDBAutoExit(): %w", err)
	}

	slog.Info("作業再開")
	if err := app.OrganizeDBResume(ctx, isMemberRoom); err != nil {
		return fmt.Errorf("in OrganizeDBResume(): %w", err)
	}

	return nil
}

func (app *WorkspaceApp) OrganizeDBAutoExit(ctx context.Context, isMemberRoom bool) error {
	ctx = withReplyKind(ctx, "自動退室")
	candidateSeatsSnapshot, err := app.Repository.ReadSeatsExpiredUntil(ctx, app.currentTime(), isMemberRoom)
	if err != nil {
		return fmt.Errorf("in ReadSeatsExpiredUntil(): %w", err)
	}
	slog.Info("自動退室候補" + strconv.Itoa(len(candidateSeatsSnapshot)) + "人")

	for _, seatSnapshot := range candidateSeatsSnapshot {
		liveChatMessage := ""
		txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			liveChatMessage = "" // リトライされても前の試行の結果を持ち越さない
			app.SetProcessedUser(seatSnapshot.UserID, seatSnapshot.UserDisplayName, seatSnapshot.UserProfileImageURL, false, false, isMemberRoom)

			// 現在も存在しているか
			seat, err := app.Repository.ReadSeat(ctx, tx, seatSnapshot.SeatID, isMemberRoom)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					slog.Info("すぐ前に退室したということなのでスルー")
					return nil
				}
				return fmt.Errorf("in ReadSeat(): %w", err)
			}
			if !seat.Equal(seatSnapshot) {
				slog.Info("その座席に少しでも変更が加えられているのでスルー")
				return nil
			}

			userDoc, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
			if err != nil {
				return fmt.Errorf("in ReadUser(): %w", err)
			}

			// 読み取りは競合で待たされうるため、期限の判定に使う時刻は読み取りの後に取得する。
			jstNow := app.currentTime()
			autoExit := seat.Until.Before(jstNow) // 自動退室時刻を過ぎていたら自動退室

			// 以下書き込みのみ

			// 自動退室時刻による退室処理
			if autoExit {
				workSegments, err := app.Repository.ReadWorkStateSegmentsBySessionID(ctx, seatSnapshot.SessionID)
				if err != nil {
					return fmt.Errorf("in ReadWorkStateSegmentsBySessionID(): %w", err)
				}

				workedTimeSec, err := app.exitRoom(ctx, tx, isMemberRoom, seat, &userDoc, workSegments)
				if err != nil {
					return fmt.Errorf("利用者（%s）の退室処理中にエラーが発生しました: %w", app.ProcessedUserID, err)
				}
				seatIDStr := presenter.SeatIDStr(seat.SeatID, isMemberRoom)
				liveChatMessage = i18nmsg.CommandExit(app.ProcessedUserDisplayName, workedTimeSec/60, seatIDStr)
			}

			return nil
		})
		if txErr != nil {
			if ctx.Err() != nil {
				// 残りの席も必ず失敗するので、席ごとに知らせず、時間切れとして呼び出し元に返す。
				return fmt.Errorf("stopped before finishing all seats: %w", ctx.Err())
			}
			logSeatOrganizeFailure(ctx, seatSnapshot.SeatID, isMemberRoom, txErr)
			continue // txErr != nil でもreturnではなく次に進む
		}
		if liveChatMessage != "" {
			app.organizeReplies = append(app.organizeReplies, organizeReply{kind: replyKindFromContext(ctx), message: liveChatMessage})
		}
	}
	return nil
}

func (app *WorkspaceApp) OrganizeDBResume(ctx context.Context, isMemberRoom bool) error {
	ctx = withReplyKind(ctx, "作業再開")
	candidateSeatsSnapshot, err := app.Repository.ReadSeatsExpiredBreakUntil(ctx, app.currentTime(), isMemberRoom)
	if err != nil {
		return fmt.Errorf("in ReadSeatsExpiredBreakUntil(): %w", err)
	}
	slog.Info("作業再開候補" + strconv.Itoa(len(candidateSeatsSnapshot)) + "人")

	for _, seatSnapshot := range candidateSeatsSnapshot {
		liveChatMessage := ""
		txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			liveChatMessage = "" // リトライされても前の試行の結果を持ち越さない
			app.SetProcessedUser(seatSnapshot.UserID, seatSnapshot.UserDisplayName, seatSnapshot.UserProfileImageURL, false, false, isMemberRoom)

			// 現在も存在しているか
			seat, err := app.Repository.ReadSeat(ctx, tx, seatSnapshot.SeatID, isMemberRoom)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					slog.Info("すぐ前に退室したということなのでスルー")
					return nil
				}
				return fmt.Errorf("in ReadSeat(): %w", err)
			}
			if !seat.Equal(seatSnapshot) {
				slog.Info("その座席に少しでも変更が加えられているのでスルー")
				return nil
			}

			// 自動退室予定（Until）に達した席は復帰させず、次の自動退室に任せる。
			// 復帰させると Until より後に作業が始まり、自動退室までの時間が作業時間に余分に加算される。
			// 席の読み取りは競合で待たされうるため、判定に使う時刻は読み取りの後に取得する。
			jstNow := app.timeNotBefore(ctx, seat.CurrentSegmentStartedAt)
			resume := seat.State == repository.BreakState && seat.CurrentStateUntil.Before(jstNow) && jstNow.Before(seat.Until)

			// 以下書き込みのみ

			if resume { // 作業再開処理
				breakSegment, err := seat.GenerateWorkSegment(jstNow, isMemberRoom)
				if err != nil {
					return fmt.Errorf("in GenerateWorkSegment(): %w", err)
				}
				if err := app.createWorkSegment(ctx, tx, breakSegment); err != nil {
					return fmt.Errorf("in createWorkSegment: %w", err)
				}

				if err := seat.ResumeWork(jstNow, seat.WorkName); err != nil {
					return fmt.Errorf("in ResumeWork(): %w", err)
				}
				if err := app.Repository.UpdateSeat(ctx, tx, seat, isMemberRoom); err != nil {
					return fmt.Errorf("in UpdateSeat(): %w", err)
				}
				// DEPRECATED: activityログ記録
				endBreakActivity := repository.UserActivityDoc{
					UserID:       app.ProcessedUserID,
					ActivityType: repository.EndBreakActivity,
					SeatID:       seat.SeatID,
					IsMemberSeat: isMemberRoom,
					TakenAt:      jstNow,
				}
				if err := app.Repository.CreateUserActivityDoc(ctx, tx, endBreakActivity); err != nil {
					return fmt.Errorf("in CreateUserActivityDoc(): %w", err)
				}
				seatIDStr := presenter.SeatIDStr(seat.SeatID, isMemberRoom)

				liveChatMessage = i18nmsg.CommandResumeWork(
					app.ProcessedUserDisplayName,
					seatIDStr,
					seat.RemainingWorkMin(jstNow),
				)
			}
			return nil
		})
		if txErr != nil {
			if ctx.Err() != nil {
				// 残りの席も必ず失敗するので、席ごとに知らせず、時間切れとして呼び出し元に返す。
				return fmt.Errorf("stopped before finishing all seats: %w", ctx.Err())
			}
			logSeatOrganizeFailure(ctx, seatSnapshot.SeatID, isMemberRoom, txErr)
			continue // txErr != nil でもreturnではなく次に進む
		}
		if liveChatMessage != "" {
			app.organizeReplies = append(app.organizeReplies, organizeReply{kind: replyKindFromContext(ctx), message: liveChatMessage})
		}
	}
	return nil
}

// organizeReply は、毎分の整理で席を確定した後に投稿する案内。
type organizeReply struct {
	kind    string // 失敗の通知に書く返信の種類（withReplyKind を参照）
	message string
}

// organizeReplyTimeout は、毎分の整理の案内1件（再試行を含む）の期限。
// Bot の投稿1回の期限（youtubebot の writeTimeout）より短いのは、Lambda の1回の実行（約45秒）の中で、
// 席の処理と、この後の掃除の時間を残すため。
const organizeReplyTimeout = 5 * time.Second

// PostOrganizeReplies は、OrganizeDB がためた案内を、席を確定した順に1回だけ投稿する。
// 席の確定の合間に投稿すると、YouTube の応答が止まったときに残りの席が片づかず、作業時間も余分に付く。
// 投稿の失敗や打ち切りで失うのが案内だけになるよう、両方のルームの席を確定した後に呼ぶ。
//
// 期限切れになったら、残りの案内も同じように待つ見込みが高いため、投稿せずに件数だけを ERROR ログに残す
// （認証の更新が止まっているときは1件で最大30秒かかり、2件目を待つと Lambda の時間を超える）。
// 席は確定済みで次の回の対象にならないので、投稿しなかった案内は後からも投稿しない。
func (app *WorkspaceApp) PostOrganizeReplies(ctx context.Context) {
	replies := app.organizeReplies
	app.organizeReplies = nil
	timedOut := ctx.Err() != nil
	for i, reply := range replies {
		if timedOut {
			slog.ErrorContext(ctx, "organize replies skipped after timeout", "error_class", "organize_replies_skipped", "skipped_count", len(replies)-i)
			return
		}
		timedOut = app.postOrganizeReply(ctx, reply)
	}
}

// postOrganizeReply は案内を1件投稿し、投稿できないまま期限が切れたかを返す。
func (app *WorkspaceApp) postOrganizeReply(ctx context.Context, reply organizeReply) (timedOut bool) {
	ctx, cancel := context.WithTimeout(withReplyKind(ctx, reply.kind), organizeReplyTimeout)
	defer cancel()
	posted := app.sendLiveChatReply(ctx, reply.message, app.LiveChatBot.PostMessage)
	return !posted && ctx.Err() != nil
}

// logSeatOrganizeFailure は、毎分の整理での席ごとの失敗を ERROR ログに残す。error_log_notify_discord がオーナーへ送る。
// Discord の応答を待つと残りの席の処理が Lambda の時間に収まらなくなるので、ここからは直接知らせない。
func logSeatOrganizeFailure(ctx context.Context, seatID int, isMemberRoom bool, err error) {
	slog.ErrorContext(ctx, "failed to organize seat",
		append(logging.ErrorClassAttrs("seat_organize_failed", err),
			"operation", replyKindFromContext(ctx), "seat_id", seatID, "is_member_room", isMemberRoom)...)
}

// OrganizeDBDeleteExpiredSeatLimits は、一時着席制限ホワイトリスト・ブラックリストのuntilを過ぎているドキュメントを削除する。
// 1回に消すのはリストごとに最大500件で、残りは次に呼ばれたときに消す。期限切れのドキュメントは着席制限の判定に使われないため、
// 残っていても影響はない。
func (app *WorkspaceApp) OrganizeDBDeleteExpiredSeatLimits(ctx context.Context, isMemberRoom bool) error {
	slog.Info("一時着席制限ブラックリスト・ホワイトリストのクリーニング", "isMemberRoom", isMemberRoom)
	jstNow := app.currentTime()

	whiteListIter := app.Repository.Get500SeatLimitsAfterUntilInWHITEList(ctx, jstNow, isMemberRoom)
	if _, err := app.DeleteIteratorDocs(ctx, whiteListIter); err != nil {
		return fmt.Errorf("delete expired white list: %w", err)
	}
	blackListIter := app.Repository.Get500SeatLimitsAfterUntilInBLACKList(ctx, jstNow, isMemberRoom)
	if _, err := app.DeleteIteratorDocs(ctx, blackListIter); err != nil {
		return fmt.Errorf("delete expired black list: %w", err)
	}
	return nil
}

// OrganizeDBForceMove は、seatsSnapshot のうち長時間入室制限にかかる利用者の席を移動する。
// stopCtx のキャンセルは次の席へ進まないことだけに使い、1席分の書き込みと案内は途中で切らない。
//
// 移動に失敗しても次の席へ進み、失敗を errors.Join でまとめて返す（なければ nil）。まとめた1件が、オーナーへの通知の1通になる。
// 空席がない失敗は、席が空くまで確認のたびに人数分起きるので、1件にまとめ、本人にも返信しない。次の確認でやり直す。
// ほかの失敗は1人に1件とし、チャットへのエラーの返信は1回の呼び出しで最初の1人だけにする。
func (app *WorkspaceApp) OrganizeDBForceMove(stopCtx context.Context, seatsSnapshot []repository.SeatDoc, isMemberSeat bool) error {
	ctx := withReplyKind(context.WithoutCancel(stopCtx), "長時間入室による席移動")
	slog.Info(utils.NameOf(app.OrganizeDBForceMove), "isMemberSeat", isMemberSeat, "len(seatsSnapshot)", len(seatsSnapshot))
	var failures []error
	var firstNoSeat error
	noSeatCount := 0
	for _, seatSnapshot := range seatsSnapshot {
		if stopCtx.Err() != nil {
			break
		}
		var forcedMove bool // 長時間入室制限による強制席移動
		txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			forcedMove = false // リトライされても前の試行の結果を持ち越さない
			app.SetProcessedUser(seatSnapshot.UserID, seatSnapshot.UserDisplayName, seatSnapshot.UserProfileImageURL, false, false, isMemberSeat)

			// 現在も存在しているか
			seat, err := app.Repository.ReadSeat(ctx, tx, seatSnapshot.SeatID, isMemberSeat)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					slog.Info("すぐ前に退室したということなのでスルー")
					return nil
				}
				return fmt.Errorf("in ReadSeat(): %w", err)
			}
			if !seat.Equal(seatSnapshot) {
				slog.Info("その座席に少しでも変更が加えられているのでスルー")
				return nil
			}

			{
				ifSittingTooMuch, err := app.CheckIfUserSittingTooMuchForSeat(ctx, app.ProcessedUserID, seat.SeatID, isMemberSeat)
				if err != nil {
					return fmt.Errorf("利用者（%s）の席移動処理中にエラーが発生しました: %w", app.ProcessedUserID, err)
				}
				if ifSittingTooMuch {
					forcedMove = true
				}
			}

			return nil
		})
		if txErr != nil {
			app.MessageToOwnerWithError(ctx, "failed transaction in OrganizeDBForceMove", txErr)
			continue
		}
		if forcedMove { // 長時間入室制限による強制席移動。nested transactionとならないよう、RunTransactionの外側で実行
			seatIDStr := presenter.SeatIDStr(seatSnapshot.SeatID, isMemberSeat)
			move := systemSeatMove{
				// 長時間入室制限の判定は、判定した席に同じセッションで座り続けている間だけ有効。
				isTarget: func(currentSeat repository.SeatDoc, isInMemberSeat bool) bool {
					return isInMemberSeat == isMemberSeat && currentSeat.SeatID == seatSnapshot.SeatID && currentSeat.SessionID == seatSnapshot.SessionID
				},
				announce: func() {
					app.MessageToLiveChat(ctx, i18nmsg.OthersForceMove(app.ProcessedUserDisplayName, seatIDStr))
				},
				maxSeatID:       math.MaxInt,
				retriedIfNoSeat: true,
				skipErrorReply:  len(failures) > 0,
			}
			if err := app.moveSeatBySystem(ctx, isMemberSeat, move); err != nil {
				err = fmt.Errorf("利用者（%s）の自動席移動処理中にエラーが発生しました: %w", app.ProcessedUserID, err)
				if !errors.Is(err, studyspaceerror.ErrNoSeatAvailable) {
					failures = append(failures, err)
					continue
				}
				noSeatCount++
				if firstNoSeat == nil {
					firstNoSeat = err
				}
			}
		}
	}
	if noSeatCount > 1 {
		firstNoSeat = fmt.Errorf("%w（ほかに%d人も、空席がなく移動できませんでした）", firstNoSeat, noSeatCount-1)
	}
	return errors.Join(append(failures, firstNoSeat)...)
}

func (app *WorkspaceApp) ResetDailyTotalStudyTime(ctx context.Context) (int, error) {
	slog.Info(utils.NameOf(app.ResetDailyTotalStudyTime))
	// 全員を1つのトランザクションにはまとめず、1人ずつ確定する。途中で失敗したら完了の日時を記録しないので、
	// 同じ日に再実行すれば残りの利用者も処理される。
	previousDate := app.Configs.Constants.LastResetDailyTotalStudySec.In(timeutil.JapanLocation())
	now := app.currentTime()
	isDifferentDay := now.Year() != previousDate.Year() || now.Month() != previousDate.Month() || now.Day() != previousDate.Day() // TODO: isDifferentDay := !timeutil.DateEqualJST(now, previousDate)
	if isDifferentDay && now.After(previousDate) {
		userIter := app.Repository.GetAllNonDailyZeroUserDocs(ctx)
		defer userIter.Stop()
		startedAt := time.Now()
		candidates, count := 0, 0
		// 途中で失敗したときも、どこまで進んだかを残す。
		defer func() {
			slog.InfoContext(ctx, "daily total reset progress",
				"candidate_count", candidates, "reset_count", count, "elapsed_ms", time.Since(startedAt).Milliseconds())
		}()
		for {
			doc, err := userIter.Next()
			if errors.Is(err, iterator.Done) {
				break
			}
			if err != nil {
				return 0, fmt.Errorf("in userIter.Next(): %w", err)
			}
			candidates++
			reset, err := app.Repository.ResetDailyTotalStudyTime(ctx, doc.Ref, now)
			if err != nil {
				return 0, fmt.Errorf("in ResetDailyTotalStudyTime(): %w", err)
			}
			if reset {
				count += 1
			}
		}
		if err := app.Repository.UpdateLastResetDailyTotalStudyTime(ctx, now); err != nil {
			return 0, fmt.Errorf("in UpdateLastResetDailyTotalStudyTime(): %w", err)
		}
		return count, nil
	} else {
		app.MessageToOwner(ctx, "all user's daily total study times are already reset today.")
		return 0, nil
	}
}

func (app *WorkspaceApp) UpdateUserRP(ctx context.Context, userID string, jstNow time.Time) error {
	slog.InfoContext(ctx, "RP update started")
	return app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		userDoc, err := app.Repository.ReadUser(ctx, tx, userID)
		if err != nil {
			return fmt.Errorf("in ReadUser(): %w", err)
		}

		// 同日の重複処理防止チェック
		if timeutil.DateEqualJST(userDoc.LastRPProcessed, jstNow) {
			slog.WarnContext(ctx, "RP update skipped", "reason", "already_processed_today")
			return nil
		}

		isInRoom, err := app.isInRoomForLastActive(ctx, tx, userID, userDoc)
		if err != nil {
			return fmt.Errorf("in isInRoomForLastActive(): %w", err)
		}
		isContinuousActive, currentActivityStateStarted := utils.DailyUpdateRankPoint(
			userDoc.IsContinuousActive, userDoc.CurrentActivityStateStarted,
			userDoc.LastEntered, userDoc.LastExited, isInRoom, jstNow)

		// 変更項目がある場合のみ変更
		if isContinuousActive != userDoc.IsContinuousActive || !currentActivityStateStarted.Equal(userDoc.CurrentActivityStateStarted) {
			if err := app.Repository.UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(ctx, tx, userID, isContinuousActive, currentActivityStateStarted); err != nil {
				return fmt.Errorf("in UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(): %w", err)
			}
		}

		if err := app.Repository.UpdateUserLastRPProcessed(tx, userID, jstNow); err != nil {
			return fmt.Errorf("in UpdateUserLastRPProcessed(): %w", err)
		}

		return nil
	})
}

// collectionHistoryRetentionCutoff は日次バッチが Firestore の履歴（生ライブチャット・ユーザー行動ログ・注文履歴）を
// 削除する境界を返す。now から retentionDays 日前の日付の 0 時（now と同じロケーション）より前の行が削除対象になる。
func collectionHistoryRetentionCutoff(now time.Time, retentionDays int) time.Time {
	from := now.Add(-time.Duration(retentionDays*24) * time.Hour)
	return time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
}

// BackupCollectionHistoryFromGcsToBigquery は日次バッチの履歴処理の入口。前回の転送と別の日であれば、
// 前日分の BigQuery 転送が成功したときだけ、保持期間を過ぎた Firestore の履歴（生ライブチャットを含む）を
// 削除し、最終転送日時を更新する。転送に失敗した日は何も削除しない。前回の成功から日が空いていても、転送するのは
// 前日分だけで、保持期間を過ぎた行の削除も続ける。抜けた日はオーナーへ知らせる。
func (app *WorkspaceApp) BackupCollectionHistoryFromGcsToBigquery(ctx context.Context, clientOption option.ClientOption) error {
	slog.Info(utils.NameOf(app.BackupCollectionHistoryFromGcsToBigquery))
	// 時間がかかる処理なのでトランザクションはなし
	previousDate := app.Configs.Constants.LastTransferCollectionHistoryBigquery.In(timeutil.JapanLocation())
	now := app.currentTime()
	isDifferentDay := now.Year() != previousDate.Year() || now.Month() != previousDate.Month() || now.Day() != previousDate.Day()
	if !isDifferentDay || !now.After(previousDate) {
		app.MessageToOwner(ctx, "yesterday's collection histories are already reset today.")
		return nil
	}
	transfer := app.transferYesterdayCollectionHistoryToBigquery
	if app.transferCollectionHistoryFunc != nil {
		transfer = app.transferCollectionHistoryFunc
	}
	if err := transfer(ctx, clientOption); err != nil {
		return fmt.Errorf("transfer yesterday's collection history to BigQuery: %w", err)
	}

	// 一定期間前のライブチャットおよびユーザー行動ログを削除
	retentionFromDate := collectionHistoryRetentionCutoff(now, app.Configs.Constants.CollectionHistoryRetentionDays)

	// ライブチャット・ユーザー行動ログ削除
	numRowsLiveChat, numRowsUserActivity, numRowsOrderHistory, err := app.DeleteCollectionHistoryBeforeDate(ctx, retentionFromDate)
	if err != nil {
		return fmt.Errorf("in DeleteCollectionHistoryBeforeDate(): %w", err)
	}
	slog.Info(strconv.Itoa(int(retentionFromDate.Month()))+"月"+strconv.Itoa(retentionFromDate.Day())+
		"日より前の日付のライブチャット履歴およびユーザー行動ログをFirestoreから削除しました。",
		"削除したライブチャット件数", numRowsLiveChat,
		"削除したユーザー行動ログ件数", numRowsUserActivity,
		"削除した注文履歴件数", numRowsOrderHistory)

	if err := app.Repository.UpdateLastTransferCollectionHistoryBigquery(ctx, now); err != nil {
		return fmt.Errorf("in UpdateLastTransferCollectionHistoryBigquery(): %w", err)
	}
	app.notifyMissedHistoryTransfer(ctx, previousDate, now)
	return nil
}

// missedHistoryTransferDays は、前回の成功（lastSuccess）と今回（now）の間に、転送の成功が記録されていない対象日を、
// 最初の日の JST 0時と日数で返す。1回の処理は前日の分だけを転送するので、前回の成功した日の分から、今回の対象日の
// 前の日の分までが抜けている。抜けがないときと、成功の記録がまだないときは 0 日を返す。
func missedHistoryTransferDays(lastSuccess, now time.Time) (first time.Time, days int) {
	if lastSuccess.IsZero() {
		return time.Time{}, 0
	}
	first = startOfJSTDay(lastSuccess)
	days = int(startOfJSTDay(now).Sub(first)/(24*time.Hour)) - 1
	return first, max(days, 0)
}

func startOfJSTDay(t time.Time) time.Time {
	jst := t.In(timeutil.JapanLocation())
	return time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jst.Location())
}

// notifyMissedHistoryTransfer は、転送の成功が記録されていない日があればオーナーへ知らせる。抜けた日の転送も、
// 古い履歴の削除の延期もしない。lastSuccess には、今回の更新より前に読んだ最終転送日時を渡す。
//
// 削除と最終転送日時の更新が終わってから呼ぶ。先に送ると、その後の失敗をやり直すたびに同じ日を知らせ、
// 送信の待ち時間が削除と更新に使える時間を減らす。送信に失敗しても、日次の処理は成功のまま終える。
//
// NOTE: 定時の実行では MessageToOwner が実行ログにだけ出るため、Discord へ直接送る。
// 転送の後の削除か記録だけが失敗した日も、成功の記録がないので含まれる。
func (app *WorkspaceApp) notifyMissedHistoryTransfer(ctx context.Context, lastSuccess, now time.Time) {
	first, days := missedHistoryTransferDays(lastSuccess, now)
	if days == 0 {
		return
	}
	period := first.Format(time.DateOnly)
	if days > 1 {
		period += "〜" + first.AddDate(0, 0, days-1).Format(time.DateOnly)
	}
	slog.WarnContext(ctx, "history transfer has days without a recorded success", "period", period, "days", days)
	message := fmt.Sprintf("BigQuery への履歴の転送で、成功の記録がない対象日があります: %s（%d日分）\n"+
		"自動では補われず、Firestore の元の行は保持期間（%d日）を過ぎたものから通常どおり消えます。\n"+
		"確かめ方は system/README.md の「転送が抜けた日」を見てください。",
		period, days, app.Configs.Constants.CollectionHistoryRetentionDays)
	if err := app.MessageToOwnerOrError(ctx, message); err != nil {
		slog.ErrorContext(ctx, "failed to notify missed history transfer", logging.ErrorClassAttrs("delivery_failed", err)...)
	}
}

// transferYesterdayCollectionHistoryToBigquery は前日の Firestore エクスポートから
// user-activities と order-history だけを BigQuery へ転送する。
func (app *WorkspaceApp) transferYesterdayCollectionHistoryToBigquery(ctx context.Context, clientOption option.ClientOption) error {
	gcsClient, err := mystorage.NewStorageClient(ctx, clientOption, app.Configs.Constants.GcpRegion)
	if err != nil {
		return fmt.Errorf("in NewStorageClient(): %w", err)
	}
	defer gcsClient.CloseClient()

	projectID, err := utils.GetGcpProjectID(ctx, clientOption)
	if err != nil {
		return fmt.Errorf("in GetGcpProjectID(): %w", err)
	}
	bqClient, err := mybigquery.NewBigqueryClient(ctx, projectID, clientOption, app.Configs.Constants.GcpRegion)
	if err != nil {
		return fmt.Errorf("in NewBigqueryClient(): %w", err)
	}
	defer bqClient.CloseClient()

	collections := []string{repository.UserActivities, repository.OrderHistory}
	gcsTargetFolderName, err := gcsClient.GetGcsYesterdayExportFolderName(ctx, app.Configs.Constants.GcsFirestoreExportBucketName, collections)
	if err != nil {
		return fmt.Errorf("in GetGcsYesterdayExportFolderName(): %w", err)
	}
	slog.InfoContext(ctx, "GCS export folder resolved")

	if err := bqClient.ReadCollectionsFromGcs(
		ctx,
		gcsTargetFolderName,
		app.Configs.Constants.GcsFirestoreExportBucketName,
		collections,
	); err != nil {
		return fmt.Errorf("in ReadCollectionsFromGcs(): %w", err)
	}
	slog.Info("successfully transfer yesterday's user activities and order history to bigquery.")
	return nil
}
