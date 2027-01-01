package workspaceapp

import (
	"errors"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
)

func (app *WorkspaceApp) ValidateCommand(command utils.CommandDetails) string {
	switch command.CommandType {
	case utils.In:
		return app.ValidateIn(command)
	case utils.Out:
		return ""
	case utils.Info:
		return app.ValidateInfo(command)
	case utils.My:
		return app.ValidateMy(command)
	case utils.Change:
		// seatStateに依存するためChange()の中で行う。
		return ""
	case utils.Seat:
		return app.ValidateSeat(command)
	case utils.Report:
		return app.ValidateReport(command)
	case utils.Kick:
		return app.ValidateKick(command)
	case utils.Check:
		return app.ValidateCheck(command)
	case utils.Block:
		return app.ValidateBlock(command)
	case utils.More:
		return app.ValidateMore(command)
	case utils.Break:
		return app.ValidateBreak(command)
	case utils.Resume:
		return app.ValidateResume(command)
	case utils.Rank:
		return ""
	case utils.Order:
		return app.ValidateOrder(command)
	case utils.Clear:
		return ""
	default:
		return ""
	}
}

func (app *WorkspaceApp) ValidateIn(command utils.CommandDetails) string {
	if text := app.invalidInText(command); text != nil {
		return text(&i18nmsg.Messages{})
	}
	if command.InOption.MinWorkOrderOption.IsOrderSet {
		return app.validateMenuNumber(command.InOption.MinWorkOrderOption.OrderNum)
	}
	return ""
}

// invalidInText は、入室のコマンドの値の誤りのうち、ほかの言語でも返すものを知らせる文を返す。なければ nil を返す。
// 公開された一覧で注文を受けるときのメニュー番号の誤りは、日本語だけで返すため含めない（ValidateIn が調べる）。
func (app *WorkspaceApp) invalidInText(command utils.CommandDetails) presenter.Text {
	// 作業時間の値
	// 値が0かどうかではなく、指定されたかどうかで判断する。`min 0` を、省略（既定の作業時間）と取り違えない。
	if command.InOption.MinWorkOrderOption.IsDurationMinSet {
		inputWorkMin := command.InOption.MinWorkOrderOption.DurationMin
		expect := app.Configs.Constants.MinWorkTimeMin <= inputWorkMin && inputWorkMin <= app.Configs.Constants.MaxWorkTimeMin
		if !expect {
			return func(m *i18nmsg.Messages) string {
				return m.ValidateInvalidWorkTimeRange(app.Configs.Constants.MinWorkTimeMin, app.Configs.Constants.MaxWorkTimeMin)
			}
		}
	}
	// 席番号
	if command.InOption.IsSeatIDSet {
		if command.InOption.SeatID < 0 {
			return (*i18nmsg.Messages).ValidateNegativeSeatId
		}
	}

	// 作業名は特に制限はない
	// pass

	// メニュー番号
	if command.InOption.MinWorkOrderOption.IsOrderSet {
		if app.menuCatalog == nil && app.validateMenuNumber(command.InOption.MinWorkOrderOption.OrderNum) != "" {
			return func(m *i18nmsg.Messages) string { return m.ValidateInvalidMenuNumberRange(len(app.SortedMenuItems)) }
		}
	}

	return nil
}

func (app *WorkspaceApp) ValidateInfo(_ utils.CommandDetails) string {
	// pass

	return ""
}

func (app *WorkspaceApp) ValidateMy(command utils.CommandDetails) string {
	var isRetiredRankSet, isDefaultStudyMinSet, isFavoriteColorSet bool

	for _, option := range command.MyOptions {
		switch option.Type {
		case utils.RetiredRank:
			if isRetiredRankSet {
				return "more than 2 RetiredRank options."
			}
			isRetiredRankSet = true
		case utils.DefaultStudyMin:
			if isDefaultStudyMinSet {
				return "more than 2 DefaultStudyMin options."
			}
			inputDefaultStudyMin := option.IntValue
			if inputDefaultStudyMin != 0 {
				expect := app.Configs.Constants.MinWorkTimeMin <= inputDefaultStudyMin && inputDefaultStudyMin <= app.Configs.Constants.MaxWorkTimeMin
				if !expect {
					return i18nmsg.ValidateInvalidWorkTimeRange(app.Configs.Constants.MinWorkTimeMin, app.Configs.Constants.MaxWorkTimeMin)
				}
			}
			isDefaultStudyMinSet = true
		case utils.FavoriteColor:
			if isFavoriteColorSet {
				return "more than 2 FavoriteColor options."
			}
			expect := utils.IsIncludedInColorNames(option.StringValue) || option.StringValue == ""
			if !expect {
				return i18nmsg.ValidateInvalidFavoriteColorOption(utils.FavoriteColorMyOptionPrefix)
			}
			isFavoriteColorSet = true
		default:
			return "there is an unknown option in command.MyOptions"
		}
	}
	return ""
}

func (app *WorkspaceApp) ValidateSeat(_ utils.CommandDetails) string {
	// pass

	return ""
}

func (app *WorkspaceApp) ValidateKick(command utils.CommandDetails) string {
	// 指定座席番号
	if command.KickOption.SeatID <= 0 {
		return i18nmsg.ValidateNonOneOrMoreSeatId()
	}

	return ""
}

func (app *WorkspaceApp) ValidateCheck(command utils.CommandDetails) string {
	// 指定座席番号
	if command.CheckOption.SeatID <= 0 {
		return i18nmsg.ValidateNonOneOrMoreSeatId()
	}

	return ""
}

func (app *WorkspaceApp) ValidateBlock(command utils.CommandDetails) string {
	// 指定座席番号
	if command.BlockOption.SeatID <= 0 {
		return "席番号は1以上にしてください。"
	}

	return ""
}

func (app *WorkspaceApp) ValidateReport(command utils.CommandDetails) string {
	// 空欄でないか
	if command.ReportOption.Message == "" {
		return i18nmsg.ParseMissingMessage(utils.ReportCommand)
	}

	return ""
}

func (app *WorkspaceApp) ValidateChange(changeOption utils.MinWorkOrderOption, seatState repository.SeatState) error {
	// オプションが1つ以上指定されているか
	if changeOption.NumOptionsSet() == 0 {
		return errors.New(i18nmsg.ValidateMissingOption())
	}

	switch seatState {
	case repository.WorkState:
		// 作業内容
		// pass

		// 入室時間
		if changeOption.IsDurationMinSet {
			inputDurationMin := changeOption.DurationMin
			expect := app.Configs.Constants.MinWorkTimeMin <= inputDurationMin && inputDurationMin <= app.Configs.Constants.MaxWorkTimeMin
			if !expect {
				return errors.New(i18nmsg.ValidateInvalidWorkTimeRange(app.Configs.Constants.MinWorkTimeMin, app.Configs.Constants.MaxWorkTimeMin))
			}
		}
	case repository.BreakState:
		// 作業名
		// pass

		// 休憩時間
		if changeOption.IsDurationMinSet {
			inputDurationMin := changeOption.DurationMin
			expect := app.Configs.Constants.MinBreakDurationMin <= inputDurationMin && inputDurationMin <= app.Configs.Constants.MaxBreakDurationMin
			if !expect {
				return errors.New(i18nmsg.ValidateInvalidBreakTimeRange(app.Configs.Constants.MinBreakDurationMin, app.Configs.Constants.MaxBreakDurationMin))
			}
		}
	}

	return nil
}

func (app *WorkspaceApp) ValidateMore(command utils.CommandDetails) string {
	// 時間オプション
	if command.MoreOption.IsDurationMinSet && command.MoreOption.DurationMin <= 0 {
		return i18nmsg.ValidateNonOneOrMoreExtendedTime()
	}

	return ""
}

func (app *WorkspaceApp) ValidateBreak(command utils.CommandDetails) string {
	// 休憩時間
	if command.BreakOption.IsDurationMinSet {
		inputDurationMin := command.BreakOption.DurationMin
		expect := app.Configs.Constants.MinBreakDurationMin <= inputDurationMin && inputDurationMin <= app.Configs.Constants.MaxBreakDurationMin
		if !expect {
			return i18nmsg.ValidateInvalidBreakTimeRange(app.Configs.Constants.MinBreakDurationMin, app.Configs.Constants.MaxBreakDurationMin)
		}
	}

	return ""
}

func (app *WorkspaceApp) ValidateResume(_ utils.CommandDetails) string {
	// 作業名
	// pass

	return ""
}

func (app *WorkspaceApp) ValidateOrder(command utils.CommandDetails) string {
	if !command.OrderOption.ClearFlag {
		if msg := app.validateMenuNumber(command.OrderOption.IntValue); msg != "" {
			return msg
		}
	}

	return ""
}
