package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/internal/logging"
)

func (app *WorkspaceApp) Report(ctx context.Context, reportOption *utils.ReportOption) error {
	if reportOption.Message == "" { // !reportのみは不可
		app.MessageToLiveChat(ctx, i18nmsg.CommandReportNoMessage(app.ProcessedUserDisplayName))
		return nil
	}

	ownerMessage := i18nmsg.CommandReportOwner(utils.ReportCommand, app.ProcessedUserID, app.ProcessedUserDisplayName, reportOption.Message)
	ownerErr := app.MessageToOwnerOrError(ctx, ownerMessage)
	if ownerErr != nil {
		slog.ErrorContext(ctx, "failed to send message to owner", logging.ErrorClassAttrs("delivery_failed", ownerErr)...)
	}

	messageForModerators := i18nmsg.CommandReportModerators(utils.ReportCommand, app.ProcessedUserDisplayName, reportOption.Message)
	moderatorsErr := app.MessageToModerators(ctx, messageForModerators)
	if moderatorsErr != nil {
		// モデレーターへ送ろうとした通報の文（表示名・本文）と、Discord の応答本文は、オーナーへ重ねて送らない。
		app.MessageToOwner(ctx, fmt.Sprintf("直前の通報をモデレーターへ送れませんでした（%d文字）。必要ならモデレーターへ共有してください。エラー詳細: %s",
			utf8.RuneCountInString(messageForModerators), logging.ErrorSummary(moderatorsErr)))
	}

	// どちらか一方に届いていれば通報は伝わっているので、だれにも届かなかったときだけ送り直しをお願いする。
	if ownerErr != nil && moderatorsErr != nil {
		app.MessageToLiveChat(ctx, i18nmsg.CommandReportUndelivered(app.ProcessedUserDisplayName))
		return nil
	}
	app.MessageToLiveChat(ctx, i18nmsg.CommandReportAlert(app.ProcessedUserDisplayName))
	return nil
}

// seatTargetGuard は、!kick / !block が対象にした席の利用者を、トランザクションの再試行をまたいで覚える。
// Firestore は競合したトランザクションを同じ関数でやり直すため、やり直しの間に席の人が入れ替わると、
// 読み直した席には、モデレーターが指定した時点とは別の人が座っている。最初に見た席の状態（空席か、誰が座っていたか）と
// 違う状態を見たら、何もせずに止める。退室もブロックも取り消しにくいので、判断に迷うときは実行しない側に倒す。
type seatTargetGuard struct {
	observed bool
	occupied bool
	userID   string
	session  string
}

// admit は、今の試行で見た席（空席なら nil）が最初に見た状態と同じときだけ true を返す。最初の呼び出しは状態を覚えて true を返す。
func (g *seatTargetGuard) admit(seat *repository.SeatDoc) bool {
	occupied := seat != nil
	var userID, session string
	if occupied {
		userID, session = seat.UserID, seat.SessionID
	}
	if !g.observed {
		g.observed, g.occupied, g.userID, g.session = true, occupied, userID, session
		return true
	}
	return g.occupied == occupied && g.userID == userID && g.session == session
}

// moderationCommandName は、返信に書くコマンド名を、メンバー席への操作なら `/` 付きの名前にする。
func moderationCommandName(generalName, memberName string, isTargetMemberSeat bool) string {
	if isTargetMemberSeat {
		return memberName
	}
	return generalName
}

// exitSeatOccupant は、tx の中で読んだ席の利用者を、本人の操作によらず退室させ、作業時間（秒）を返す。
// 対象は席の利用者で、app.ProcessedUser とは限らない。
func (app *WorkspaceApp) exitSeatOccupant(ctx context.Context, tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) (int, error) {
	userDoc, err := app.Repository.ReadUser(ctx, tx, seat.UserID)
	if err != nil {
		return 0, fmt.Errorf("in ReadUser: %w", err)
	}
	workSegments, err := app.Repository.ReadWorkStateSegmentsBySessionID(ctx, seat.SessionID)
	if err != nil {
		return 0, fmt.Errorf("in ReadWorkStateSegmentsBySessionID: %w", err)
	}
	return app.exitRoom(ctx, tx, isMemberSeat, seat, &userDoc, workSegments)
}

func (app *WorkspaceApp) Kick(ctx context.Context, kickOption *utils.KickOption) error {
	targetSeatID := kickOption.SeatID
	isTargetMemberSeat := kickOption.IsTargetMemberSeat
	var replyMessage string

	// commanderはモデレーターもしくはチャットオーナーか
	if !app.ProcessedUserIsModeratorOrOwner {
		app.MessageToLiveChat(ctx, i18nmsg.CommandPermission(app.ProcessedUserDisplayName, utils.KickCommand))
		return nil
	}

	var moderatorLog string // コミット後にモデレーターへ送るログ。空なら送らない。
	seatIDStr := presenter.SeatIDStr(targetSeatID, isTargetMemberSeat)
	var target seatTargetGuard // トランザクションの再試行をまたいで、最初に見た席の利用者を覚える。
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""
		moderatorLog = ""

		// 席を読むのは試行ごとに1回だけにし、読めた結果をすぐ target に覚える。次の読み取りで試行が中断されても、
		// やり直しの試行で見た利用者を、モデレーターが指定した時点の利用者として扱わない。
		// 席の文書がなければ、席数の範囲外でも空席と同じ返信になる。
		targetSeat, err := app.Repository.ReadSeat(ctx, tx, targetSeatID, isTargetMemberSeat)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				if !target.admit(nil) {
					replyMessage = i18nmsg.CommandSeatChanged(app.ProcessedUserDisplayName, seatIDStr, moderationCommandName(utils.KickCommand, utils.MemberKickCommand, isTargetMemberSeat))
					return nil
				}
				replyMessage = i18nmsg.CommandUnused(app.ProcessedUserDisplayName)
				return nil
			}
			return fmt.Errorf("in ReadSeat: %w", err)
		}
		// 再試行の間に席の人が入れ替わっていたら、後から座った人を退室させない。
		if !target.admit(&targetSeat) {
			replyMessage = i18nmsg.CommandSeatChanged(app.ProcessedUserDisplayName, seatIDStr, moderationCommandName(utils.KickCommand, utils.MemberKickCommand, isTargetMemberSeat))
			return nil
		}

		replyMessage = i18nmsg.CommandKickKick(app.ProcessedUserDisplayName, seatIDStr, targetSeat.UserDisplayName)

		workedTimeSec, exitErr := app.exitSeatOccupant(ctx, tx, targetSeat, isTargetMemberSeat)
		if exitErr != nil {
			return fmt.Errorf("対象の利用者（%s）のkick退室処理中にエラーが発生しました: %w", targetSeat.UserID, exitErr)
		}
		replyMessage += i18nmsg.CommandExit(targetSeat.UserDisplayName, workedTimeSec/60, seatIDStr)

		moderatorLog = app.ProcessedUserDisplayName + "さん、" + seatIDStr + "番席のユーザーをkickしました。\n" +
			"チャンネル名: " + targetSeat.UserDisplayName + "\n" +
			"作業名: " + targetSeat.WorkName + "\n" +
			"入室時間: " + strconv.Itoa(workedTimeSec/60) + "分\n" +
			"チャンネルURL: https://youtube.com/channel/" + targetSeat.UserID
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Kick()", "txErr", txErr)
		app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
		return txErr
	}
	// 退室はコミット済みなので、ログ送信に失敗しても返信は退室結果のままにする
	var logErr error
	if moderatorLog != "" {
		if err := app.LogToModerators(ctx, moderatorLog); err != nil {
			logErr = fmt.Errorf("failed LogToModerators(): %w", err)
		}
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return logErr
}

func (app *WorkspaceApp) Check(ctx context.Context, checkOption *utils.CheckOption) error {
	jstNow := app.currentTime()
	targetSeatID := checkOption.SeatID
	isTargetMemberSeat := checkOption.IsTargetMemberSeat

	var replyMessage string
	var moderatorLog string // コミット後にモデレーターへ送る座席情報。空なら送らない。
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""
		moderatorLog = ""

		// commanderはモデレーターかチャットオーナーか
		if !app.ProcessedUserIsModeratorOrOwner {
			replyMessage = i18nmsg.CommandPermission(app.ProcessedUserDisplayName, utils.CheckCommand)
			return nil
		}

		// ターゲットの座席は誰か使っているか
		{
			isSeatVacant, err := app.IfSeatVacant(ctx, tx, targetSeatID, isTargetMemberSeat)
			if err != nil {
				return fmt.Errorf("in IfSeatVacant: %w", err)
			}
			if isSeatVacant {
				replyMessage = i18nmsg.CommandUnused(app.ProcessedUserDisplayName)
				return nil
			}
		}
		// 座席情報を表示する
		seat, err := app.Repository.ReadSeat(ctx, tx, targetSeatID, isTargetMemberSeat)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				replyMessage = i18nmsg.CommandUnused(app.ProcessedUserDisplayName)
				return nil
			}
			return fmt.Errorf("in ReadSeat: %w", err)
		}
		sinceMinutes := int(timeutil.NoNegativeDuration(jstNow.Sub(seat.EnteredAt)).Minutes())
		untilMinutes := seat.RemainingWorkMin(jstNow)
		seatIDStr := presenter.SeatIDStr(targetSeatID, isTargetMemberSeat)
		moderatorLog = app.ProcessedUserDisplayName + "さん、" + seatIDStr + "番席のユーザー情報です。\n" +
			"チャンネル名: " + seat.UserDisplayName + "\n" + "入室時間: " + strconv.Itoa(sinceMinutes) + "分\n" +
			"作業名: " + seat.WorkName + "\n" +
			"自動退室まで" + strconv.Itoa(untilMinutes) + "分\n" +
			"チャンネルURL: https://youtube.com/channel/" + seat.UserID
		replyMessage = i18nmsg.CommandSent(app.ProcessedUserDisplayName)
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Check()", "txErr", txErr)
		app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
		return txErr
	}
	if moderatorLog != "" {
		if err := app.LogToModerators(ctx, moderatorLog); err != nil {
			app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
			return fmt.Errorf("failed LogToModerators(): %w", err)
		}
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return nil
}

func (app *WorkspaceApp) Block(ctx context.Context, blockOption *utils.BlockOption) error {
	targetSeatID := blockOption.SeatID
	isTargetMemberSeat := blockOption.IsTargetMemberSeat

	var replyMessage string
	var bannedUserID string // コミット後にブロックするユーザー。空ならブロックしない。
	var moderatorLog string
	seatIDStr := presenter.SeatIDStr(targetSeatID, isTargetMemberSeat)
	var target seatTargetGuard // トランザクションの再試行をまたいで、最初に見た席の利用者を覚える。
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""
		bannedUserID = ""
		moderatorLog = ""

		// commanderはモデレーターかチャットオーナーか
		if !app.ProcessedUserIsModeratorOrOwner {
			replyMessage = i18nmsg.CommandPermission(app.ProcessedUserDisplayName, utils.BlockCommand)
			return nil
		}

		// 席を読むのは試行ごとに1回だけにし、読めた結果をすぐ target に覚える。次の読み取りで試行が中断されても、
		// やり直しの試行で見た利用者を、モデレーターが指定した時点の利用者として扱わない。
		// 席の文書がなければ、席数の範囲外でも空席と同じ返信になる。
		targetSeat, err := app.Repository.ReadSeat(ctx, tx, targetSeatID, isTargetMemberSeat)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				if !target.admit(nil) {
					replyMessage = i18nmsg.CommandSeatChanged(app.ProcessedUserDisplayName, seatIDStr, moderationCommandName(utils.BlockCommand, utils.MemberBlockCommand, isTargetMemberSeat))
					return nil
				}
				replyMessage = i18nmsg.CommandUnused(app.ProcessedUserDisplayName)
				return nil
			}
			return fmt.Errorf("in ReadSeat: %w", err)
		}
		// 再試行の間に席の人が入れ替わっていたら、後から座った人を退室もブロックもしない。
		if !target.admit(&targetSeat) {
			replyMessage = i18nmsg.CommandSeatChanged(app.ProcessedUserDisplayName, seatIDStr, moderationCommandName(utils.BlockCommand, utils.MemberBlockCommand, isTargetMemberSeat))
			return nil
		}
		replyMessage = i18nmsg.CommandBlockBlock(app.ProcessedUserDisplayName, seatIDStr, targetSeat.UserDisplayName)

		workedTimeSec, exitErr := app.exitSeatOccupant(ctx, tx, targetSeat, isTargetMemberSeat)
		if exitErr != nil {
			return fmt.Errorf("対象の利用者（%s）の強制退室処理中にエラーが発生しました: %w", targetSeat.UserID, exitErr)
		}
		replyMessage += i18nmsg.CommandExit(targetSeat.UserDisplayName, workedTimeSec/60, seatIDStr)

		bannedUserID = targetSeat.UserID
		moderatorLog = app.ProcessedUserDisplayName + "さん、" + seatIDStr + "番席のユーザーをblockしました。\n" +
			"チャンネル名: " + targetSeat.UserDisplayName + "\n" +
			"作業名: " + targetSeat.WorkName + "\n" +
			"入室時間: " + strconv.Itoa(workedTimeSec/60) + "分\n" +
			"チャンネルURL: https://youtube.com/channel/" + targetSeat.UserID
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Block()", "txErr", txErr)
		app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
		return txErr
	}
	// YouTube APIによるブロックはロールバックできないため、退室のコミット後に1回だけ行う。
	// 退室はコミット済みで同じ座席への!blockは再実行できないため、ブロックに失敗した場合は
	// 対象のチャンネルIDを含むエラーを呼び出し元へ返し、管理者が手動でブロックできるようにする。
	if bannedUserID != "" {
		if err := app.BanUser(ctx, bannedUserID); err != nil {
			app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
			return fmt.Errorf("ban user %s after exit was committed: %w", bannedUserID, err)
		}
	}
	var logErr error
	if moderatorLog != "" {
		if err := app.LogToModerators(ctx, moderatorLog); err != nil {
			logErr = fmt.Errorf("failed LogToModerators(): %w", err)
		}
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return logErr
}

// blockedUserExitTimeout は、NG ワードに一致した人を席から外す処理の期限。Firestore の応答が止まっても、
// 続くブロックとほかの人の発言の処理を長く止めず、Bot の停止の期限（cmd/youtube-bot の drainTimeout）にも収まる長さにする。
const blockedUserExitTimeout = 10 * time.Second

// blockForUnwantedWord は、NG ワードに一致した人を、席に座っていれば退室させてからブロックし、moderatorLog をモデレーターへ記録する。
//
// 順番は !block と同じ。ただし、!block のように打ち直す人がいないので、退室に失敗してもブロックは行う。
// ライブチャットには何も投稿しない。表示名が NG ワードに一致することがあり、退室の案内に書くと Bot がその言葉を流してしまう。
// 退室の失敗は、ブロックの失敗と一緒に、オーナーへ知らせるエラーとして返す。
func (app *WorkspaceApp) blockForUnwantedWord(ctx context.Context, userID, moderatorLog string) error {
	exited, exitErr := app.exitBlockedUser(ctx, userID)
	if exitErr != nil {
		// 期限切れでは、応答が届かなかっただけで、退室が確定していることがある。
		exitErr = fmt.Errorf("禁止ワードに一致した利用者（%s）を席から外せなかった可能性があります。画面で席を確認してください: %w", userID, exitErr)
	}
	if err := app.BanUser(ctx, userID); err != nil {
		exitedNote := ""
		if exited {
			exitedNote = "席からは外しました。"
		}
		return errors.Join(exitErr, fmt.Errorf("禁止ワードに一致した利用者（%s）を YouTube でブロックできませんでした。%sこの発言と、この後%d分間の発言は処理しません: %w",
			userID, exitedNote, int(recentBlockDuration.Minutes()), err))
	}
	return errors.Join(exitErr, app.LogToModerators(ctx, moderatorLog))
}

// exitBlockedUser は、userID が席に座っていれば退室させ、退室させたかを返す。ライブチャットには何も投稿しない。
func (app *WorkspaceApp) exitBlockedUser(ctx context.Context, userID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, blockedUserExitTimeout)
	defer cancel()
	exited := false
	err := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		exited = false // リトライされても前の試行の結果を持ち越さない
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, userID)
		if err != nil {
			return fmt.Errorf("in IsUserInRoom: %w", err)
		}
		if !isInMemberRoom && !isInGeneralRoom {
			return nil
		}
		seat, err := app.CurrentSeat(ctx, tx, userID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("in CurrentSeat: %w", err)
		}
		if _, err := app.exitSeatOccupant(ctx, tx, seat, isInMemberRoom); err != nil {
			return err
		}
		exited = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return exited, nil
}
