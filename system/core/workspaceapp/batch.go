package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
)

// OrganizeDB 1分ごとに処理を行う。
// - 自動退室予定時刻(until)を過ぎているルーム内のユーザーを退室させる。
// - CurrentStateUntilを過ぎている休憩中のユーザーを作業再開させる。
// - 一時着席制限ブラックリスト・ホワイトリストのuntilを過ぎているドキュメントを削除する。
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

	slog.Info("一時着席制限ブラックリスト・ホワイトリストのクリーニング")
	if err := app.OrganizeDBDeleteExpiredSeatLimits(ctx, isMemberRoom); err != nil {
		return fmt.Errorf("in OrganizeDBDeleteExpiredSeatLimits(): %w", err)
	}

	return nil
}

func (app *WorkspaceApp) OrganizeDBAutoExit(ctx context.Context, isMemberRoom bool) error {
	candidateSeatsSnapshot, err := app.Repository.ReadSeatsExpiredUntil(ctx, app.currentTime(), isMemberRoom)
	if err != nil {
		return fmt.Errorf("in ReadSeatsExpiredUntil(): %w", err)
	}
	slog.Info("自動退室候補" + strconv.Itoa(len(candidateSeatsSnapshot)) + "人")

	for _, seatSnapshot := range candidateSeatsSnapshot {
		liveChatMessage := ""
		txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			liveChatMessage = ""        // リトライされても前の試行の結果を持ち越さない
			jstNow := app.currentTime() // スナップショットごとに最新の時刻を取得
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

			autoExit := seat.Until.Before(jstNow) // 自動退室時刻を過ぎていたら自動退室

			// 以下書き込みのみ

			// 自動退室時刻による退室処理
			if autoExit {
				workSegments, err := app.Repository.ReadWorkStateSegmentsBySessionID(ctx, seatSnapshot.SessionID)
				if err != nil {
					return fmt.Errorf("in ReadWorkStateSegmentsBySessionID(): %w", err)
				}

				workedTimeSec, addedRP, err := app.exitRoom(ctx, tx, isMemberRoom, seat, &userDoc, workSegments)
				if err != nil {
					return fmt.Errorf("%sさん（%s）の退室処理中にエラーが発生しました: %w", app.ProcessedUserDisplayName, app.ProcessedUserID, err)
				}
				var rpEarned string
				if userDoc.RankVisible {
					rpEarned = i18nmsg.CommandRpEarned(addedRP)
				}
				seatIDStr := presenter.SeatIDStr(seat.SeatID, isMemberRoom)
				liveChatMessage = i18nmsg.CommandExit(app.ProcessedUserDisplayName, workedTimeSec/60, seatIDStr, rpEarned)
			}

			return nil
		})
		if txErr != nil {
			app.MessageToOwnerWithError(ctx, "failed transaction", txErr)
			continue // txErr != nil でもreturnではなく次に進む
		}
		if liveChatMessage != "" {
			app.MessageToLiveChat(ctx, liveChatMessage)
		}
	}
	return nil
}

func (app *WorkspaceApp) OrganizeDBResume(ctx context.Context, isMemberRoom bool) error {
	candidateSeatsSnapshot, err := app.Repository.ReadSeatsExpiredBreakUntil(ctx, app.currentTime(), isMemberRoom)
	if err != nil {
		return fmt.Errorf("in ReadSeatsExpiredBreakUntil(): %w", err)
	}
	slog.Info("作業再開候補" + strconv.Itoa(len(candidateSeatsSnapshot)) + "人")

	for _, seatSnapshot := range candidateSeatsSnapshot {
		liveChatMessage := ""
		txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
			liveChatMessage = ""        // リトライされても前の試行の結果を持ち越さない
			jstNow := app.currentTime() // snapshotごとに最新の時刻を取得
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

			resume := seat.State == repository.BreakState && seat.CurrentStateUntil.Before(jstNow)

			// 以下書き込みのみ

			if resume { // 作業再開処理
				breakSegment, err := seat.GenerateWorkSegment(jstNow, isMemberRoom)
				if err != nil {
					return fmt.Errorf("in GenerateWorkSegment(): %w", err)
				}
				if err := app.Repository.CreateWorkSegmentDoc(ctx, tx, breakSegment); err != nil {
					return fmt.Errorf("in CreateWorkSegmentDoc(): %w", err)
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
			app.MessageToOwnerWithError(ctx, "failed transaction", txErr)
			continue // txErr != nil でもreturnではなく次に進む
		}
		if liveChatMessage != "" {
			app.MessageToLiveChat(ctx, liveChatMessage)
		}
	}
	return nil
}

func (app *WorkspaceApp) OrganizeDBDeleteExpiredSeatLimits(ctx context.Context, isMemberRoom bool) error {
	jstNow := app.currentTime()
	// white list
	for {
		iter := app.Repository.Get500SeatLimitsAfterUntilInWHITEList(ctx, jstNow, isMemberRoom)
		count, err := app.DeleteIteratorDocs(ctx, iter)
		if err != nil {
			return fmt.Errorf("in DeleteIteratorDocs(): %w", err)
		}
		if count == 0 {
			break
		}
	}

	// black list
	for {
		iter := app.Repository.Get500SeatLimitsAfterUntilInBLACKList(ctx, jstNow, isMemberRoom)
		count, err := app.DeleteIteratorDocs(ctx, iter)
		if err != nil {
			return fmt.Errorf("in DeleteIteratorDocs(): %w", err)
		}
		if count == 0 {
			break
		}
	}
	return nil
}

func (app *WorkspaceApp) OrganizeDBForceMove(ctx context.Context, seatsSnapshot []repository.SeatDoc, isMemberSeat bool) error {
	slog.Info(utils.NameOf(app.OrganizeDBForceMove), "isMemberSeat", isMemberSeat, "len(seatsSnapshot)", len(seatsSnapshot))
	for _, seatSnapshot := range seatsSnapshot {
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
					return fmt.Errorf("%sさん（%s）の席移動処理中にエラーが発生しました: %w", app.ProcessedUserDisplayName, app.ProcessedUserID, err)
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
			app.MessageToLiveChat(ctx, i18nmsg.OthersForceMove(app.ProcessedUserDisplayName, seatIDStr))

			inOption := systemSeatMoveInOption(seatSnapshot, isMemberSeat, app.currentTime())
			if err := app.In(ctx, &inOption); err != nil {
				return fmt.Errorf("%sさん（%s）の自動席移動処理中にエラーが発生しました: %w", app.ProcessedUserDisplayName, app.ProcessedUserID, err)
			}
		}
	}
	return nil
}

func (app *WorkspaceApp) DailyOrganizeDB(ctx context.Context) ([]string, error) {
	slog.Info(utils.NameOf(app.DailyOrganizeDB))
	var ownerMessage string

	slog.Info("一時的累計作業時間をリセット")
	dailyResetCount, err := app.ResetDailyTotalStudyTime(ctx)
	if err != nil {
		return []string{}, fmt.Errorf("in ResetDailyTotalStudyTime(): %w", err)
	}
	ownerMessage += "\nsuccessfully reset daily total study time. (" + strconv.Itoa(dailyResetCount) + " users)"

	slog.Info("RP関連の情報更新・ペナルティ処理を行うユーザーのIDのリストを取得")
	userIDsToProcessRP, err := app.GetUserIDsToProcessRP(ctx)
	if err != nil {
		return []string{}, fmt.Errorf("in GetUserIDsToProcessRP(): %w", err)
	}

	ownerMessage += "\n過去31日以内に入室した人数（RP処理対象）: " + strconv.Itoa(len(userIDsToProcessRP))
	ownerMessage += "\n本日のDailyOrganizeDB()処理が完了しました（RP更新処理以外）。"
	app.MessageToOwner(ctx, ownerMessage)
	slog.Info("finished " + utils.NameOf(app.DailyOrganizeDB))
	return userIDsToProcessRP, nil
}

func (app *WorkspaceApp) ResetDailyTotalStudyTime(ctx context.Context) (int, error) {
	slog.Info(utils.NameOf(app.ResetDailyTotalStudyTime))
	// 時間がかかる処理なのでトランザクションはなし
	previousDate := app.Configs.Constants.LastResetDailyTotalStudySec.In(timeutil.JapanLocation())
	now := app.currentTime()
	isDifferentDay := now.Year() != previousDate.Year() || now.Month() != previousDate.Month() || now.Day() != previousDate.Day() // TODO: isDifferentDay := !timeutil.DateEqualJST(now, previousDate)
	if isDifferentDay && now.After(previousDate) {
		userIter := app.Repository.GetAllNonDailyZeroUserDocs(ctx)
		defer userIter.Stop()
		count := 0
		for {
			doc, err := userIter.Next()
			if errors.Is(err, iterator.Done) {
				break
			}
			if err != nil {
				return 0, fmt.Errorf("in userIter.Next(): %w", err)
			}
			if err := app.Repository.ResetDailyTotalStudyTime(ctx, doc.Ref); err != nil {
				return 0, fmt.Errorf("in ResetDailyTotalStudyTime(): %w", err)
			}
			count += 1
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

func (app *WorkspaceApp) UpdateUserRPBatch(ctx context.Context, userIDs []string, timeLimitSeconds int) []string {
	startTime := app.currentTime()
	var doneUserIDs []string
	for _, userID := range userIDs {
		// 時間チェック
		now := app.currentTime()
		duration := now.Sub(startTime)
		if int(duration.Seconds()) > timeLimitSeconds {
			return userIDs
		}

		// 処理
		if err := app.UpdateUserRP(ctx, userID, now); err != nil {
			app.MessageToOwnerWithError(ctx, "failed to UpdateUserRP, while processing "+userID, err)
			// pass. mark user as done
		}
		doneUserIDs = append(doneUserIDs, userID)
	}

	var remainingUserIDs []string
	for _, userID := range userIDs {
		if utils.Contains(doneUserIDs, userID) {
			continue
		} else {
			remainingUserIDs = append(remainingUserIDs, userID)
		}
	}
	return remainingUserIDs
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

		lastPenaltyImposedDays, isContinuousActive, currentActivityStateStarted, rankPoint, err := utils.DailyUpdateRankPoint(
			userDoc.LastPenaltyImposedDays, userDoc.IsContinuousActive, userDoc.CurrentActivityStateStarted,
			userDoc.RankPoint, userDoc.LastEntered, userDoc.LastExited, jstNow)
		if err != nil {
			return fmt.Errorf("in DailyUpdateRankPoint(): %w", err)
		}

		// 変更項目がある場合のみ変更
		if lastPenaltyImposedDays != userDoc.LastPenaltyImposedDays {
			if err := app.Repository.UpdateUserLastPenaltyImposedDays(ctx, tx, userID, lastPenaltyImposedDays); err != nil {
				return fmt.Errorf("in UpdateUserLastPenaltyImposedDays(): %w", err)
			}
		}
		if isContinuousActive != userDoc.IsContinuousActive || !currentActivityStateStarted.Equal(userDoc.CurrentActivityStateStarted) {
			if err := app.Repository.UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(ctx, tx, userID, isContinuousActive, currentActivityStateStarted); err != nil {
				return fmt.Errorf("in UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(): %w", err)
			}
		}
		if rankPoint != userDoc.RankPoint {
			if err := app.Repository.UpdateUserRankPoint(tx, userID, rankPoint); err != nil {
				return fmt.Errorf("in UpdateUserRankPoint(): %w", err)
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

func (app *WorkspaceApp) BackupCollectionHistoryFromGcsToBigquery(ctx context.Context, clientOption option.ClientOption) error {
	slog.Info(utils.NameOf(app.BackupCollectionHistoryFromGcsToBigquery))
	return app.transferAndPurgeCollectionHistory(ctx, func(ctx context.Context) error {
		return app.transferYesterdayCollectionHistoryToBigquery(ctx, clientOption)
	})
}

// transferAndPurgeCollectionHistory は日次バッチの履歴処理の本体。前回の転送と別の日であれば、
// transfer（前日分の BigQuery 転送）が成功したときだけ、保持期間を過ぎた Firestore の履歴
// （生ライブチャットを含む）を削除し、最終転送日時を更新する。
func (app *WorkspaceApp) transferAndPurgeCollectionHistory(ctx context.Context, transfer func(context.Context) error) error {
	// 時間がかかる処理なのでトランザクションはなし
	previousDate := app.Configs.Constants.LastTransferCollectionHistoryBigquery.In(timeutil.JapanLocation())
	now := app.currentTime()
	isDifferentDay := now.Year() != previousDate.Year() || now.Month() != previousDate.Month() || now.Day() != previousDate.Day()
	if !isDifferentDay || !now.After(previousDate) {
		app.MessageToOwner(ctx, "yesterday's collection histories are already reset today.")
		return nil
	}
	if err := transfer(ctx); err != nil {
		return err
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
	return nil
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

	gcsTargetFolderName, err := gcsClient.GetGcsYesterdayExportFolderName(ctx, app.Configs.Constants.GcsFirestoreExportBucketName)
	if err != nil {
		return fmt.Errorf("in GetGcsYesterdayExportFolderName(): %w", err)
	}
	slog.InfoContext(ctx, "GCS export folder resolved")

	if err := bqClient.ReadCollectionsFromGcs(
		ctx,
		gcsTargetFolderName,
		app.Configs.Constants.GcsFirestoreExportBucketName,
		[]string{repository.UserActivities, repository.OrderHistory},
	); err != nil {
		return fmt.Errorf("in ReadCollectionsFromGcs(): %w", err)
	}
	slog.Info("successfully transfer yesterday's user activities and order history to bigquery.")
	return nil
}
