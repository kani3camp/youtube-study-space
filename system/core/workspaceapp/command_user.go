package workspaceapp

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"

	"cloud.google.com/go/firestore"
)

func (app *WorkspaceApp) ShowUserInfo(ctx context.Context, infoOption *utils.InfoOption) error {
	var replyMessage string
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""

		totalStudyDuration, dailyTotalStudyDuration, err := app.GetUserRealtimeTotalStudyDurations(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in app.GetUserRealtimeTotalStudyDurations(): %w", err)
		}
		dailyTotalTimeStr := timeutil.DurationToString(dailyTotalStudyDuration)
		totalTimeStr := timeutil.DurationToString(totalStudyDuration)
		replyMessage += i18nmsg.CommandUserInfoBase(app.ProcessedUserDisplayName, dailyTotalTimeStr, totalTimeStr)

		userDoc, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in app.Repository.ReadUser: %w", err)
		}

		// 連続日数は、詳細（d）の指定にかかわらず出す。連続していない利用者には「なし」と出す。
		// 最後に活動した日が昨日なら昨日までを数える（今日はまだ来ていないだけで、連続は切れていない）。
		now := app.currentTime()
		streakDays := 0
		if userDoc.IsContinuousActive {
			isInRoom, err := app.isInRoomForLastActive(ctx, tx, app.ProcessedUserID, userDoc)
			if err != nil {
				return fmt.Errorf("in isInRoomForLastActive(): %w", err)
			}
			streakDays = streakDaysAt(userDoc, isInRoom, now)
		}
		if streakDays > 0 {
			replyMessage += i18nmsg.CommandUserInfoStreak(streakDays)
		} else {
			replyMessage += i18nmsg.CommandUserInfoStreakNone()
		}

		if infoOption.ShowDetails {
			if userDoc.DefaultStudyMin == 0 {
				replyMessage += i18nmsg.CommandUserInfoDefaultWorkOff()
			} else {
				replyMessage += i18nmsg.CommandUserInfoDefaultWork(userDoc.DefaultStudyMin)
			}

			if userDoc.FavoriteColor == "" {
				replyMessage += i18nmsg.CommandUserInfoFavoriteColorOff()
			} else {
				replyMessage += i18nmsg.CommandUserInfoFavoriteColor(utils.ColorCodeToColorName(userDoc.FavoriteColor))
			}

			replyMessage += i18nmsg.CommandUserInfoRegisterDate(userDoc.RegistrationDate.In(timeutil.JapanLocation()).Format("2006年01月02日"))
		}
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in ShowUserInfo()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

// streakDaysAt は、now に見せる連続日数を返す。連続していなければ 0。
// isInRoom は、入退室の時刻だけでは入室中か決まらない利用者にだけ使う（isInRoomForLastActive）。
func streakDaysAt(user repository.UserDoc, isInRoom bool, now time.Time) int {
	if !user.IsContinuousActive {
		return 0
	}
	lastActiveAt := utils.LastActiveAt(user.LastEntered, user.LastExited, isInRoom, now)
	return utils.ContinuousActiveDayNumber(user.CurrentActivityStateStarted, lastActiveAt, now)
}

func (app *WorkspaceApp) My(ctx context.Context, myOptions []utils.MyOption) error {
	// ユーザードキュメントが既に存在する場合、未登録のプロパティは保存時に自動で作成され、
	// 読み込み時に存在しないプロパティにも自動で初期値が割り当てられる。
	// ただし、ユーザードキュメント自体が存在しない場合は、書き込んでもエラーにならない一方、登録日が記録されないため事前の登録が必要。

	// オプションが1つ以上指定されているか？
	if len(myOptions) == 0 {
		app.MessageToLiveChat(ctx, i18nmsg.CommandOptionWarn(app.ProcessedUserDisplayName))
		return nil
	}

	replyMessage := ""
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""

		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom

		var currentSeat repository.SeatDoc
		if isInRoom {
			currentSeat, err = app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("failed app.CurrentSeat(): %w", err)
			}
		}
		realTimeTotalStudyDuration, _, err := app.GetUserRealtimeTotalStudyDurations(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in RetrieveRealtimeTotalStudyDuration: %w", err)
		}
		realTimeTotalStudySec := int(realTimeTotalStudyDuration.Seconds())

		// これ以降は書き込みのみ

		replyMessage = i18nmsg.CommonSir(app.ProcessedUserDisplayName)
		for _, myOption := range myOptions {
			switch myOption.Type {
			case utils.RetiredRank:
				// ランク機能は終了している。何も変更せず、終了の案内だけを返す。
				replyMessage += i18nmsg.CommandRankEnded()
			case utils.DefaultStudyMin:
				if err := app.Repository.UpdateUserDefaultStudyMin(tx, app.ProcessedUserID, myOption.IntValue); err != nil {
					return fmt.Errorf("in UpdateUserDefaultStudyMin: %w", err)
				}
				// 値が0の場合は設定をリセットする。
				if myOption.IntValue == 0 {
					replyMessage += i18nmsg.CommandMyResetDefaultWork()
				} else {
					replyMessage += i18nmsg.CommandMySetDefaultWork(myOption.IntValue)
				}
			case utils.FavoriteColor:
				// 値が""の場合は設定をリセットする。
				colorCode := utils.ColorNameToColorCode(myOption.StringValue)
				if err := app.Repository.UpdateUserFavoriteColor(tx, app.ProcessedUserID, colorCode); err != nil {
					return fmt.Errorf("in UpdateUserFavoriteColor: %w", err)
				}
				if myOption.StringValue == "" {
					replyMessage += i18nmsg.CommandMyResetFavoriteColor()
				} else {
					replyMessage += i18nmsg.CommandMySetFavoriteColor()
					if !utils.CanUseFavoriteColor(realTimeTotalStudySec) {
						replyMessage += i18nmsg.CommandMyAlertFavoriteColor(utils.FavoriteColorAvailableThresholdHours)
					}
				}

				// 入室中であれば、座席の色も変える
				if isInRoom {
					seatAppearance, err := utils.GetSeatAppearance(realTimeTotalStudySec, colorCode)
					if err != nil {
						return fmt.Errorf("in GetSeatAppearance: %w", err)
					}

					// 席の色を更新
					currentSeat.Appearance = seatAppearance
					if err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom); err != nil {
						return fmt.Errorf("in app.Repository.UpdateSeat(): %w", err)
					}
				}
			default:
				// pass
			}
		}
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in My()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}
