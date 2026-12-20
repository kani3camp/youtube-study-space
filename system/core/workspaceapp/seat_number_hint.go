package workspaceapp

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"google.golang.org/grpc/status"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/studyspaceerror"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
)

// seatNumberHintReadTimeout は、案内の要否を調べる読み取り全体の待ち時間の上限。
// チャットは 1 件ずつ処理するため、読み取りが滞っても後ろの発言を長く待たせない。
const seatNumberHintReadTimeout = 3 * time.Second

// replySeatNumberHint は、`!in 117` のように席番号のつもりで書かれた作業名に、席を選ぶ書き方を別の返信で案内する。
// 入室・席の移動・作業名の更新が成功した後にだけ呼ぶ。入室の結果は変えず、案内のための読み取りや送信が
// 失敗しても何もしない（入室は完了している）。発言の本文はログに出さない。
//
// 席が使用中か、本人の利用上限に掛かっているかは調べない。案内するのは、その番号の席が存在し、
// 本人がすでにその席にいない場合に限る。返信頻度は `!` の付け忘れの案内と同じ制限（missingPrefixHints）を共有する。
func (app *WorkspaceApp) replySeatNumberHint(ctx context.Context, commandString string, command *utils.CommandDetails) {
	if command.CommandType != utils.In || command.InOption.IsSeatIDSet {
		return
	}
	hint, ok := utils.DetectSeatNumberHint(commandString)
	if !ok {
		return
	}
	// メンバーでない人の `/in` は、入室の側で断られている。案内は出さない。
	if hint.IsMemberSeat && !app.ProcessedUserIsMember {
		return
	}
	if !app.missingPrefixHints.WouldAllow(app.ProcessedUserID, app.currentTime()) {
		return
	}

	shouldGuide, err := app.canGuideToSeat(ctx, hint)
	if err != nil {
		slog.WarnContext(ctx, "seat number hint skipped: read failed",
			"error_class", "seat_number_hint_read_failed", "code", status.Code(err).String())
		return
	}
	if !shouldGuide {
		return
	}

	// 読み取りの間に枠を使われていないかを、記録を伴う判定で最終確認する。
	if !app.missingPrefixHints.TryAcquire(app.ProcessedUserID, app.currentTime()) {
		return
	}
	seatCommand := utils.CommandPrefix + strconv.Itoa(hint.SeatID)
	if hint.IsMemberSeat {
		seatCommand = utils.MemberCommandPrefix + strconv.Itoa(hint.SeatID)
	}
	app.MessageToLiveChat(withReplyKind(ctx, "席番号の案内"), i18nmsg.CommonSir(app.ProcessedUserDisplayName)+
		i18nmsg.HintSeatNumber(presenter.SeatIDStr(hint.SeatID, hint.IsMemberSeat), seatCommand, utils.ClearCommand))
}

// canGuideToSeat は、案内する席が存在し、本人がすでにその席にいないかを返す。
// 本人の席は、案内する席と同じ種別の部屋だけを見る。別の種別の部屋にいる人（一般席の人の `/in 3` など）は、
// その席へ移れるため案内してよい。
// 席の有無か本人の席のどちらかを読み取れないときは、案内しない（エラーを返す）。
func (app *WorkspaceApp) canGuideToSeat(ctx context.Context, hint utils.SeatNumberHint) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, seatNumberHintReadTimeout)
	defer cancel()

	exists, err := app.IsSeatExist(ctx, nil, hint.SeatID, hint.IsMemberSeat)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}

	currentSeat, err := app.CurrentSeat(ctx, nil, app.ProcessedUserID, hint.IsMemberSeat)
	if err != nil {
		if errors.Is(err, studyspaceerror.ErrUserNotInTheRoom) {
			return true, nil
		}
		return false, err
	}
	return currentSeat.SeatID != hint.SeatID, nil
}
