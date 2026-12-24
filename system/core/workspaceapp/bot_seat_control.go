package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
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

const (
	// botSeatControlDecisionTimeout は、希望席数を決める間の Firestore の待ちで、チャットの処理を止め続けないための上限。
	botSeatControlDecisionTimeout = 20 * time.Second
	// botSeatControlReminderInterval は、同じ理由が続く間、オーナーへ知らせ直す間隔。最初の通知が届かないか見落とされても気づけるようにする。
	botSeatControlReminderInterval = time.Hour
)

var (
	// errSeatControlPremise は、席数の計算の前提を確かめられなかったか、前提が変わったために、トランザクションを確定しなかったことを表す。
	errSeatControlPremise = errors.New("seat control premise does not hold")
	// errSeatSettingsChanged は、席数の計算に使った設定か現在の席数が、計算の後に変わったことを表す。
	errSeatSettingsChanged = errors.New("seat settings changed after calculation")
	// errRoomDefinitionMismatch は、保存された希望席数が Bot の部屋構成からは作れない値であることを表す。
	errRoomDefinitionMismatch = errors.New("stored desired seats do not fit the room config")
)

// BotSeatControl は、Bot が計算した希望席数で席数を調整する。
//
// 有効な間は Bot の計算だけを正とする。保存された希望席数（desired-*）は席数を決める材料にせず、モニターが違う部屋の定義で
// 動いていないかを確かめるためだけに読み、確かめた後は Bot の計算結果で上書きする。
// モニターも並行して書き込むため、上書きした値が残り続けるとは限らない。
//
// Check は、チャットを処理する goroutine から呼ぶ。席の移動と退室が ProcessedUser* を使うためである。
type BotSeatControl struct {
	app      *WorkspaceApp
	rooms    seatcapacity.RoomConfig
	roomsErr error

	// reported は、最後にオーナーへ知らせた、調整できない理由の error_class。空なら、調整できている。
	reported   string
	reportedAt time.Time
	// recoveryUndelivered は、元に戻った知らせを送れなかったことを表す。reportedAt は、最後に送ろうとした時刻になる。
	recoveryUndelivered bool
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

// seatControlPremise は、希望席数の計算に使った設定と、計算した時点の席数。
// 計算・席の移動・退室・席数の更新は別々のトランザクションなので、どれも確定する前に、前提が変わっていないかを確かめる。
type seatControlPremise struct {
	rooms                   seatcapacity.RoomConfig
	fixed, membership       bool
	minVacancyRate          float64 // 単精度に丸めると、必要な席数が変わる変更を見逃すことがある
	general, member         seatChange
	storedDesiredAtSnapshot seatcapacity.Seats
}

// seatChange は、1種類の席の、調整する前と後の席数。
type seatChange struct{ from, to int }

// matches は、seats が調整の途中で取り得る値かを返す。調整では一般席とメンバー席を順に変えるため、どちらの値も正常である。
func (c seatChange) matches(seats int) bool { return seats == c.from || seats == c.to }

// changesSeats は、現在の席数を変える必要があるかを返す。
func (p seatControlPremise) changesSeats() bool {
	return p.general.from != p.general.to || p.member.from != p.member.to
}

// needsWrite は、現在の席数か、保存された希望席数を変える必要があるかを返す。
func (p seatControlPremise) needsWrite() bool {
	return p.changesSeats() || p.storedDesiredAtSnapshot != p.desired()
}

func (p seatControlPremise) desired() seatcapacity.Seats {
	return seatcapacity.Seats{General: p.general.to, Member: p.member.to}
}

// constants は、調整の処理へ渡す設定を返す。計算と調整で設定が食い違わないよう、読み直さずに計算に使った値を渡す。
func (p seatControlPremise) constants() repository.ConstantsConfigDoc {
	return repository.ConstantsConfigDoc{
		MaxSeats:              p.general.from,
		MemberMaxSeats:        p.member.from,
		DesiredMaxSeats:       p.general.to,
		DesiredMemberMaxSeats: p.member.to,
		MinVacancyRate:        float32(p.minVacancyRate),
		FixedMaxSeatsEnabled:  p.fixed,
	}
}

// verify は、latest で前提が変わっていないかを確かめる。
// 希望席数は、モニターが送り続けるため計算と違っていてもよいが、Bot の部屋構成から作れない値なら、モニターが違う部屋の定義で動いている。
func (p seatControlPremise) verify(latest repository.SeatControlSettings) error {
	if latest.FixedMaxSeatsEnabled != p.fixed ||
		latest.YoutubeMembershipEnabled != p.membership ||
		latest.MinVacancyRate != p.minVacancyRate ||
		!p.general.matches(latest.MaxSeats) ||
		!p.member.matches(latest.MemberMaxSeats) {
		return errSeatSettingsChanged
	}
	if !p.rooms.CanProduce(seatcapacity.Seats{General: latest.DesiredMaxSeats, Member: latest.DesiredMemberMaxSeats}) {
		return errRoomDefinitionMismatch
	}
	return nil
}

type seatControlPremiseKey struct{}

// withSeatControlPremise は、ctx で実行するすべてのトランザクションを、前提が成り立つときだけ確定させる。
func withSeatControlPremise(ctx context.Context, premise seatControlPremise) context.Context {
	return context.WithValue(ctx, seatControlPremiseKey{}, premise)
}

// usesBotSeatControl は、Bot が計算した希望席数で席数を調整している途中かを返す。
func usesBotSeatControl(ctx context.Context) bool {
	_, ok := ctx.Value(seatControlPremiseKey{}).(seatControlPremise)
	return ok
}

// verifySeatControlPremise は、ctx が前提を持つときだけ、tx の中で前提を確かめる。
func (app *WorkspaceApp) verifySeatControlPremise(ctx context.Context, tx *firestore.Transaction) error {
	premise, ok := ctx.Value(seatControlPremiseKey{}).(seatControlPremise)
	if !ok {
		return nil
	}
	_, err := app.readVerifiedSeatSettings(ctx, tx, premise)
	return err
}

// readVerifiedSeatSettings は、tx の中で席数の設定を読み、前提が成り立つときだけ返す。
// 計算のときと同じ検査で読むので、項目が欠けたときも、0 や false とみなさずにエラーにする。
// 同じトランザクションで読むので、確かめてから確定するまでの間に設定が変わったら、Firestore が確定を拒む。
func (app *WorkspaceApp) readVerifiedSeatSettings(ctx context.Context, tx *firestore.Transaction, premise seatControlPremise) (repository.SeatControlSettings, error) {
	latest, err := app.Repository.ReadSeatControlSettings(ctx, tx)
	if err != nil {
		return latest, fmt.Errorf("%w: in ReadSeatControlSettings(): %w", errSeatControlPremise, err)
	}
	if err := premise.verify(latest); err != nil {
		return latest, fmt.Errorf("%w: %w", errSeatControlPremise, err)
	}
	return latest, nil
}

// seatControlProblem は、席数を Bot の計算どおりに調整できない理由。ゼロ値なら、問題はない。
type seatControlProblem struct {
	class   string // ログの error_class
	message string // オーナーへの説明
	err     error  // 原因のエラー。message で足りるなら nil
}

// Check は、希望席数を計算し、現在の席数と違えば調整する。
//
// 計算の後に設定が変わっていたら、計算を捨てて何も変えない。新しい設定での計算は、次の Check が行う。
func (c *BotSeatControl) Check(ctx context.Context) {
	premise, problem := c.decide(ctx)
	if premise != nil && premise.changesSeats() {
		desired := premise.desired()
		slog.InfoContext(ctx, "adjusting seats to the bot's own calculation",
			"current_general", premise.general.from, "desired_general", desired.General,
			"current_member", premise.member.from, "desired_member", desired.Member)
		if err := c.app.adjustSeats(withSeatControlPremise(ctx, *premise), premise.constants()); err != nil {
			problem = seatControlProblemOf(err, "seat_control_adjust_failed", "席数の調整に失敗しました。次の確認でやり直します。")
		}
	}
	if errors.Is(problem.err, errSeatSettingsChanged) {
		slog.InfoContext(ctx, "discarded seat calculation because the settings changed")
		return
	}
	c.report(ctx, problem)
}

// decide は、希望席数を計算して保存し、調整の前提を返す。席数を変えてはいけないときは nil と、その理由を返す。
// 希望席数が計算と同じでも、席数を変える前に必ず前提を確かめる。
func (c *BotSeatControl) decide(ctx context.Context) (*seatControlPremise, seatControlProblem) {
	ctx, cancel := context.WithTimeout(ctx, botSeatControlDecisionTimeout)
	defer cancel()
	premise, problem := c.calculate(ctx)
	if premise == nil || !premise.needsWrite() {
		return premise, problem
	}
	if err := c.replaceStoredDesiredSeats(ctx, *premise); err != nil {
		return nil, seatControlProblemOf(err, "seat_control_adjust_failed", "席数の調整に失敗しました。次の確認でやり直します。")
	}
	return premise, problem
}

// seatControlProblemOf は、err を調整できない理由にする。設定の不備と部屋の定義の違いのほかは、class と message を使う。
func seatControlProblemOf(err error, class, message string) seatControlProblem {
	switch {
	case errors.Is(err, repository.ErrInvalidSeatControlConstants):
		return seatControlProblem{class: "seat_control_constants_invalid", message: "席数の自動調整を止めています。config/constants の席数の設定が、欠けているか正しい値ではありません。", err: err}
	case errors.Is(err, errRoomDefinitionMismatch):
		return seatControlProblem{
			class: "seat_control_room_definition_mismatch",
			message: fmt.Sprintf("席数の自動調整を止めています。保存された希望席数が、Bot の部屋の定義からは作れない値です。配信画面と Bot で部屋の定義の版が違うか、環境変数 %s が接続先の環境と合っていません。"+
				"そろえた後も、配信画面が次に希望席数を送るまで、この状態が続くことがあります。", SeatControlRoomConfigEnv),
		}
	default:
		return seatControlProblem{class: class, message: message, err: err}
	}
}

// calculate は、希望席数を計算し、調整の前提を返す。計算できないときは nil と、その理由を返す。
func (c *BotSeatControl) calculate(ctx context.Context) (*seatControlPremise, seatControlProblem) {
	if c.roomsErr != nil {
		return nil, seatControlProblem{
			class:   "seat_control_room_config_invalid",
			message: fmt.Sprintf("席数の自動調整を止めています。環境変数 %s の値が正しくありません（PROD か DEV を指定してください）。", SeatControlRoomConfigEnv),
		}
	}

	snapshot, err := c.app.Repository.ReadSeatControlSnapshot(ctx)
	if err == nil && (math.IsNaN(snapshot.MinVacancyRate) || math.IsInf(snapshot.MinVacancyRate, 0)) {
		err = fmt.Errorf("min vacancy rate is not finite: %w", repository.ErrInvalidSeatControlConstants)
	}
	if err != nil {
		return nil, seatControlProblemOf(err, "seat_control_read_failed", "席数の自動調整を止めています。席数の設定と席の利用状況を読み取れませんでした。")
	}

	desired := c.rooms.DesiredSeats(seatcapacity.Demand{
		FixedMaxSeatsEnabled:     snapshot.FixedMaxSeatsEnabled,
		YoutubeMembershipEnabled: snapshot.YoutubeMembershipEnabled,
		MinVacancyRate:           snapshot.MinVacancyRate,
		NumGeneralSeats:          snapshot.NumGeneralSeats,
		NumMemberSeats:           snapshot.NumMemberSeats,
	})
	desired, problem := limitDesiredSeats(desired, seatcapacity.Seats{General: snapshot.MaxSeats, Member: snapshot.MemberMaxSeats})
	return &seatControlPremise{
		rooms:                   c.rooms,
		fixed:                   snapshot.FixedMaxSeatsEnabled,
		membership:              snapshot.YoutubeMembershipEnabled,
		minVacancyRate:          snapshot.MinVacancyRate,
		general:                 seatChange{from: snapshot.MaxSeats, to: desired.General},
		member:                  seatChange{from: snapshot.MemberMaxSeats, to: desired.Member},
		storedDesiredAtSnapshot: storedDesiredSeats(snapshot),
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

// replaceStoredDesiredSeats は、前提を確かめたトランザクションの中で、保存された希望席数を計算結果に置き換える。
func (c *BotSeatControl) replaceStoredDesiredSeats(ctx context.Context, premise seatControlPremise) error {
	return c.app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		latest, err := c.app.readVerifiedSeatSettings(ctx, tx, premise)
		if err != nil {
			return err
		}
		desired := premise.desired()
		if latest.DesiredMaxSeats == desired.General && latest.DesiredMemberMaxSeats == desired.Member {
			return nil
		}
		if err := c.app.Repository.UpdateDesiredSeats(ctx, tx, desired.General, desired.Member); err != nil {
			return fmt.Errorf("in UpdateDesiredSeats(): %w", err)
		}
		return nil
	})
}

// report は、調整できない間は毎回ログに残し、オーナーへは、理由が変わったとき・同じ理由が botSeatControlReminderInterval 続いたとき・
// 調整できる状態に戻ったときだけ知らせる。
func (c *BotSeatControl) report(ctx context.Context, problem seatControlProblem) {
	if problem.class == "" {
		c.reportRecovery(ctx)
		return
	}
	c.recoveryUndelivered = false
	slog.WarnContext(ctx, "seats are not adjusted as calculated", logging.ErrorClassAttrs(problem.class, problem.err)...)
	message := problem.message
	if problem.class == c.reported {
		if time.Since(c.reportedAt) < botSeatControlReminderInterval {
			return
		}
		message = "（続いています）" + message
	}
	c.reported, c.reportedAt = problem.class, time.Now()
	if problem.err != nil {
		c.app.MessageToOwnerWithError(ctx, message, problem.err)
		return
	}
	c.app.MessageToOwner(ctx, message)
}

// reportRecovery は、調整できる状態に戻ったことを1回だけ知らせる。送れなかったら、botSeatControlReminderInterval 後に送り直す。
func (c *BotSeatControl) reportRecovery(ctx context.Context) {
	if c.reported == "" || (c.recoveryUndelivered && time.Since(c.reportedAt) < botSeatControlReminderInterval) {
		return
	}
	if err := c.app.MessageToOwnerOrError(ctx, "席数の自動調整が元に戻りました。"); err != nil {
		slog.ErrorContext(ctx, "failed to send message to owner", logging.ErrorClassAttrs("delivery_failed", err)...)
		c.recoveryUndelivered, c.reportedAt = true, time.Now()
		return
	}
	c.reported, c.recoveryUndelivered = "", false
}
