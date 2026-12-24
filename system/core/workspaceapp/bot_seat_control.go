package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"cloud.google.com/go/firestore"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/internal/logging"
)

// SeatControlRoomConfigEnv は、Bot が自分で計算した希望席数で席数を調整する機能を有効にし、計算に使う部屋構成
// （PROD または DEV）を指定する環境変数。未設定なら無効で、モニターが送った希望席数で調整する。
// 有効にする値と部屋構成を1つにまとめ、部屋構成を指定し忘れたまま有効になる状態を作らない。
const SeatControlRoomConfigEnv = "SEAT_CONTROL_ROOM_CONFIG"

// botSeatControlDecisionTimeout は、希望席数を決める間の Firestore の待ちで、チャットの処理を止め続けないための上限。
const botSeatControlDecisionTimeout = 20 * time.Second

// errRoomDefinitionMismatch は、保存された希望席数が Bot の部屋構成からは作れない値であることを表す。
var errRoomDefinitionMismatch = errors.New("stored desired seats do not fit the room config")

// BotSeatControl は、Bot が計算した希望席数で席数を調整する。
//
// 有効な間は Bot の計算だけを正とする。保存された希望席数（desired-*）は席数を決める材料にせず、モニターが違う部屋の定義で
// 動いていないかを確かめるためだけに読み、確かめた後は Bot の計算結果で上書きする。
// 上書きしておくと、無効に戻した直後に、古い希望席数で席数が動かない。
//
// Check は、チャットを処理する goroutine から呼ぶ。席の移動と退室が ProcessedUser* を使うためである。
type BotSeatControl struct {
	app      *WorkspaceApp
	rooms    seatcapacity.RoomConfig
	roomsErr error

	// reported は、最後にオーナーへ知らせた、調整できない理由の error_class。空なら、調整できている。
	reported string
}

// NewBotSeatControl は、roomConfigName（SeatControlRoomConfigEnv の値）の部屋構成で席数を調整する BotSeatControl を返す。
// 空なら nil を返す。部屋構成の名前が正しくないときは、席数を変えずにオーナーへ知らせるものを返す。
// nil を返すとモニターの希望席数で調整することになり、切り替えたつもりの運用者が気づけないためである。
func NewBotSeatControl(app *WorkspaceApp, roomConfigName string) *BotSeatControl {
	roomConfigName = strings.TrimSpace(roomConfigName)
	if roomConfigName == "" {
		return nil
	}
	rooms, err := seatcapacity.LoadRoomConfig(roomConfigName)
	return &BotSeatControl{app: app, rooms: rooms, roomsErr: err}
}

// seatControlProblem は、席数を Bot の計算どおりに調整できない理由。ゼロ値なら、問題はない。
type seatControlProblem struct {
	class   string // ログの error_class
	message string // オーナーへの説明
	err     error  // 原因のエラー。message で足りるなら nil
}

// Check は、希望席数を計算し、現在の席数と違えば調整する。
func (c *BotSeatControl) Check(ctx context.Context) {
	constants, problem := c.decide(ctx)
	c.report(ctx, problem)
	if constants == nil || (constants.DesiredMaxSeats == constants.MaxSeats && constants.DesiredMemberMaxSeats == constants.MemberMaxSeats) {
		return
	}
	slog.InfoContext(ctx, "adjusting seats to the bot's own calculation",
		"current_general", constants.MaxSeats, "desired_general", constants.DesiredMaxSeats,
		"current_member", constants.MemberMaxSeats, "desired_member", constants.DesiredMemberMaxSeats)
	if err := c.app.adjustSeats(ctx, *constants); err != nil {
		c.app.MessageToOwnerWithError(ctx, "席数の調整に失敗しました", err)
	}
}

// decide は、Bot が計算した希望席数を入れた設定を返す。席数を変えてはいけないときは nil と、その理由を返す。
func (c *BotSeatControl) decide(ctx context.Context) (*repository.ConstantsConfigDoc, seatControlProblem) {
	if c.roomsErr != nil {
		return nil, seatControlProblem{
			class:   "seat_control_room_config_invalid",
			message: fmt.Sprintf("環境変数 %s の値が正しくありません（PROD か DEV を指定してください）。", SeatControlRoomConfigEnv),
		}
	}

	ctx, cancel := context.WithTimeout(ctx, botSeatControlDecisionTimeout)
	defer cancel()
	snapshot, err := c.app.Repository.ReadSeatControlSnapshot(ctx)
	if errors.Is(err, repository.ErrInvalidSeatControlConstants) {
		return nil, seatControlProblem{class: "seat_control_constants_invalid", message: "config/constants の席数の設定が、欠けているか型が合いません。", err: err}
	}
	if err != nil {
		return nil, seatControlProblem{class: "seat_control_firestore_failed", message: "席数の設定と席の利用状況を読み取れませんでした。", err: err}
	}

	desired := c.rooms.DesiredSeats(seatcapacity.Demand{
		FixedMaxSeatsEnabled:     snapshot.FixedMaxSeatsEnabled,
		YoutubeMembershipEnabled: snapshot.YoutubeMembershipEnabled,
		MinVacancyRate:           snapshot.MinVacancyRate,
		NumGeneralSeats:          snapshot.NumGeneralSeats,
		NumMemberSeats:           snapshot.NumMemberSeats,
	})
	desired, problem := limitDesiredSeats(desired, seatcapacity.Seats{General: snapshot.MaxSeats, Member: snapshot.MemberMaxSeats})

	if err := c.replaceStoredDesiredSeats(ctx, snapshot, desired); errors.Is(err, errRoomDefinitionMismatch) {
		return nil, seatControlProblem{
			class: "seat_control_room_definition_mismatch",
			message: fmt.Sprintf("保存された希望席数が、Bot の部屋の定義からは作れない値です。配信画面と Bot で部屋の定義の版が違うか、環境変数 %s が接続先の環境と合っていません。"+
				"そろえた後も、配信画面が次に希望席数を送るまで、この状態が続くことがあります。", SeatControlRoomConfigEnv),
		}
	} else if err != nil {
		return nil, seatControlProblem{class: "seat_control_firestore_failed", message: "希望席数を保存できませんでした。", err: err}
	}

	// 計算と調整で設定が食い違わないよう、読み直さずに同じスナップショットの値を渡す。
	// 計算の後に固定へ切り替わった設定を使うと、可変のつもりの削減で利用者を退室させてしまう。
	return &repository.ConstantsConfigDoc{
		MaxSeats:              snapshot.MaxSeats,
		MemberMaxSeats:        snapshot.MemberMaxSeats,
		DesiredMaxSeats:       desired.General,
		DesiredMemberMaxSeats: desired.Member,
		MinVacancyRate:        float32(snapshot.MinVacancyRate),
		FixedMaxSeatsEnabled:  snapshot.FixedMaxSeatsEnabled,
	}, problem
}

// limitDesiredSeats は、上限を超えた側だけを現在の席数に置き換える。もう一方の席の調整は続ける。
func limitDesiredSeats(desired, current seatcapacity.Seats) (seatcapacity.Seats, seatControlProblem) {
	limited := desired
	if desired.General > seatcapacity.MaxSeats {
		limited.General = current.General
	}
	if desired.Member > seatcapacity.MaxSeats {
		limited.Member = current.Member
	}
	if limited == desired {
		return desired, seatControlProblem{}
	}
	return limited, seatControlProblem{
		class: "seat_control_over_limit",
		message: fmt.Sprintf("計算した希望席数（一般席%d・メンバー席%d）が上限（%d）を超えています。超えた側の席数は変えません。",
			desired.General, desired.Member, seatcapacity.MaxSeats),
	}
}

// replaceStoredDesiredSeats は、保存された希望席数が Bot の部屋構成に合うことを確かめ、desired で置き換える。
// 合わなければ、モニターが違う部屋の定義で動いている証拠なので、消さずに残して errRoomDefinitionMismatch を返す。
// モニターの Lambda が並行して書き込んでも証拠を消さないよう、確かめることと置き換えを1つのトランザクションで行う。
func (c *BotSeatControl) replaceStoredDesiredSeats(ctx context.Context, snapshot repository.SeatControlSnapshot, desired seatcapacity.Seats) error {
	if storedDesiredSeats(snapshot) == desired {
		return nil
	}
	return c.app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		constants, err := c.app.Repository.ReadSystemConstantsConfig(ctx, tx)
		if err != nil {
			return fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
		}
		stored := seatcapacity.Seats{General: constants.DesiredMaxSeats, Member: constants.DesiredMemberMaxSeats}
		if !c.rooms.CanProduce(stored) {
			return errRoomDefinitionMismatch
		}
		if stored == desired {
			return nil
		}
		if err := c.app.Repository.UpdateDesiredSeats(ctx, tx, desired.General, desired.Member); err != nil {
			return fmt.Errorf("in UpdateDesiredSeats(): %w", err)
		}
		return nil
	})
}

// report は、調整できない間は毎回ログに残し、オーナーへは、理由が変わったときと元に戻ったときだけ知らせる。
func (c *BotSeatControl) report(ctx context.Context, problem seatControlProblem) {
	if problem.class != "" {
		slog.WarnContext(ctx, "seats are not adjusted as calculated", logging.ErrorClassAttrs(problem.class, problem.err)...)
	}
	if problem.class == c.reported {
		return
	}
	c.reported = problem.class
	switch {
	case problem.class == "":
		c.app.MessageToOwner(ctx, "席数の自動調整が元に戻りました。")
	case problem.err != nil:
		c.app.MessageToOwnerWithError(ctx, "席数の自動調整を止めています。席数は変えていません。"+problem.message, problem.err)
	default:
		c.app.MessageToOwner(ctx, "席数の自動調整を止めています。"+problem.message)
	}
}
