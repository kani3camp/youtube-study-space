package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/internal/logging"
)

// 希望席数の照合は、Firestore に保存された希望席数と、バックエンドがモニターと同じ規則で計算した値を比べて
// ログに残すだけの処理で、席数の制御には使わない。保存された希望席数は、モニターが送った値か、
// AdjustMaxSeats が席を減らす要求を却下して現在の席数に戻した値である。
// BotSeatControl が有効な間は Bot が計算した値で置き換わるため、モニターとの比較にはならない。
// モニターが希望席数を送らなくなったら比べる相手がなくなるため、このファイルと起動部の呼び出しを削除する。

// SeatParityRoomConfigEnv は、照合に使う部屋構成（PROD または DEV）を指定する環境変数。
const SeatParityRoomConfigEnv = "SEAT_PARITY_ROOM_CONFIG"

const (
	// desiredSeatsParityInterval ごとに、設定の文書1件と件数の集計2回を読む。
	desiredSeatsParityInterval = time.Minute
	// desiredSeatsParityReadTimeout は、読み取りが戻らないまま照合が止まるのを防ぐ。
	desiredSeatsParityReadTimeout = 20 * time.Second
	// desiredSeatsMismatchThreshold より短い食い違いは、席の変化がモニターとAPIを経て反映されるまでの正常なずれとみなす。
	desiredSeatsMismatchThreshold = 5 * time.Minute
	// desiredSeatsParitySummaryInterval ごとに集計を残し、食い違いがなかったのか照合が動いていなかったのかを区別できるようにする。
	desiredSeatsParitySummaryInterval = time.Hour
)

// seatControlSnapshotReader は照合が使える操作を読み取り1つに絞り、書き込みをできなくする。
type seatControlSnapshotReader interface {
	ReadSeatControlSnapshot(ctx context.Context) (repository.SeatControlSnapshot, error)
}

// GoroutineCheckDesiredSeatsParity は、希望席数の照合を ctx がキャンセルされるまで繰り返す。
// roomConfigName はモニターの NEXT_PUBLIC_ROOM_CONFIG と同じ値（PROD または DEV）。空なら照合しない。
func (app *WorkspaceApp) GoroutineCheckDesiredSeatsParity(ctx context.Context, roomConfigName string) {
	if roomConfigName == "" {
		slog.InfoContext(ctx, "desired seats parity check is disabled")
		return
	}
	rooms, err := seatcapacity.LoadRoomConfig(roomConfigName)
	if err != nil {
		slog.ErrorContext(ctx, "desired seats parity check is disabled by invalid config",
			"env", SeatParityRoomConfigEnv, "allowed_values", "PROD, DEV", "error", err)
		return
	}
	checker := newDesiredSeatsParityChecker(app.Repository, rooms, slog.Default().With("room_config", roomConfigName))
	checker.logger.InfoContext(ctx, "desired seats parity check started")
	checker.run(ctx)
}

type desiredSeatsParityChecker struct {
	reader seatControlSnapshotReader
	rooms  seatcapacity.RoomConfig
	logger *slog.Logger

	mismatch desiredSeatsMismatch // 続いている食い違い。食い違っていなければゼロ値

	summarySince time.Time
	summary      desiredSeatsParitySummary
}

// desiredSeatsMismatch は、続いている食い違いの間に一度でも見たことを累積する。
// 記録する時点の値だけでは、直前に変わった場合に原因を取り違えるためである。
type desiredSeatsMismatch struct {
	since          time.Time
	recorded       bool
	generalSeen    bool // 一般席が食い違った
	memberSeen     bool // メンバー席が食い違った
	unfitRoomsSeen bool // 保存された希望席数が、バックエンドの部屋定義から作れない値だった
}

type desiredSeatsParitySummary struct {
	matched, waiting, mismatched, failed, recordedMismatches int
	// unfitRooms は、保存された希望席数が部屋定義から作れない値だった回数。waiting が続いて食い違いを
	// 記録できない場合でも部屋定義の違いに気づけるよう、分類を問わずに数える。
	unfitRooms int
}

type desiredSeatsParity string

const (
	// desiredSeatsMatched は、保存された希望席数とバックエンドの計算が一致している。
	desiredSeatsMatched desiredSeatsParity = "matched"
	// desiredSeatsWaiting は、Bot が希望席数を現在の席数へ反映するのを待っている。モニターは計算結果が現在の席数と
	// 同じ間は送らないため、残っている希望席数は古い可能性があり、一致とも食い違いとも判定しない。
	desiredSeatsWaiting desiredSeatsParity = "waiting"
	// desiredSeatsMismatched は、バックエンドの計算が、保存された希望席数とも現在の席数とも違う。
	desiredSeatsMismatched desiredSeatsParity = "mismatched"
)

func newDesiredSeatsParityChecker(reader seatControlSnapshotReader, rooms seatcapacity.RoomConfig, logger *slog.Logger) *desiredSeatsParityChecker {
	return &desiredSeatsParityChecker{reader: reader, rooms: rooms, logger: logger, summarySince: time.Now()}
}

func (c *desiredSeatsParityChecker) run(ctx context.Context) {
	ticker := time.NewTicker(desiredSeatsParityInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.check(ctx)
		}
	}
}

// check は1回分の照合を行う。失敗は記録だけして呼び出し元へ返さず、panic も Bot 全体を止めないようにここで回復する。
func (c *desiredSeatsParityChecker) check(ctx context.Context) {
	defer c.logSummaryIfDue(ctx)
	defer func() {
		if r := recover(); r != nil {
			c.recordFailure()
			c.logger.ErrorContext(ctx, "desired seats parity check panicked", "panic_type", fmt.Sprintf("%T", r))
		}
	}()

	readCtx, cancel := context.WithTimeout(ctx, desiredSeatsParityReadTimeout)
	defer cancel()
	snapshot, err := c.reader.ReadSeatControlSnapshot(readCtx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		c.recordFailure()
		errorClass := "seat_parity_read_failed"
		if errors.Is(err, repository.ErrInvalidSeatControlConstants) {
			errorClass = "seat_parity_constants_invalid"
		}
		c.logger.WarnContext(ctx, "failed to read for desired seats parity check", logging.ErrorClassAttrs(errorClass, err)...)
		return
	}
	c.compare(ctx, snapshot)
}

func (c *desiredSeatsParityChecker) compare(ctx context.Context, snapshot repository.SeatControlSnapshot) {
	backend := c.rooms.DesiredSeats(seatcapacity.Demand{
		FixedMaxSeatsEnabled:     snapshot.FixedMaxSeatsEnabled,
		YoutubeMembershipEnabled: snapshot.YoutubeMembershipEnabled,
		MinVacancyRate:           snapshot.MinVacancyRate,
		NumGeneralSeats:          snapshot.NumGeneralSeats,
		NumMemberSeats:           snapshot.NumMemberSeats,
	})
	desired := storedDesiredSeats(snapshot)
	fitsRooms := c.rooms.CanProduce(desired)
	if !fitsRooms {
		c.summary.unfitRooms++
	}
	parity := classifyDesiredSeats(backend, snapshot)
	switch parity {
	case desiredSeatsMatched:
		c.summary.matched++
	case desiredSeatsWaiting:
		c.summary.waiting++
	case desiredSeatsMismatched:
		c.summary.mismatched++
	}

	if parity != desiredSeatsMismatched {
		if c.mismatch.recorded {
			c.logger.InfoContext(ctx, "desired seats mismatch ended", "duration_sec", c.mismatchSeconds(), "ended_by", string(parity))
		}
		c.clearMismatch()
		return
	}
	if c.mismatch.since.IsZero() {
		c.mismatch.since = time.Now()
	}
	c.mismatch.generalSeen = c.mismatch.generalSeen || backend.General != desired.General
	c.mismatch.memberSeen = c.mismatch.memberSeen || backend.Member != desired.Member
	c.mismatch.unfitRoomsSeen = c.mismatch.unfitRoomsSeen || !fitsRooms
	if c.mismatch.recorded || time.Since(c.mismatch.since) < desiredSeatsMismatchThreshold {
		return
	}
	c.mismatch.recorded = true
	c.summary.recordedMismatches++
	c.logger.WarnContext(ctx, "desired seats mismatch persisted",
		"duration_sec", c.mismatchSeconds(),
		"backend_general", backend.General,
		"backend_member", backend.Member,
		"desired_general", desired.General,
		"desired_member", desired.Member,
		"current_general", snapshot.MaxSeats,
		"current_member", snapshot.MemberMaxSeats,
		"used_general", snapshot.NumGeneralSeats,
		"used_member", snapshot.NumMemberSeats,
		"min_vacancy_rate", snapshot.MinVacancyRate,
		"fixed", snapshot.FixedMaxSeatsEnabled,
		"membership", snapshot.YoutubeMembershipEnabled,
		"general_mismatch_seen", c.mismatch.generalSeen,
		"member_mismatch_seen", c.mismatch.memberSeen,
		"unfit_rooms_seen", c.mismatch.unfitRoomsSeen,
	)
}

func storedDesiredSeats(snapshot repository.SeatControlSnapshot) seatcapacity.Seats {
	return seatcapacity.Seats{General: snapshot.DesiredMaxSeats, Member: snapshot.DesiredMemberMaxSeats}
}

// classifyDesiredSeats は、一般席とメンバー席の組で判定する。モニターも、組が現在の席数と同じかどうかで送信を決める。
func classifyDesiredSeats(backend seatcapacity.Seats, snapshot repository.SeatControlSnapshot) desiredSeatsParity {
	switch backend {
	case storedDesiredSeats(snapshot):
		return desiredSeatsMatched
	case seatcapacity.Seats{General: snapshot.MaxSeats, Member: snapshot.MemberMaxSeats}:
		return desiredSeatsWaiting
	default:
		return desiredSeatsMismatched
	}
}

// recordFailure は、照合できなかった回をまたいで食い違いが続いたとは扱わない。
func (c *desiredSeatsParityChecker) recordFailure() {
	c.summary.failed++
	c.clearMismatch()
}

func (c *desiredSeatsParityChecker) clearMismatch() {
	c.mismatch = desiredSeatsMismatch{}
}

func (c *desiredSeatsParityChecker) mismatchSeconds() int {
	if c.mismatch.since.IsZero() {
		return 0
	}
	return int(time.Since(c.mismatch.since).Seconds())
}

func (c *desiredSeatsParityChecker) logSummaryIfDue(ctx context.Context) {
	if time.Since(c.summarySince) < desiredSeatsParitySummaryInterval {
		return
	}
	c.logger.InfoContext(ctx, "desired seats parity summary",
		"matched", c.summary.matched,
		"waiting", c.summary.waiting,
		"mismatched", c.summary.mismatched,
		"failed", c.summary.failed,
		"unfit_rooms", c.summary.unfitRooms,
		"recorded_mismatches", c.summary.recordedMismatches,
		"ongoing_mismatch_sec", c.mismatchSeconds(),
	)
	c.summarySince = time.Now()
	c.summary = desiredSeatsParitySummary{}
}
