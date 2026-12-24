package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"cloud.google.com/go/firestore"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/core/studyspaceerror"
	"app.modules/core/utils"
)

// AdjustMaxSeats 一般席とメンバー席の数を調整する
func (app *WorkspaceApp) AdjustMaxSeats(ctx context.Context) error {
	slog.Info(utils.NameOf(app.AdjustMaxSeats))
	// UpdateDesiredMaxSeats()などはLambdaからも並列で実行される可能性があるが、競合が起こってもそこまで深刻な問題にはならないためトランザクションは使用しない。
	// ただし上限を超える希望を戻すときは、後から届いた上限内の希望を上書きしないよう、トランザクションで読み直す（revertDesiredSeatsOverLimit）。

	constants, err := app.Repository.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

	return app.adjustSeats(ctx, constants)
}

// adjustSeats は、現在の席数を constants の希望席数に合わせる。
//
// ctx が前提（withSeatControlPremise）を持つとき、つまり Bot が計算した希望席数で調整するときだけ、次が変わる。
//   - 席数の更新・席の移動・退室のどれも、確定するトランザクションの中で前提を確かめ、変わっていれば止める。
//   - 席を減らすのを却下しても、希望席数を書き戻さない。書き戻すと、並行してモニターが書いた値を消してしまう。
func (app *WorkspaceApp) adjustSeats(ctx context.Context, constants repository.ConstantsConfigDoc) error {
	ctx = withReplyKind(ctx, "座席数の調整")

	// 一般席の調整
	if err := app.adjustGeneralSeats(ctx, constants); err != nil {
		return fmt.Errorf("in adjustGeneralSeats(): %w", err)
	}

	// メンバー席の調整
	if err := app.adjustMemberSeats(ctx, constants); err != nil {
		return fmt.Errorf("in adjustMemberSeats(): %w", err)
	}

	return nil
}

// writeSeatCount は、現在の席数を更新する。Bot が計算した希望席数で調整するときは、前提を確かめるトランザクションの中で更新する。
func (app *WorkspaceApp) writeSeatCount(ctx context.Context, write func(context.Context, *firestore.Transaction, int) error, seats int) error {
	if !usesBotSeatControl(ctx) {
		return write(ctx, nil, seats)
	}
	return app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		return write(ctx, tx, seats)
	})
}

// exitBeyondLimit は、座席数の削減でなくなる席に座っている app.ProcessedUser を退室させる。
// Bot が計算した希望席数で調整するときは、残る席へ移っていた人を退室させない。
func (app *WorkspaceApp) exitBeyondLimit(ctx context.Context, maxSeats int, isMemberSeat bool) error {
	if !usesBotSeatControl(ctx) {
		return app.Out(ctx)
	}
	return app.exitCurrentSeat(ctx, seatBeyondLimitMove(maxSeats, isMemberSeat).isTarget)
}

// seatBeyondLimitMove は、座席数の削減でなくなる席（番号が maxSeats を超える席）に座っている利用者だけを、残る席へ移す席移動を返す。
func seatBeyondLimitMove(maxSeats int, isMemberSeat bool) systemSeatMove {
	return systemSeatMove{
		isTarget: func(currentSeat repository.SeatDoc, isInMemberSeat bool) bool {
			return isInMemberSeat == isMemberSeat && currentSeat.SeatID > maxSeats
		},
		maxSeatID:       maxSeats,
		retriedIfNoSeat: true,
	}
}

// moveUsersBeyondLimit は、座席数の削減でなくなる席にいる人を残る席へ移し、席を減らしてよいかを返す。
//
// 残る席の空席がどれも着席制限にかかる人がいたら、残りの人を移さずに false を返す。なくなる席へ移したまま減らすと、
// その人の席が配信画面に出なくなるためである。希望席数は変えないので、次の確認でやり直す。
// 見送りが続く間に同じ案内を繰り返さないよう、announcement は、最初の人の移動が確定したときか、減らしてよいと分かったときに投稿する。
func (app *WorkspaceApp) moveUsersBeyondLimit(ctx context.Context, seats []repository.SeatDoc, maxSeats int, isMemberSeat bool, announcement string) (bool, error) {
	announce := sync.OnceFunc(func() { app.MessageToLiveChat(ctx, announcement) })
	move := seatBeyondLimitMove(maxSeats, isMemberSeat)
	move.announce = announce
	for _, seat := range seats {
		if seat.SeatID <= maxSeats {
			continue
		}
		// メンバー席に座っているユーザーはメンバーとして扱う
		app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, isMemberSeat)
		err := app.moveSeatBySystem(ctx, isMemberSeat, move)
		if errors.Is(err, studyspaceerror.ErrNoSeatAvailable) {
			slog.InfoContext(ctx, "postponed shrinking seats because a user has no seat to move to",
				"is_member_seat", isMemberSeat, "seat_id", seat.SeatID, "desired", maxSeats)
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("in moveSeatBySystem(): %w", err)
		}
	}
	announce()
	return true, nil
}

// revertDesiredSeatsOverLimit は、希望席数が上限を超えていれば反映せず、希望を現在の席数に戻してオーナーへ知らせる。
//
// 調整の初めに読んだ設定は古いことがある。その後にモニターの Lambda（set_desired_max_seats）が上限内の希望を書いていたら、
// それを残す。そのためトランザクションの中で読み直し、引き続き上限を超えているときだけ戻す。
// 戻した後は調整が呼ばれないため、同じ希望について繰り返し知らせない。
func (app *WorkspaceApp) revertDesiredSeatsOverLimit(ctx context.Context, isMemberSeat bool) error {
	var reverted bool
	var desired, current int
	err := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		reverted = false
		constants, err := app.Repository.ReadSystemConstantsConfig(ctx, tx)
		if err != nil {
			return fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
		}
		if isMemberSeat {
			desired, current = constants.DesiredMemberMaxSeats, constants.MemberMaxSeats
		} else {
			desired, current = constants.DesiredMaxSeats, constants.MaxSeats
		}
		if desired <= seatcapacity.MaxSeats {
			return nil
		}
		if isMemberSeat {
			if err := app.Repository.UpdateDesiredMemberMaxSeats(ctx, tx, current); err != nil {
				return fmt.Errorf("in UpdateDesiredMemberMaxSeats(): %w", err)
			}
		} else if err := app.Repository.UpdateDesiredMaxSeats(ctx, tx, current); err != nil {
			return fmt.Errorf("in UpdateDesiredMaxSeats(): %w", err)
		}
		reverted = true
		return nil
	})
	if err != nil {
		return err
	}
	if reverted {
		seatType := "一般席"
		if isMemberSeat {
			seatType = "メンバー席"
		}
		app.MessageToOwner(ctx, fmt.Sprintf("%sの希望席数（%d）が上限（%d）を超えているため、反映しませんでした。席数は%dのままです。",
			seatType, desired, seatcapacity.MaxSeats, current))
	}
	return nil
}

// adjustGeneralSeats 一般席の数を調整する
func (app *WorkspaceApp) adjustGeneralSeats(ctx context.Context, constants repository.ConstantsConfigDoc) error {
	// 一般席
	if constants.DesiredMaxSeats > seatcapacity.MaxSeats { // 上限を超える希望は反映せず、希望を現在の席数に戻す
		if err := app.revertDesiredSeatsOverLimit(ctx, false); err != nil {
			return fmt.Errorf("in revertDesiredSeatsOverLimit(): %w", err)
		}
	} else if constants.DesiredMaxSeats > constants.MaxSeats { // 一般席を増やす
		app.MessageToLiveChat(ctx, "席を増やします↗")
		if err := app.writeSeatCount(ctx, app.Repository.UpdateMaxSeats, constants.DesiredMaxSeats); err != nil {
			return fmt.Errorf("in UpdateMaxSeats(): %w", err)
		}
	} else if constants.DesiredMaxSeats < constants.MaxSeats { // 一般席を減らす
		if constants.FixedMaxSeatsEnabled { // 空席率に関係なく、max_seatsをdesiredに合わせる
			// なくなる座席にいるユーザーは退出させる
			seats, err := app.Repository.ReadGeneralSeats(ctx)
			if err != nil {
				return fmt.Errorf("read general seats before shrinking: %w", err)
			}
			app.MessageToLiveChat(ctx, "座席数を"+strconv.Itoa(constants.DesiredMaxSeats)+"に固定します↘ 必要な場合は退出してもらうことがあります。")
			for _, seat := range seats {
				if seat.SeatID > constants.DesiredMaxSeats {
					app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, false)
					// 退出させる
					if err := app.exitBeyondLimit(ctx, constants.DesiredMaxSeats, false); err != nil {
						return fmt.Errorf("in Out(): %w", err)
					}
				}
			}

			// max_seatsを更新
			if err := app.writeSeatCount(ctx, app.Repository.UpdateMaxSeats, constants.DesiredMaxSeats); err != nil {
				return fmt.Errorf("in UpdateMaxSeats(): %w", err)
			}
		} else {
			// max_seatsを減らしても、空席率が設定値以上か確認
			seats, err := app.Repository.ReadGeneralSeats(ctx)
			if err != nil {
				return fmt.Errorf("in ReadGeneralSeats(): %w", err)
			}
			if int(float32(constants.DesiredMaxSeats)*(1.0-constants.MinVacancyRate)) < len(seats) {
				slog.Info("減らそうとしすぎ。desiredは却下します。",
					"desired", constants.DesiredMaxSeats,
					"current max seats", constants.MaxSeats,
					"current seats length", len(seats))
				if usesBotSeatControl(ctx) {
					return nil
				}
				if err := app.Repository.UpdateDesiredMaxSeats(ctx, nil, constants.MaxSeats); err != nil {
					return fmt.Errorf("in UpdateDesiredMaxSeats(): %w", err)
				}
			} else {
				// 消えてしまう席にいるユーザーを移動させる
				canShrink, err := app.moveUsersBeyondLimit(ctx, seats, constants.DesiredMaxSeats, false, "人数が減ったため席を減らします↘ 必要な場合は席を移動してもらうことがあります。")
				if err != nil {
					return fmt.Errorf("in moveUsersBeyondLimit(): %w", err)
				}
				if !canShrink {
					return nil
				}
				// max_seatsを更新
				if err := app.writeSeatCount(ctx, app.Repository.UpdateMaxSeats, constants.DesiredMaxSeats); err != nil {
					return fmt.Errorf("in UpdateMaxSeats(): %w", err)
				}
			}
		}
	}

	return nil
}

// adjustMemberSeats メンバー席の数を調整する
func (app *WorkspaceApp) adjustMemberSeats(ctx context.Context, constants repository.ConstantsConfigDoc) error {
	// メンバー席
	if constants.DesiredMemberMaxSeats > seatcapacity.MaxSeats { // 上限を超える希望は反映せず、希望を現在の席数に戻す
		if err := app.revertDesiredSeatsOverLimit(ctx, true); err != nil {
			return fmt.Errorf("in revertDesiredSeatsOverLimit(): %w", err)
		}
	} else if constants.DesiredMemberMaxSeats > constants.MemberMaxSeats { // メンバー席を増やす
		app.MessageToLiveChat(ctx, "メンバー限定の席を増やします↗")
		if err := app.writeSeatCount(ctx, app.Repository.UpdateMemberMaxSeats, constants.DesiredMemberMaxSeats); err != nil {
			return fmt.Errorf("in UpdateMemberMaxSeats(): %w", err)
		}
	} else if constants.DesiredMemberMaxSeats < constants.MemberMaxSeats { // メンバー席を減らす
		if constants.FixedMaxSeatsEnabled { // 空席率に関係なく、member_max_seatsをdesiredに合わせる
			// なくなる座席にいるユーザーは退出させる
			seats, err := app.Repository.ReadMemberSeats(ctx)
			if err != nil {
				return fmt.Errorf("in ReadMemberSeats(): %w", err)
			}
			app.MessageToLiveChat(ctx, "メンバー限定の座席数を"+strconv.Itoa(constants.DesiredMemberMaxSeats)+"に固定します↘ 必要な場合は退出してもらうことがあります。")
			for _, seat := range seats {
				if seat.SeatID > constants.DesiredMemberMaxSeats {
					// メンバー席に座っているユーザーはメンバーとして扱う
					app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, true)
					// 退出させる
					if err := app.exitBeyondLimit(ctx, constants.DesiredMemberMaxSeats, true); err != nil {
						return fmt.Errorf("in Out(): %w", err)
					}
				}
			}
			// member_max_seatsを更新
			if err := app.writeSeatCount(ctx, app.Repository.UpdateMemberMaxSeats, constants.DesiredMemberMaxSeats); err != nil {
				return fmt.Errorf("in UpdateMemberMaxSeats(): %w", err)
			}
		} else {
			// member_max_seatsを減らしても、空席率が設定値以上か確認
			seats, err := app.Repository.ReadMemberSeats(ctx)
			if err != nil {
				return fmt.Errorf("in ReadMemberSeats(): %w", err)
			}
			if int(float32(constants.DesiredMemberMaxSeats)*(1.0-constants.MinVacancyRate)) < len(seats) {
				slog.Warn("減らそうとしすぎ。desiredは却下します。",
					"desired", constants.DesiredMemberMaxSeats,
					"current member max seats", constants.MemberMaxSeats,
					"current seats length", len(seats))
				if usesBotSeatControl(ctx) {
					return nil
				}
				if err := app.Repository.UpdateDesiredMemberMaxSeats(ctx, nil, constants.MemberMaxSeats); err != nil {
					return fmt.Errorf("in UpdateDesiredMemberMaxSeats(): %w", err)
				}
			} else {
				// 消えてしまう席にいるユーザーを移動させる
				canShrink, err := app.moveUsersBeyondLimit(ctx, seats, constants.DesiredMemberMaxSeats, true, "人数が減ったためメンバー限定席を減らします↘ 必要な場合は席を移動してもらうことがあります。")
				if err != nil {
					return fmt.Errorf("in moveUsersBeyondLimit(): %w", err)
				}
				if !canShrink {
					return nil
				}
				// member_max_seatsを更新
				if err := app.writeSeatCount(ctx, app.Repository.UpdateMemberMaxSeats, constants.DesiredMemberMaxSeats); err != nil {
					return fmt.Errorf("in UpdateMemberMaxSeats(): %w", err)
				}
			}
		}
	}

	return nil
}
