package workspaceapp

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/core/utils"
)

// AdjustMaxSeats 一般席とメンバー席の数を調整する
func (app *WorkspaceApp) AdjustMaxSeats(ctx context.Context) error {
	slog.Info(utils.NameOf(app.AdjustMaxSeats))
	ctx = withReplyKind(ctx, "座席数の調整")
	// UpdateDesiredMaxSeats()などはLambdaからも並列で実行される可能性があるが、競合が起こってもそこまで深刻な問題にはならないためトランザクションは使用しない。

	constants, err := app.Repository.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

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

// seatBeyondLimitMove は、座席数の削減でなくなる席（番号が maxSeats を超える席）に座っている利用者だけを対象とする席移動を返す。
func seatBeyondLimitMove(maxSeats int, isMemberSeat bool) systemSeatMove {
	return systemSeatMove{
		isTarget: func(currentSeat repository.SeatDoc, isInMemberSeat bool) bool {
			return isInMemberSeat == isMemberSeat && currentSeat.SeatID > maxSeats
		},
	}
}

// notifyDesiredSeatsOverLimit は、上限を超える希望席数を反映しなかったことをオーナーへ知らせる。
// 希望席数を現在の席数に戻した後に呼ぶ。戻した後は調整が呼ばれないため、同じ希望について繰り返し知らせない。
func (app *WorkspaceApp) notifyDesiredSeatsOverLimit(ctx context.Context, seatType string, desired, current int) {
	app.MessageToOwner(ctx, fmt.Sprintf("%sの希望席数（%d）が上限（%d）を超えているため、反映しませんでした。席数は%dのままです。",
		seatType, desired, seatcapacity.MaxSeats, current))
}

// adjustGeneralSeats 一般席の数を調整する
func (app *WorkspaceApp) adjustGeneralSeats(ctx context.Context, constants repository.ConstantsConfigDoc) error {
	// 一般席
	if constants.DesiredMaxSeats > seatcapacity.MaxSeats { // 上限を超える希望は反映せず、希望を現在の席数に戻す
		if err := app.Repository.UpdateDesiredMaxSeats(ctx, nil, constants.MaxSeats); err != nil {
			return fmt.Errorf("in UpdateDesiredMaxSeats(): %w", err)
		}
		app.notifyDesiredSeatsOverLimit(ctx, "一般席", constants.DesiredMaxSeats, constants.MaxSeats)
	} else if constants.DesiredMaxSeats > constants.MaxSeats { // 一般席を増やす
		app.MessageToLiveChat(ctx, "席を増やします↗")
		if err := app.Repository.UpdateMaxSeats(ctx, nil, constants.DesiredMaxSeats); err != nil {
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
					if err := app.Out(ctx); err != nil {
						return fmt.Errorf("in Out(): %w", err)
					}
				}
			}

			// max_seatsを更新
			if err := app.Repository.UpdateMaxSeats(ctx, nil, constants.DesiredMaxSeats); err != nil {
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
				if err := app.Repository.UpdateDesiredMaxSeats(ctx, nil, constants.MaxSeats); err != nil {
					return fmt.Errorf("in UpdateDesiredMaxSeats(): %w", err)
				}
			} else {
				// 消えてしまう席にいるユーザーを移動させる
				app.MessageToLiveChat(ctx, "人数が減ったため席を減らします↘ 必要な場合は席を移動してもらうことがあります。")
				for _, seat := range seats {
					if seat.SeatID > constants.DesiredMaxSeats {
						app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, false)
						// 移動させる
						if err := app.moveSeatBySystem(ctx, false, seatBeyondLimitMove(constants.DesiredMaxSeats, false)); err != nil {
							return fmt.Errorf("in moveSeatBySystem(): %w", err)
						}
					}
				}
				// max_seatsを更新
				if err := app.Repository.UpdateMaxSeats(ctx, nil, constants.DesiredMaxSeats); err != nil {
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
		if err := app.Repository.UpdateDesiredMemberMaxSeats(ctx, nil, constants.MemberMaxSeats); err != nil {
			return fmt.Errorf("in UpdateDesiredMemberMaxSeats(): %w", err)
		}
		app.notifyDesiredSeatsOverLimit(ctx, "メンバー席", constants.DesiredMemberMaxSeats, constants.MemberMaxSeats)
	} else if constants.DesiredMemberMaxSeats > constants.MemberMaxSeats { // メンバー席を増やす
		app.MessageToLiveChat(ctx, "メンバー限定の席を増やします↗")
		if err := app.Repository.UpdateMemberMaxSeats(ctx, nil, constants.DesiredMemberMaxSeats); err != nil {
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
					if err := app.Out(ctx); err != nil {
						return fmt.Errorf("in Out(): %w", err)
					}
				}
			}
			// member_max_seatsを更新
			if err := app.Repository.UpdateMemberMaxSeats(ctx, nil, constants.DesiredMemberMaxSeats); err != nil {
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
				if err := app.Repository.UpdateDesiredMemberMaxSeats(ctx, nil, constants.MemberMaxSeats); err != nil {
					return fmt.Errorf("in UpdateDesiredMemberMaxSeats(): %w", err)
				}
			} else {
				// 消えてしまう席にいるユーザーを移動させる
				app.MessageToLiveChat(ctx, "人数が減ったためメンバー限定席を減らします↘ 必要な場合は席を移動してもらうことがあります。")
				for _, seat := range seats {
					if seat.SeatID > constants.DesiredMemberMaxSeats {
						app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, true)
						// 移動させる
						if err := app.moveSeatBySystem(ctx, true, seatBeyondLimitMove(constants.DesiredMemberMaxSeats, true)); err != nil {
							return fmt.Errorf("in moveSeatBySystem(): %w", err)
						}
					}
				}
				// member_max_seatsを更新
				if err := app.Repository.UpdateMemberMaxSeats(ctx, nil, constants.DesiredMemberMaxSeats); err != nil {
					return fmt.Errorf("in UpdateMemberMaxSeats(): %w", err)
				}
			}
		}
	}

	return nil
}
