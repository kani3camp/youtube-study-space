package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"cloud.google.com/go/firestore"

	"app.modules/core/entrytime"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/core/workspaceapp/usecase"
)

// copyInOption は、トランザクションの試行内で InOption を補完しても呼び出し元の値を書き換えないよう、
// MinWorkOrderOption を含めて複製する。
func copyInOption(src *utils.InOption) utils.InOption {
	dst := *src
	workOrder := utils.MinWorkOrderOption{}
	if src.MinWorkOrderOption != nil {
		workOrder = *src.MinWorkOrderOption
	}
	dst.MinWorkOrderOption = &workOrder
	return dst
}

// exitDueHint は、退室の時刻に達したまま自動退室を待っている作業中の席に、続ける方法を案内する。当てはまらない席では nil を返す。
// 休憩中の席では、休憩が上限の長さに達していると !more で延長できず退室になるため、案内しない。
func exitDueHint(state repository.SeatState, until, now time.Time) presenter.Text {
	if state != repository.WorkState || now.Before(until) {
		return nil
	}
	return func(m *i18nmsg.Messages) string { return m.CommandMoreExitDueHint(utils.MoreCommand) }
}

func (app *WorkspaceApp) In(ctx context.Context, inOption *utils.InOption) error {
	return app.enterOrMoveSeat(ctx, inOption, nil, nil)
}

// enterOrMoveSeat は入室・席移動・同一席でのオプション更新を行い、結果をライブチャットへ返信する。
// systemMove はシステム都合の席移動のときだけ指定する。移動の対象でなくなっていた場合は、何も変更せず、返信もしない。
// timeReading は、inOption の作業名から読み取った時間があるときだけ指定する。時間の指定がない新規入室にだけ使い、
// すでに席に座っていた場合は inOption のまま処理する（同じ席では時間を入室時刻から数えるため、意図より早く退室させてしまう）。
//
// 返事の言語は、inOption の作業名（時間を読み取る前のもの）か、変更する前の今の席の作業名で決める。システム都合の席移動では日本語だけを使う。
func (app *WorkspaceApp) enterOrMoveSeat(ctx context.Context, inOption *utils.InOption, systemMove *systemSeatMove, timeReading *entrytime.Reading) error {
	displayName := app.ProcessedUserDisplayName
	r := reply{japaneseOnly: systemMove != nil}
	var seatWorkName string              // 変更する前の、今の席の作業名
	var timeReadingNotice presenter.Text // 時間を読み取って入室したことと、直し方
	var exitDueNotice presenter.Text     // 退室の時刻に達した席での、続ける方法の案内
	memberRoomHinted := false            // メンバー限定ルームの案内を付けたか
	var firstEntryCounts firstChatWelcomeCounts
	result := usecase.Result{}
	systemMoveSkipped := false
	isTargetMemberSeat := inOption.IsMemberSeat

	if isTargetMemberSeat && !app.ProcessedUserIsMember {
		if app.Configs.Constants.YoutubeMembershipEnabled {
			r.add(func(m *i18nmsg.Messages) string { return m.CommandInMemberSeatForbidden(displayName) })
		} else {
			r.add(func(m *i18nmsg.Messages) string { return m.CommandInMembershipDisabled(displayName) })
		}
		app.postReply(ctx, r, replyLanguageText(inOption.MinWorkOrderOption, ""))
		return nil
	}

	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さず、呼び出し元のオプションも書き換えない
		r = reply{japaneseOnly: systemMove != nil}
		seatWorkName = ""
		timeReadingNotice = nil
		exitDueNotice = nil
		firstEntryCounts = nil
		result = usecase.Result{}
		systemMoveSkipped = false
		option := copyInOption(inOption)

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in IsUserInRoom(): %w", err)
		}
		isInRoom := isInGeneralRoom || isInMemberRoom
		var currentSeat repository.SeatDoc
		if isInRoom { // 現在座っている席を取得
			currentSeat, err = app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in CurrentSeat(): %w", err)
			}
			seatWorkName = currentSeat.WorkName
		}

		if systemMove != nil && (!isInRoom || !systemMove.isTarget(currentSeat, isInMemberRoom)) {
			systemMoveSkipped = true
			return nil
		}

		// 入室中に席番号を指定したか、現在と異なるルーム種別を指定した場合は席移動として扱う。
		// ただし現在座っている席と同じルーム種別・同じ席番号を指定した場合は席移動せず、
		// 同一席に留まって指定されたオプションのみ更新する。
		staysInCurrentSeat := isInRoom && option.IsSeatIDSet && isInMemberRoom == isTargetMemberSeat && option.SeatID == currentSeat.SeatID
		shouldMoveSeat := isInRoom && !staysInCurrentSeat && (option.IsSeatIDSet || isInMemberRoom != isTargetMemberSeat)

		// 新規入室または席移動のときだけ移動先の席を決定する
		if !isInRoom || shouldMoveSeat {
			// 席が指定されているか？
			if option.IsSeatIDSet {
				// 0番席だったら最小番号の空席に決定
				if option.SeatID == 0 {
					maxSeatID := math.MaxInt
					if systemMove != nil {
						maxSeatID = systemMove.maxSeatID
					}
					seatID, err := app.MinAvailableSeatIDForUser(ctx, tx, app.ProcessedUserID, maxSeatID, isTargetMemberSeat)
					if err != nil {
						return fmt.Errorf("in app.MinAvailableSeatIDForUser(): %w", err)
					}
					option.SeatID = seatID
				} else {
					// その席が空いているか？
					{
						isVacant, err := app.IfSeatVacant(ctx, tx, option.SeatID, isTargetMemberSeat)
						if err != nil {
							return fmt.Errorf("in app.IfSeatVacant(): %w", err)
						}
						if !isVacant {
							r.add(presenter.SeatUnavailable(displayName, isTargetMemberSeat, isInRoom))
							return nil
						}
					}
					// ユーザーはその席に対して入室制限を受けてないか？
					{
						isTooMuch, err := app.CheckIfUserSittingTooMuchForSeat(ctx, app.ProcessedUserID, option.SeatID, isTargetMemberSeat)
						if err != nil {
							return fmt.Errorf("in app.CheckIfUserSittingTooMuchForSeat(): %w", err)
						}
						if isTooMuch {
							r.add(presenter.SeatLimited(displayName, isTargetMemberSeat, isInRoom))
							return nil
						}
					}
				}
			} else { // 席の指定なし
				seatID, err := app.RandomAvailableSeatIDForUser(ctx, tx, app.ProcessedUserID, isTargetMemberSeat)
				if err != nil {
					if errors.Is(err, studyspaceerror.ErrNoSeatAvailable) {
						return fmt.Errorf("席数がmax seatに達していて、ユーザーが入室できない事象が発生: %w", err)
					}
					return err
				}
				option.SeatID = seatID
			}
		}

		userDoc, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in ReadUser(): %w", err)
		}

		// 判定と書き込みに使う時刻は、現在席と利用者を確認した後に試行ごとに取得する。
		// 確認より前の時刻だと、並行して確定した自動退室・休憩復帰より過去の時刻で
		// 作業区間を記録し、区間の重複や逆転を生む。
		recordedAt := userDoc.LastExited
		if isInRoom {
			recordedAt = currentSeat.CurrentSegmentStartedAt
		}
		jstNow := app.timeNotBefore(ctx, recordedAt)

		// 新規入室のときだけ、作業時間の既定値と席の色を決める。
		// 席移動では移動元の席と退室後の累計から moveSeat が決め、同じ席に留まる場合はどちらも変えない。
		var seatAppearance repository.SeatAppearance
		if !isInRoom {
			// 作業時間が指定されているか？
			if !option.MinWorkOrderOption.IsDurationMinSet {
				option.MinWorkOrderOption.DurationMin = app.defaultWorkMin(userDoc)
				// 既定の時間と同じなら退室の時刻は変わらないので、作業名もそのまま残す。
				if timeReading != nil && timeReading.Minutes != option.MinWorkOrderOption.DurationMin {
					undoCommand := fmt.Sprintf("%s min %d", utils.ChangeCommand, option.MinWorkOrderOption.DurationMin)
					timeReadingNotice = func(m *i18nmsg.Messages) string {
						return m.CommandInTimeRead(timeReading.Expression, undoCommand)
					}
					option.MinWorkOrderOption.DurationMin = timeReading.Minutes
					option.MinWorkOrderOption.WorkName = timeReading.WorkName
				}
			}

			// ランクから席の色を決定
			seatAppearance, err = app.GetUserRealtimeSeatAppearance(ctx, tx, app.ProcessedUserID)
			if err != nil {
				return fmt.Errorf("in GetUserRealtimeSeatAppearance(): %w", err)
			}
		}

		var totalOrderCount int64
		var targetMenuItem repository.MenuDoc
		var menuUnavailable *usecase.MenuUnavailable
		var orderLimitExceeded bool
		// 注文の日は、!order と同じく自分の時計で決める。席や区間に合わせた jstNow は翌日になり得て、翌日の注文回数を先に使わせてしまう。
		orderedAt := app.currentTime()
		if option.MinWorkOrderOption.IsOrderSet {
			// メンバーでない場合は、本日の注文回数をチェック
			totalOrderCount, err = app.Repository.CountUserOrdersOfTheDay(ctx, app.ProcessedUserID, orderedAt)
			if err != nil {
				return fmt.Errorf("in CountUserOrdersOfTheDay(): %w", err)
			}
			orderLimitExceeded = !app.ProcessedUserIsMember && totalOrderCount >= int64(app.Configs.Constants.MaxDailyOrderCount)

			if !orderLimitExceeded {
				targetMenuItem, menuUnavailable, err = app.resolveMenuOrder(option.MinWorkOrderOption.OrderNum)
				if err != nil {
					return fmt.Errorf("in resolveMenuOrder(): %w", err)
				}
			}
		}

		var workSegments []repository.WorkSegmentDoc
		if shouldMoveSeat {
			workSegments, err = app.Repository.ReadWorkStateSegmentsBySessionID(ctx, currentSeat.SessionID)
			if err != nil {
				return fmt.Errorf("in ReadWorkStateSegmentsBySessionID(): %w", err)
			}
		}

		// =========== 以降は書き込み処理のみ ===========

		// メニュー注文されている場合は、メニューコードをセット
		if option.MinWorkOrderOption.IsOrderSet {
			if orderLimitExceeded {
				result.Add(usecase.OrderLimitExceeded{MaxDailyOrderCount: app.Configs.Constants.MaxDailyOrderCount})
			} else if menuUnavailable != nil {
				// 入室や席移動は成功させ、注文だけを案内する。席のメニューは変えず、注文履歴も作らない。
				result.Add(*menuUnavailable)
				r.japaneseOnly = true // 注文の案内は、ほかの言語では返さない
			} else {
				if isInRoom {
					currentSeat.SetMenuCode(targetMenuItem.Code)
				}

				orderSeatID := option.SeatID
				orderIsMemberSeat := isTargetMemberSeat
				if isInRoom && !shouldMoveSeat {
					orderSeatID = currentSeat.SeatID
					orderIsMemberSeat = isInMemberRoom
				}

				// 注文履歴を作成
				orderHistoryDoc := repository.OrderHistoryDoc{
					UserID:       app.ProcessedUserID,
					MenuCode:     targetMenuItem.Code,
					SeatID:       orderSeatID,
					IsMemberSeat: orderIsMemberSeat,
					OrderedAt:    orderedAt,
				}
				if err := app.Repository.CreateOrderHistoryDoc(ctx, tx, orderHistoryDoc); err != nil {
					return fmt.Errorf("in CreateOrderHistoryDoc: %w", err)
				}

				result.Add(usecase.MenuOrdered{MenuName: targetMenuItem.Name, CountAfter: totalOrderCount + 1})
			}
		}

		if shouldMoveSeat { // 入室中で、席指定またはルーム種別の切り替えがあれば、席移動処理
			workedTimeSec, untilExitMin, err := app.moveSeat(
				ctx,
				tx,
				option.SeatID,
				app.ProcessedUserProfileImageURL,
				isInMemberRoom,
				isTargetMemberSeat,
				*option.MinWorkOrderOption,
				currentSeat,
				&userDoc,
				workSegments, jstNow)
			if err != nil {
				return fmt.Errorf("failed to moveSeat for %s: %w", app.ProcessedUserID, err)
			}

			var workName string
			if option.MinWorkOrderOption.IsWorkNameSet {
				workName = option.MinWorkOrderOption.WorkName
			} else {
				workName = currentSeat.WorkName
			}
			result.Add(usecase.SeatMoved{
				FromSeatID:       currentSeat.SeatID,
				FromIsMemberSeat: isInMemberRoom,
				ToSeatID:         option.SeatID,
				ToIsMemberSeat:   isTargetMemberSeat,
				WorkName:         workName,
				WorkedTimeSec:    workedTimeSec,
				UntilExitMin:     untilExitMin,
			})
			if systemMove == nil { // 本人の !in ではない移動の返信には足さない
				exitDueNotice = exitDueHint(currentSeat.State, jstNow.Add(time.Duration(untilExitMin)*time.Minute), jstNow)
			}
		} else if isInRoom { // 入室中で、同一ルーム種別かつ席指定なし、または現在と同一の席を指定した場合は、指定があったオプションのみ更新処理（席移動なし）
			seatID := currentSeat.SeatID
			r.add(func(m *i18nmsg.Messages) string {
				return m.CommandInAlreadySeat(displayName, presenter.SeatIDStrIn(m, seatID, isInMemberRoom))
			})

			if option.MinWorkOrderOption.IsWorkNameSet {
				// work segmentログ記録
				workSegment, err := currentSeat.GenerateWorkSegment(jstNow, isInMemberRoom)
				if err != nil {
					return fmt.Errorf("in GenerateWorkSegment: %w", err)
				}
				if err := app.createWorkSegment(ctx, tx, workSegment); err != nil {
					return fmt.Errorf("in createWorkSegment: %w", err)
				}

				workName := option.MinWorkOrderOption.WorkName
				currentSeat.SetWorkName(workName)
				r.add(func(m *i18nmsg.Messages) string {
					return presenter.WorkNameChangedIn(m, workName, presenter.SeatIDStrIn(m, seatID, isInMemberRoom))
				})
				currentSeat.SetCurrentSegmentStartedAt(jstNow)
			}

			if option.MinWorkOrderOption.IsDurationMinSet {
				durationMin := option.MinWorkOrderOption.DurationMin
				switch currentSeat.State {
				case repository.WorkState:
					// 作業時間（入室から自動退室までの時間）を変更する
					realtimeEntryDurationMin := int(timeutil.NoNegativeDuration(currentSeat.RealtimeEntryDurationMin(jstNow)).Minutes())
					requestedUntil := currentSeat.EnteredAt.Add(time.Duration(option.MinWorkOrderOption.DurationMin) * time.Minute)

					if requestedUntil.Before(jstNow) {
						// もし現在時刻が指定時間を経過していたら却下
						remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
						r.add(func(m *i18nmsg.Messages) string {
							return m.CommandChangeWorkDurationBefore(durationMin, realtimeEntryDurationMin, remainingWorkMin)
						})
					} else if requestedUntil.After(jstNow.Add(time.Duration(app.Configs.Constants.MaxWorkTimeMin) * time.Minute)) {
						// もし現在時刻より最大延長可能時間以上後なら却下
						remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
						r.add(func(m *i18nmsg.Messages) string {
							return m.CommandChangeWorkDurationAfter(app.Configs.Constants.MaxWorkTimeMin, realtimeEntryDurationMin, remainingWorkMin)
						})
					} else { // それ以外なら延長
						if err := currentSeat.SetWorkDuration(requestedUntil); err != nil {
							return fmt.Errorf("in SetWorkDuration: %w", err)
						}
						remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
						r.add(func(m *i18nmsg.Messages) string {
							return m.CommandChangeWorkDuration(durationMin, realtimeEntryDurationMin, remainingWorkMin)
						})
					}
				case repository.BreakState:
					// 休憩時間を変更
					realtimeBreakDuration := timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.CurrentStateStartedAt))
					requestedUntil := currentSeat.CurrentStateStartedAt.Add(time.Duration(option.MinWorkOrderOption.DurationMin) * time.Minute)

					if requestedUntil.Before(jstNow) {
						// もし現在時刻が指定時間を経過していたら却下
						r.addJapanese(i18nmsg.CommandChangeBreakDurationBefore(option.MinWorkOrderOption.DurationMin, int(realtimeBreakDuration.Minutes()), currentSeat.RemainingBreakMin(jstNow)))
					} else if requestedUntil.After(currentSeat.Until) {
						// 休憩の終了予定は自動退室予定（Until）を超えられないため、休憩時間の変更だけを見送る。
						// !in の時間指定は作業時間の範囲で検証される。
						if maxBreakDurationMin, ok := maxSettableBreakDurationMin(currentSeat, jstNow, app.Configs.Constants.MinWorkTimeMin, app.Configs.Constants.MaxWorkTimeMin); ok {
							r.addJapanese(i18nmsg.CommandChangeBreakDurationAfter(maxBreakDurationMin, currentSeat.RemainingWorkMin(jstNow)))
						} else {
							r.addJapanese(i18nmsg.CommandChangeBreakDurationExitNear(currentSeat.RemainingWorkMin(jstNow)))
						}
					} else { // それ以外ならuntilを変更
						if err := currentSeat.SetBreakDuration(requestedUntil); err != nil {
							return fmt.Errorf("in SetBreakDuration: %w", err)
						}
						remainingBreakDuration := requestedUntil.Sub(jstNow)
						r.addJapanese(i18nmsg.CommandChangeBreakDuration(option.MinWorkOrderOption.DurationMin, int(realtimeBreakDuration.Minutes()), int(remainingBreakDuration.Minutes())))
					}
				}
			}

			if err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom); err != nil {
				return fmt.Errorf("in UpdateSeat(): %w", err)
			}
			exitDueNotice = exitDueHint(currentSeat.State, currentSeat.Until, jstNow)
		} else { // 入室のみ
			untilExitMin, err := app.enterRoom(
				ctx,
				tx,
				app.ProcessedUserID,
				app.ProcessedUserDisplayName,
				app.ProcessedUserProfileImageURL,
				option.SeatID,
				isTargetMemberSeat,
				option.MinWorkOrderOption.WorkName,
				option.MinWorkOrderOption.DurationMin,
				seatAppearance,
				targetMenuItem.Code,
				repository.WorkState,
				userDoc.IsContinuousActive,
				utils.LastActiveAt(userDoc.LastEntered, userDoc.LastExited, isInRoom, jstNow),
				time.Time{},
				time.Time{},
				jstNow,
				utils.GenerateSessionID())
			if err != nil {
				return fmt.Errorf("in enterRoom(): %w", err)
			}
			firstEntryCounts = app.firstEntryCounts(userDoc, jstNow)
			result.Add(usecase.SeatEntered{
				SeatID:       option.SeatID,
				IsMemberSeat: isTargetMemberSeat,
				WorkName:     option.MinWorkOrderOption.WorkName,
				UntilExitMin: untilExitMin,
				// 前回の入室日時は入室のたびに記録するので、未記録なら初めての入室。userDoc は enterRoom が書き換える前の値。
				IsFirstEntry: userDoc.LastEntered.IsZero(),
			})
		}
		return nil
	})
	if txErr == nil && systemMoveSkipped {
		slog.InfoContext(ctx, "system seat move skipped", "reason", "seat_no_longer_targeted")
		return nil
	}
	if txErr == nil && systemMove != nil {
		systemMove.announce()
	}
	if errors.Is(txErr, errSeatControlPremise) ||
		(systemMove != nil && systemMove.retriedIfNoSeat && errors.Is(txErr, studyspaceerror.ErrNoSeatAvailable)) {
		return txErr
	}
	if txErr != nil {
		slog.Error("txErr in In()", "txErr", txErr)
		if systemMove != nil && systemMove.skipErrorReply {
			return txErr
		}
		text := func(m *i18nmsg.Messages) string { return m.CommandError(displayName) }
		// 満席は本人の打ち間違いでも故障でもないので、そう伝える。席数の不足に気づけるよう、エラーは今までどおり返す。
		// システム都合の移動は本人が入力していないため、やり直しを頼まない。
		if systemMove == nil && errors.Is(txErr, studyspaceerror.ErrNoSeatAvailable) {
			text = func(m *i18nmsg.Messages) string { return m.CommandInNoVacancy(displayName) }
		}
		r = reply{japaneseOnly: systemMove != nil}
		r.add(text)
	} else {
		body, outHint := presenter.InMessageTexts(result, displayName)
		r.add(body...)
		for _, notice := range []presenter.Text{outHint, timeReadingNotice, exitDueNotice} {
			r.addNotice(notice)
		}
		// 退室方法と時間の直し方は今の入室に要る案内なので優先し、メンバー限定ルームの案内は次の入室に回す。
		if outHint == nil && timeReadingNotice == nil {
			posts := r.japanesePosts(displayName)
			if hint := app.takeMemberRoomHint(result, posts[len(posts)-1]); hint != "" {
				r.addJapaneseNotice(hint)
				memberRoomHinted = true
			}
		}
	}
	posted := app.postReply(ctx, r, replyLanguageText(inOption.MinWorkOrderOption, seatWorkName))
	if posted && memberRoomHinted {
		app.memberRoomHints.recordPosted(ctx)
	}
	if txErr == nil {
		app.recordFirstChatWelcomeCounts(ctx, firstEntryCounts)
	}
	return txErr
}

func (app *WorkspaceApp) Out(ctx context.Context) error {
	return app.exitCurrentSeat(ctx, nil, true)
}

// exitCurrentSeat は、app.ProcessedUser を今の席から退室させる。
// isTarget が nil でなければ、トランザクション内で読んだ現在席が対象のときだけ退室させる。
// 対象でない席へ移っていた人には、何もせず返信もしない。
// 退室済みの人にはその旨を返信する。ただし、Bot が計算した希望席数で席数を調整しているときは返信しない。
// bySelf は、本人のコマンドによる退室か。本人の退室では、席の作業名の言語で返し、日本語で返すときは今日の合計などを添える（selfExitReply）。
// それ以外では、日本語だけを使う。
func (app *WorkspaceApp) exitCurrentSeat(ctx context.Context, isTarget func(currentSeat repository.SeatDoc, isMemberSeat bool) bool, bySelf bool) error {
	displayName := app.ProcessedUserDisplayName
	r := reply{japaneseOnly: !bySelf}
	var selfReply string // 本人の退室への日本語の返事
	var seatWorkName string
	skipped := false
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		r = reply{japaneseOnly: !bySelf}
		selfReply = ""
		seatWorkName = ""
		skipped = false

		userDoc, err := app.Repository.ReadUser(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in ReadUser(): %w", err)
		}

		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in IsUserInRoom(): %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			if usesBotSeatControl(ctx) {
				skipped = true
				return nil
			}
			// 席がなく、言語を決める手がかりがない。
			if userDoc.LastExited.IsZero() {
				r.addJapanese(i18nmsg.CommandOutAlreadyExit(displayName))
			} else {
				lastExited := userDoc.LastExited.In(timeutil.JapanLocation())
				r.addJapanese(i18nmsg.CommandOutAlreadyExitWithLastExitTime(displayName, lastExited.Hour(), lastExited.Minute()))
			}
			return nil
		}

		// 現在座っている席を特定
		seat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("in CurrentSeat(): %w", err)
		}
		if isTarget != nil && !isTarget(seat, isInMemberRoom) {
			skipped = true
			return nil
		}
		seatWorkName = seat.WorkName

		workSegments, err := app.Repository.ReadWorkStateSegmentsBySessionID(ctx, seat.SessionID)
		if err != nil {
			return fmt.Errorf("in ReadWorkStateSegmentsBySessionID(): %w", err)
		}

		// 退室処理
		exitDate := app.timeNotBefore(ctx, seat.CurrentSegmentStartedAt)
		workedTimeSec, err := app.exitRoomAt(ctx, tx, isInMemberRoom, seat, &userDoc, workSegments, exitDate)
		if err != nil {
			return fmt.Errorf("in exitRoomAt(): %w", err)
		}
		if bySelf {
			selfReply = selfExitReply(displayName, userDoc, seat, isInMemberRoom, exitDate, app.currentTime())
		}
		r.add(func(m *i18nmsg.Messages) string {
			return m.CommandExit(displayName, workedTimeSec/60, presenter.SeatIDStrIn(m, seat.SeatID, isInMemberRoom))
		})
		return nil
	})
	if errors.Is(txErr, errSeatControlPremise) || (txErr == nil && skipped) {
		return txErr
	}
	if txErr != nil {
		slog.Error("txErr in Out()", "txErr", txErr)
		r, selfReply = reply{japaneseOnly: !bySelf}, ""
		r.add(func(m *i18nmsg.Messages) string { return m.CommandError(displayName) })
	}
	japanese := r.japanesePosts(displayName)
	if selfReply != "" {
		japanese = []string{selfReply}
	}
	app.postInLanguage(ctx, japanese, seatWorkName, func() reply { return r })
	return txErr
}

func (app *WorkspaceApp) ShowSeatInfo(ctx context.Context, seatOption *utils.SeatOption) error {
	showDetails := seatOption.ShowDetails
	var replyMessage string
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		replyMessage = ""

		// そのユーザーは入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("in IsUserInRoom(): %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if isInRoom {
			currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in app.CurrentSeat(): %w", err)
			}
			jstNow := app.currentTime()

			realtimeSittingDurationMin := int(timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.EnteredAt)).Minutes())
			realtimeTotalStudyDurationOfSeat, err := utils.RealTimeTotalStudyDurationOfSeat(currentSeat, jstNow)
			if err != nil {
				return fmt.Errorf("in RealTimeTotalStudyDurationOfSeat(): %w", err)
			}
			remainingMinutes := currentSeat.RemainingWorkMin(jstNow)
			var stateStr string
			var breakUntilStr string
			switch currentSeat.State {
			case repository.WorkState:
				stateStr = i18nmsg.CommonWork()
				breakUntilStr = ""
			case repository.BreakState:
				stateStr = i18nmsg.CommonBreak()
				breakUntilDuration := timeutil.NoNegativeDuration(currentSeat.CurrentStateUntil.Sub(jstNow))
				breakUntilStr = i18nmsg.CommandSeatInfoBreakUntil(int(breakUntilDuration.Minutes()))
			}
			seatIDStr := presenter.SeatIDStr(currentSeat.SeatID, isInMemberRoom)
			replyMessage = i18nmsg.CommandSeatInfoBase(app.ProcessedUserDisplayName, seatIDStr, stateStr, realtimeSittingDurationMin, int(realtimeTotalStudyDurationOfSeat.Minutes()), remainingMinutes, breakUntilStr)

			if showDetails {
				recentTotalEntryDuration, err := app.GetRecentUserSittingTimeForSeat(ctx, app.ProcessedUserID, currentSeat.SeatID, isInMemberRoom)
				if err != nil {
					return fmt.Errorf("in GetRecentUserSittingTimeForSeat(): %w", err)
				}
				replyMessage += i18nmsg.CommandSeatInfoDetails(app.Configs.Constants.RecentRangeMin, seatIDStr, int(recentTotalEntryDuration.Minutes()))
			}
		} else {
			replyMessage = i18nmsg.CommandNotEnter(app.ProcessedUserDisplayName, utils.InCommand)
		}
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in ShowSeatInfo()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

// maxSettableBreakDurationMin は、休憩中の席に対して指定し直せる休憩時間（分）の最大値を返す。
// 次をすべて満たす整数分のうち最大のものが対象で、存在しなければ ok=false を返す。
//   - 休憩の終了時刻（CurrentStateStartedAt + 分）が Until を超えない
//   - 休憩の終了時刻が now より前にならない（過ぎた時刻として拒否されない）
//   - minInputMin 以上 maxInputMin 以下（そのコマンドで入力できる範囲）
func maxSettableBreakDurationMin(seat repository.SeatDoc, now time.Time, minInputMin, maxInputMin int) (maxMin int, ok bool) {
	untilLimit := seat.Until.Sub(seat.CurrentStateStartedAt)
	if untilLimit < 0 {
		return 0, false
	}
	maxMin = min(int(untilLimit/time.Minute), maxInputMin)

	elapsed := now.Sub(seat.CurrentStateStartedAt)
	minMin := minInputMin
	if elapsedMin := int((elapsed + time.Minute - 1) / time.Minute); elapsed > 0 && elapsedMin > minMin {
		minMin = elapsedMin
	}
	if maxMin < minMin {
		return 0, false
	}
	return maxMin, true
}

func (app *WorkspaceApp) Change(ctx context.Context, changeOption *utils.MinWorkOrderOption) error {
	var result usecase.Result
	var exitDueNotice presenter.Text // 退室の時刻に達した席での、続ける方法の案内
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		result = usecase.Result{}
		exitDueNotice = nil

		// そのユーザーは入室中か？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.ChangeValidationError{
				Message: i18nmsg.CommandEnterOnly(),
			})
			return nil
		}

		currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		jstNow := app.timeNotBefore(ctx, currentSeat.CurrentSegmentStartedAt)

		// validation
		if err := app.ValidateChange(*changeOption, currentSeat.State); err != nil {
			result.Add(usecase.ChangeValidationError{Message: err.Error()})
			return nil
		}

		// これ以降は書き込みのみ可。

		if changeOption.IsWorkNameSet { // 作業名もしくは休憩作業名を書きかえ
			workSegment, err := currentSeat.GenerateWorkSegment(jstNow, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in GenerateWorkSegment: %w", err)
			}
			if err := app.createWorkSegment(ctx, tx, workSegment); err != nil {
				return fmt.Errorf("in createWorkSegment: %w", err)
			}

			// seatを更新
			currentSeat.SetCurrentSegmentStartedAt(jstNow)
			currentSeat.SetWorkName(changeOption.WorkName)
			result.Add(usecase.ChangeUpdatedWork{
				WorkName:     changeOption.WorkName,
				SeatID:       currentSeat.SeatID,
				IsMemberSeat: isInMemberRoom,
			})
		}
		if changeOption.IsDurationMinSet {
			switch currentSeat.State {
			case repository.WorkState:
				// 作業時間（入室から自動退室までの時間）を変更する
				realtimeEntryDurationMin := int(timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.EnteredAt)).Minutes())
				requestedUntil := currentSeat.EnteredAt.Add(time.Duration(changeOption.DurationMin) * time.Minute)

				if requestedUntil.Before(jstNow) {
					// もし現在時刻が指定時間を経過していたら却下
					remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
					result.Add(usecase.ChangeWorkDurationRejectedBefore{
						RequestedMin:             changeOption.DurationMin,
						RealtimeEntryDurationMin: realtimeEntryDurationMin,
						RemainingWorkMin:         remainingWorkMin,
					})
				} else if requestedUntil.After(jstNow.Add(time.Duration(app.Configs.Constants.MaxWorkTimeMin) * time.Minute)) {
					// もし現在時刻より最大延長可能時間以上後なら却下
					remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
					result.Add(usecase.ChangeWorkDurationRejectedAfter{
						MaxWorkTimeMin:           app.Configs.Constants.MaxWorkTimeMin,
						RealtimeEntryDurationMin: realtimeEntryDurationMin,
						RemainingWorkMin:         remainingWorkMin,
					})
				} else { // それ以外なら延長
					if err := currentSeat.SetWorkDuration(requestedUntil); err != nil {
						return fmt.Errorf("in SetWorkDuration: %w", err)
					}
					remainingWorkMin := currentSeat.RemainingWorkMin(jstNow)
					result.Add(usecase.ChangeWorkDurationUpdated{
						RequestedMin:             changeOption.DurationMin,
						RealtimeEntryDurationMin: realtimeEntryDurationMin,
						RemainingWorkMin:         remainingWorkMin,
					})
				}
			case repository.BreakState:
				// 休憩時間を変更
				realtimeBreakDuration := timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.CurrentStateStartedAt))
				requestedUntil := currentSeat.CurrentStateStartedAt.Add(time.Duration(changeOption.DurationMin) * time.Minute)

				if requestedUntil.Before(jstNow) {
					// もし現在時刻が指定時間を経過していたら却下
					result.Add(usecase.ChangeBreakDurationRejectedBefore{
						RequestedMin:             changeOption.DurationMin,
						RealtimeBreakDurationMin: int(realtimeBreakDuration.Minutes()),
						RemainingBreakMin:        currentSeat.RemainingBreakMin(jstNow),
					})
				} else if requestedUntil.After(currentSeat.Until) {
					// 休憩の終了予定は自動退室予定（Until）を超えられないため、休憩時間の変更だけを見送る
					// !change の時間指定は休憩時間の範囲で検証される。
					if maxBreakDurationMin, ok := maxSettableBreakDurationMin(currentSeat, jstNow, app.Configs.Constants.MinBreakDurationMin, app.Configs.Constants.MaxBreakDurationMin); ok {
						result.Add(usecase.ChangeBreakDurationRejectedAfter{
							MaxBreakDurationMin: maxBreakDurationMin,
							RemainingWorkMin:    currentSeat.RemainingWorkMin(jstNow),
						})
					} else {
						result.Add(usecase.ChangeBreakDurationRejectedExitNear{
							RemainingWorkMin: currentSeat.RemainingWorkMin(jstNow),
						})
					}
				} else { // それ以外ならuntilを変更
					if err := currentSeat.SetBreakDuration(requestedUntil); err != nil {
						return fmt.Errorf("in SetBreakDuration: %w", err)
					}
					remainingBreakDuration := requestedUntil.Sub(jstNow)
					result.Add(usecase.ChangeBreakDurationUpdated{
						RequestedMin:             changeOption.DurationMin,
						RealtimeBreakDurationMin: int(realtimeBreakDuration.Minutes()),
						RemainingBreakMin:        int(remainingBreakDuration.Minutes()),
					})
				}
			}
		}
		if err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom); err != nil {
			return fmt.Errorf("in UpdateSeat: %w", err)
		}
		exitDueNotice = exitDueHint(currentSeat.State, currentSeat.Until, jstNow)

		return nil
	})
	var r reply
	if txErr != nil {
		slog.Error("txErr in Change()", "txErr", txErr)
		r.addJapanese(i18nmsg.CommandError(app.ProcessedUserDisplayName))
	} else {
		r.addJapanese(presenter.BuildChangeMessage(result, app.ProcessedUserDisplayName))
		r.addNotice(exitDueNotice)
	}
	app.postReply(ctx, r, "")
	return txErr
}

func (app *WorkspaceApp) More(ctx context.Context, moreOption *utils.MoreOption) error {
	replyMessage := ""
	var result usecase.Result
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さず、呼び出し元のオプションも書き換えない
		result = usecase.Result{}
		moreOption := *moreOption

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.MoreEnterOnly{})
			return nil
		}

		currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		jstNow := app.currentTime()

		// 以降書き込みのみ
		newSeat := &currentSeat

		var addedMin int              // 最終的な延長時間（分）
		var remainingUntilExitMin int // 最終的な自動退室予定時刻までの残り時間（分）

		switch currentSeat.State {
		case repository.WorkState:
			// オーバーフロー対策。延長時間が最大作業時間を超えていたら、最大作業時間で上書き。
			if moreOption.IsDurationMinSet && moreOption.DurationMin > app.Configs.Constants.MaxWorkTimeMin {
				moreOption.DurationMin = app.Configs.Constants.MaxWorkTimeMin
			}

			// 延長時間が指定されていなかったら、最大延長。
			if !moreOption.IsDurationMinSet {
				moreOption.DurationMin = app.Configs.Constants.MaxWorkTimeMin
			}

			// 作業時間を延長
			expectedUntil := currentSeat.Until.Add(time.Duration(moreOption.DurationMin) * time.Minute)
			var err error
			addedMin, remainingUntilExitMin, err = newSeat.ExtendWorkDuration(jstNow, moreOption.DurationMin, app.Configs.Constants.MaxWorkTimeMin)
			if err != nil {
				return fmt.Errorf("in ExtendWorkDuration: %w", err)
			}

			// 実際にキャップされた場合のみ通知
			if newSeat.Until.Before(expectedUntil) {
				result.Add(usecase.MoreMaxWork{
					MaxWorkTimeMin: app.Configs.Constants.MaxWorkTimeMin,
				})
			}
		case repository.BreakState:
			// オーバーフロー対策。延長時間が最大休憩時間を超えていたら、最大休憩時間で上書き。
			if moreOption.IsDurationMinSet && moreOption.DurationMin > app.Configs.Constants.MaxBreakDurationMin {
				moreOption.DurationMin = app.Configs.Constants.MaxBreakDurationMin
			}

			// 延長時間が指定されていなかったら、最大延長。
			if !moreOption.IsDurationMinSet {
				moreOption.DurationMin = app.Configs.Constants.MaxBreakDurationMin
			}

			// 休憩時間を延長
			expectedBreakUntil := currentSeat.CurrentStateUntil.Add(time.Duration(moreOption.DurationMin) * time.Minute)
			var err error
			addedMin, _, remainingUntilExitMin, err = newSeat.ExtendBreakDuration(jstNow, moreOption.DurationMin, app.Configs.Constants.MaxBreakDurationMin)
			if err != nil {
				return fmt.Errorf("in ExtendBreakDuration: %w", err)
			}

			// 実際にキャップされた場合のみ通知
			if newSeat.CurrentStateUntil.Before(expectedBreakUntil) {
				result.Add(usecase.MoreMaxBreak{
					MaxBreakDurationMin: app.Configs.Constants.MaxBreakDurationMin,
				})
			}
		}

		if err := app.Repository.UpdateSeat(ctx, tx, *newSeat, isInMemberRoom); err != nil {
			return fmt.Errorf("in app.Repository.UpdateSeat: %w", err)
		}

		switch currentSeat.State {
		case repository.WorkState:
			result.Add(usecase.MoreWorkExtended{AddedMin: addedMin})
		case repository.BreakState:
			remainingBreakDuration := timeutil.NoNegativeDuration(newSeat.CurrentStateUntil.Sub(jstNow))
			result.Add(usecase.MoreBreakExtended{
				AddedMin:          addedMin,
				RemainingBreakMin: int(remainingBreakDuration.Minutes()),
			})
		}
		realtimeEnteredTimeMin := int(timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.EnteredAt)).Minutes())
		result.Add(usecase.MoreSummary{
			RealtimeEnteredMin:    realtimeEnteredTimeMin,
			RemainingUntilExitMin: remainingUntilExitMin,
		})

		return nil
	})
	if txErr != nil {
		slog.Error("txErr in More()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	if txErr == nil {
		replyMessage = presenter.BuildMoreMessage(result, app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

// maxSegmentsForBreakInterval は、休憩できるかの判断で読む区間の上限。最低休憩間隔の間に終わった区間だけを読むため、
// 作業名の変更や席の移動を何度もしても、普段は届かない。
const maxSegmentsForBreakInterval = 100

// continuousWorkStartedAt は、作業中の席の利用者が、席の移動をはさんで続けて作業を始めた時刻を返す。
// segments は、その利用者の、今の作業の始まりまでに終わった作業と休憩の区間を、終わった順に並べたもの。
//
// 席の移動は退室と入室を同じ時刻で記録し、CurrentStateStartedAt を移動の時刻に置き直す。そのため、今の作業の
// 始まりと同じ時刻に終わった作業の区間があれば、そこから続いているとみなしてさかのぼる。
// 時計のずれの補正で、退室後の入り直しも前の区間の終わりと同じ時刻になることがある。移動かどうかは、
// 移動のときだけつながる SessionID（sessionIDAfterMove）で見分ける。休憩の区間か空白があれば、そこで止まる。
func continuousWorkStartedAt(seat repository.SeatDoc, segments []repository.WorkSegmentDoc) time.Time {
	startedAt, sessionID := seat.CurrentStateStartedAt, seat.SessionID
	for _, segment := range slices.Backward(segments) {
		if !segment.EndedAt.Equal(startedAt) || segment.SegmentType != repository.WorkState {
			break
		}
		if segment.SessionID != sessionID && utils.MovedSessionID(segment.SessionID) != sessionID {
			break
		}
		startedAt, sessionID = segment.StartedAt, segment.SessionID
	}
	return startedAt
}

func (app *WorkspaceApp) Break(ctx context.Context, breakOption *utils.BreakOption) error {
	replyMessage := ""
	var result usecase.Result
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さず、呼び出し元のオプションも書き換えない
		result = usecase.Result{}
		breakOption := *breakOption

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.BreakEnterOnly{})
			return nil
		}

		// stateを確認
		currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		if currentSeat.State != repository.WorkState {
			result.Add(usecase.BreakWorkOnly{})
			return nil
		}

		jstNow := app.timeNotBefore(ctx, currentSeat.CurrentSegmentStartedAt)

		// 前回の入室または再開から、最低休憩間隔経っているか？席の移動は入室と数えず、移動の前から続けて作業した時間で判断する。
		currentWorkedMin := int(timeutil.NoNegativeDuration(jstNow.Sub(currentSeat.CurrentStateStartedAt)).Minutes())
		if currentWorkedMin < app.Configs.Constants.MinBreakIntervalMin && currentSeat.CurrentStateStartedAt.Equal(currentSeat.EnteredAt) {
			// 最低休憩間隔より前に終わった区間は、判断にも返信の分数にも影響しないので読まない。
			minBreakInterval := time.Duration(app.Configs.Constants.MinBreakIntervalMin) * time.Minute
			segments, err := app.Repository.ReadWorkSegmentsEndedBetween(ctx, tx, currentSeat.UserID,
				jstNow.Add(-minBreakInterval), currentSeat.CurrentStateStartedAt, maxSegmentsForBreakInterval)
			if err != nil {
				return fmt.Errorf("in ReadWorkSegmentsEndedBetween(): %w", err)
			}
			if len(segments) < maxSegmentsForBreakInterval { // 上限で打ち切ったときは、続けて作業していたとみなさない
				currentWorkedMin = int(timeutil.NoNegativeDuration(jstNow.Sub(continuousWorkStartedAt(currentSeat, segments))).Minutes())
			}
		}
		if currentWorkedMin < app.Configs.Constants.MinBreakIntervalMin {
			result.Add(usecase.BreakWarn{
				MinBreakIntervalMin: app.Configs.Constants.MinBreakIntervalMin,
				CurrentWorkedMin:    currentWorkedMin,
			})
			return nil
		}

		// オプション確認
		if !breakOption.IsDurationMinSet {
			breakOption.DurationMin = app.Configs.Constants.DefaultBreakDurationMin
		}

		{
			// work segmentログ記録
			workSegment, err := currentSeat.GenerateWorkSegment(jstNow, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in GenerateWorkSegment: %w", err)
			}
			if err := app.createWorkSegment(ctx, tx, workSegment); err != nil {
				return fmt.Errorf("in createWorkSegment: %w", err)
			}
		}

		// 休憩処理
		if err := currentSeat.StartBreak(jstNow, breakOption.DurationMin); err != nil {
			return fmt.Errorf("in StartBreak: %w", err)
		}

		if err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom); err != nil {
			return fmt.Errorf("in app.Repository.UpdateSeat: %w", err)
		}

		// DEPRECATED: activityログ記録
		startBreakActivity := repository.UserActivityDoc{
			UserID:       app.ProcessedUserID,
			ActivityType: repository.StartBreakActivity,
			SeatID:       currentSeat.SeatID,
			IsMemberSeat: isInMemberRoom,
			TakenAt:      jstNow,
		}
		if err := app.Repository.CreateUserActivityDoc(ctx, tx, startBreakActivity); err != nil {
			return fmt.Errorf("in CreateUserActivityDoc: %w", err)
		}

		result.Add(usecase.BreakStarted{
			SeatID:       currentSeat.SeatID,
			IsMemberSeat: isInMemberRoom,
			DurationMin:  breakOption.DurationMin,
		})
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Break()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	if txErr == nil {
		replyMessage = presenter.BuildBreakMessage(result, app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

func (app *WorkspaceApp) Resume(ctx context.Context, resumeOption *utils.WorkNameOption) error {
	replyMessage := ""
	var result usecase.Result
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		result = usecase.Result{}

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.ResumeEnterOnly{})
			return nil
		}

		// stateを確認
		currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		if currentSeat.State != repository.BreakState {
			result.Add(usecase.ResumeBreakOnly{})
			return nil
		}

		// 自動退室予定（Until）に達した席は再開させず、次の自動退室に任せる。
		// 再開させると、Until から自動退室までの時間が作業時間に余分に加算される。
		jstNow := app.timeNotBefore(ctx, currentSeat.CurrentSegmentStartedAt)
		until := currentSeat.Until
		if !jstNow.Before(until) {
			// 着席した後にメンバーの資格を失った人は、メンバー限定席に入り直せない。
			result.Add(usecase.ResumeExitDue{CanReenterMemberSeat: isInMemberRoom && app.ProcessedUserIsMember})
			return nil
		}

		// 再開処理
		{
			// work segmentログ記録
			breakSegment, err := currentSeat.GenerateWorkSegment(jstNow, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in GenerateWorkSegment: %w", err)
			}

			if err := app.createWorkSegment(ctx, tx, breakSegment); err != nil {
				return fmt.Errorf("in createWorkSegment: %w", err)
			}
		}

		// 作業名が指定されていなかったら、既存の作業名を引継ぎ
		workName := resumeOption.WorkName
		if !resumeOption.IsWorkNameSet {
			workName = currentSeat.WorkName
		}

		if err := currentSeat.ResumeWork(jstNow, workName); err != nil {
			return fmt.Errorf("in ResumeWork: %w", err)
		}

		{
			if err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom); err != nil {
				return fmt.Errorf("in app.Repository.UpdateSeat: %w", err)
			}
		}

		{
			// DEPRECATED: activityログ記録
			endBreakActivity := repository.UserActivityDoc{
				UserID:       app.ProcessedUserID,
				ActivityType: repository.EndBreakActivity,
				SeatID:       currentSeat.SeatID,
				IsMemberSeat: isInMemberRoom,
				TakenAt:      jstNow,
			}
			if err := app.Repository.CreateUserActivityDoc(ctx, tx, endBreakActivity); err != nil {
				return fmt.Errorf("in CreateUserActivityDoc: %w", err)
			}
		}

		untilExitDuration := timeutil.NoNegativeDuration(until.Sub(jstNow))
		result.Add(usecase.ResumeStarted{
			SeatID:                currentSeat.SeatID,
			IsMemberSeat:          isInMemberRoom,
			RemainingUntilExitMin: int(untilExitDuration.Minutes()),
		})
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Resume()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	if txErr == nil {
		replyMessage = presenter.BuildResumeMessage(result, app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

func (app *WorkspaceApp) Order(ctx context.Context, orderOption *utils.OrderOption) error {
	replyMessage := ""
	var result usecase.Result
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		result = usecase.Result{}

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.OrderEnterOnly{})
			return nil
		}

		currentSeat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		jstNow := app.currentTime()

		// メンバーでないなら本日の注文回数をチェック
		todayOrderCount, err := app.Repository.CountUserOrdersOfTheDay(ctx, app.ProcessedUserID, jstNow)
		if err != nil {
			return fmt.Errorf("in CountUserOrdersOfTheDay: %w", err)
		}
		if !app.ProcessedUserIsMember && !orderOption.ClearFlag { // 下膳の場合はスキップ
			if todayOrderCount >= int64(app.Configs.Constants.MaxDailyOrderCount) {
				result.Add(usecase.OrderTooMany{
					MaxDailyOrderCount: app.Configs.Constants.MaxDailyOrderCount,
				})
				return nil
			}
		}

		// これ以降は書き込みのみ

		if orderOption.ClearFlag {
			// 食器を下げる（注文履歴は削除しない）
			currentSeat.ClearMenuCode()
			err := app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in UpdateSeat: %w", err)
			}
			result.Add(usecase.OrderCleared{})
			return nil
		}

		targetMenuItem, menuUnavailable, err := app.resolveMenuOrder(orderOption.IntValue)
		if err != nil {
			return fmt.Errorf("in resolveMenuOrder: %w", err)
		}
		if menuUnavailable != nil {
			result.Add(*menuUnavailable)
			return nil
		}

		// 注文履歴を作成
		orderHistoryDoc := repository.OrderHistoryDoc{
			UserID:       app.ProcessedUserID,
			MenuCode:     targetMenuItem.Code,
			SeatID:       currentSeat.SeatID,
			IsMemberSeat: isInMemberRoom,
			OrderedAt:    jstNow,
		}
		if err := app.Repository.CreateOrderHistoryDoc(ctx, tx, orderHistoryDoc); err != nil {
			return fmt.Errorf("in CreateOrderHistoryDoc: %w", err)
		}

		// 座席ドキュメントを更新
		currentSeat.SetMenuCode(targetMenuItem.Code)
		err = app.Repository.UpdateSeat(ctx, tx, currentSeat, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("in UpdateSeat: %w", err)
		}

		result.Add(usecase.OrderOrdered{
			MenuName:   targetMenuItem.Name,
			CountAfter: todayOrderCount + 1,
		})
		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Order()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	if txErr == nil {
		replyMessage = presenter.BuildOrderMessage(result, app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}

func (app *WorkspaceApp) Clear(ctx context.Context) error {
	replyMessage := ""
	var result usecase.Result
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// リトライされても前の試行の結果を持ち越さない
		result = usecase.Result{}

		// 入室しているか？
		isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, tx, app.ProcessedUserID)
		if err != nil {
			return fmt.Errorf("failed IsUserInRoom: %w", err)
		}
		isInRoom := isInMemberRoom || isInGeneralRoom
		if !isInRoom {
			result.Add(usecase.ClearEnterOnly{})
			return nil
		}

		seat, err := app.CurrentSeat(ctx, tx, app.ProcessedUserID, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("failed app.CurrentSeat(): %w", err)
		}
		jstNow := app.timeNotBefore(ctx, seat.CurrentSegmentStartedAt)

		// これ以降は書き込みのみ

		{
			// work segmentログ記録
			workSegment, err := seat.GenerateWorkSegment(jstNow, isInMemberRoom)
			if err != nil {
				return fmt.Errorf("in GenerateWorkSegment: %w", err)
			}
			if err := app.createWorkSegment(ctx, tx, workSegment); err != nil {
				return fmt.Errorf("in createWorkSegment: %w", err)
			}
		}

		// 作業内容をクリアする
		seat.ClearWorkName()
		result.Add(usecase.ClearWork{SeatID: seat.SeatID, IsMemberSeat: isInMemberRoom})
		seat.SetCurrentSegmentStartedAt(jstNow)

		err = app.Repository.UpdateSeat(ctx, tx, seat, isInMemberRoom)
		if err != nil {
			return fmt.Errorf("in UpdateSeat: %w", err)
		}

		return nil
	})
	if txErr != nil {
		slog.Error("txErr in Clear()", "txErr", txErr)
		replyMessage = i18nmsg.CommandError(app.ProcessedUserDisplayName)
	}
	if txErr == nil {
		replyMessage = presenter.BuildClearMessage(result, app.ProcessedUserDisplayName)
	}
	app.MessageToLiveChat(ctx, replyMessage)
	return txErr
}
