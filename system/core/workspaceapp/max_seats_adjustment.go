package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"app.modules/core/repository"
	"app.modules/core/studyspaceerror"
	"app.modules/core/utils"
)

// AdjustMaxSeats 一般席とメンバー席の数を調整する。
//
// NOTE: 座席の割り当ては席数の上限をトランザクション外で読むため、縮小の確定と並行した入室・席移動は、
// 上限を超える席にコミットされ得る。そのような席を次の定期確認で必ず解消できるよう、
// 希望の席数と現在の席数が一致しているときも呼び出すこと。
func (app *WorkspaceApp) AdjustMaxSeats(ctx context.Context) error {
	slog.Info(utils.NameOf(app.AdjustMaxSeats))
	// UpdateDesiredMaxSeats()などはLambdaからも並列で実行される可能性があるが、競合が起こってもそこまで深刻な問題にはならないためトランザクションは使用しない。

	constants, err := app.Repository.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

	app.resolveSeatsOverLimit(ctx, constants, false)
	app.resolveSeatsOverLimit(ctx, constants, true)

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

// resolveSeatsOverLimit は、確定済みの上限を超える席にいるユーザーを上限内の空席へ移動させる。
// 座席数固定のとき、または移動できる席がないときは退室させる。
// 1人の処理に失敗しても、ほかのユーザーの処理や席数の調整は続ける。失敗した席は次回の呼び出しで再び対象になる。
func (app *WorkspaceApp) resolveSeatsOverLimit(ctx context.Context, constants repository.ConstantsConfigDoc, isMemberSeat bool) {
	// これから席を増やす場合は、増やした後の上限に収まる席を対象にしない。
	limit := max(constants.MaxSeats, constants.DesiredMaxSeats)
	if isMemberSeat {
		limit = max(constants.MemberMaxSeats, constants.DesiredMemberMaxSeats)
	}
	seats, err := app.Repository.ReadSeatsAboveSeatID(ctx, limit, isMemberSeat)
	if err != nil {
		app.MessageToOwnerWithError(ctx, "failed to read seats over the limit", err)
		return
	}
	for _, seat := range seats {
		slog.WarnContext(ctx, "seat over the limit found", "seat_id", seat.SeatID, "limit", limit, "is_member_seat", isMemberSeat)
		app.SetProcessedUser(seat.UserID, seat.UserDisplayName, seat.UserProfileImageURL, false, false, isMemberSeat)

		if !constants.FixedMaxSeatsEnabled {
			inOption := systemSeatMoveInOption(seat, isMemberSeat, app.currentTime())
			err := app.In(ctx, &inOption)
			if err == nil {
				continue
			}
			if !errors.Is(err, studyspaceerror.ErrNoSeatAvailable) {
				app.MessageToOwnerWithError(ctx, "failed to move user from seat over the limit", err)
				continue
			}
		}
		if err := app.Out(ctx); err != nil {
			app.MessageToOwnerWithError(ctx, "failed to exit user from seat over the limit", err)
		}
	}
}

// adjustGeneralSeats 一般席の数を調整する
func (app *WorkspaceApp) adjustGeneralSeats(ctx context.Context, constants repository.ConstantsConfigDoc) error {
	// 一般席
	if constants.DesiredMaxSeats > constants.MaxSeats { // 一般席を増やす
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
						inOption := systemSeatMoveInOption(seat, false, app.currentTime())
						if err := app.In(ctx, &inOption); err != nil {
							return fmt.Errorf("in In(): %w", err)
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
	if constants.DesiredMemberMaxSeats > constants.MemberMaxSeats { // メンバー席を増やす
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
						inOption := systemSeatMoveInOption(seat, true, app.currentTime())
						if err := app.In(ctx, &inOption); err != nil {
							return fmt.Errorf("in In(): %w", err)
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
