package workspaceapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
)

// 基本10席・臨時5席ずつ（メンバー席は基本4席・臨時2席ずつ）の部屋構成。
var parityTestRooms = seatcapacity.RoomConfig{
	General: seatcapacity.SeatTypeCapacity{BasicSeats: 10, TemporaryRoomSeats: []int{5}},
	Member:  seatcapacity.SeatTypeCapacity{BasicSeats: 4, TemporaryRoomSeats: []int{2}},
}

// paritySnapshot は、一般席を9席使っていて、バックエンドの計算が一般15席・メンバー4席になる状況を返す。
func paritySnapshot(desired, current seatcapacity.Seats) repository.SeatControlSnapshot {
	return repository.SeatControlSnapshot{
		SeatControlSettings: repository.SeatControlSettings{
			MaxSeats:                 current.General,
			MemberMaxSeats:           current.Member,
			DesiredMaxSeats:          desired.General,
			DesiredMemberMaxSeats:    desired.Member,
			MinVacancyRate:           0.2,
			YoutubeMembershipEnabled: true,
		},
		NumGeneralSeats: 9,
		NumMemberSeats:  1,
	}
}

func TestClassifyDesiredSeats(t *testing.T) {
	backend := seatcapacity.Seats{General: 15, Member: 4}
	for _, tc := range []struct {
		name             string
		desired, current seatcapacity.Seats
		want             desiredSeatsParity
	}{
		{"希望席数と同じなら一致", seatcapacity.Seats{General: 15, Member: 4}, seatcapacity.Seats{General: 10, Member: 4}, desiredSeatsMatched},
		{"現在の席数とだけ同じなら、Bot の反映待ち", seatcapacity.Seats{General: 20, Member: 4}, seatcapacity.Seats{General: 15, Member: 4}, desiredSeatsWaiting},
		{"どちらとも違えば食い違い", seatcapacity.Seats{General: 10, Member: 4}, seatcapacity.Seats{General: 10, Member: 4}, desiredSeatsMismatched},
		{"メンバー席だけ違っても食い違い", seatcapacity.Seats{General: 15, Member: 6}, seatcapacity.Seats{General: 15, Member: 6}, desiredSeatsMismatched},
		{"一般席とメンバー席が別々の組と同じなら食い違い", seatcapacity.Seats{General: 15, Member: 6}, seatcapacity.Seats{General: 10, Member: 4}, desiredSeatsMismatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyDesiredSeats(backend, paritySnapshot(tc.desired, tc.current)))
		})
	}
}

type parityReaderFunc func(ctx context.Context) (repository.SeatControlSnapshot, error)

func (f parityReaderFunc) ReadSeatControlSnapshot(ctx context.Context) (repository.SeatControlSnapshot, error) {
	return f(ctx)
}

// runParityCheck は、仮想時刻で duration の間だけ照合を動かし、残したログを返す。
// read には、起動からの経過時間（1分ごと）を渡す。
func runParityCheck(t *testing.T, duration time.Duration, read func(elapsed time.Duration) (repository.SeatControlSnapshot, error)) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		reader := parityReaderFunc(func(context.Context) (repository.SeatControlSnapshot, error) {
			return read(time.Since(start))
		})
		ctx, cancel := context.WithCancel(t.Context())
		checker := newDesiredSeatsParityChecker(reader, parityTestRooms, slog.New(slog.NewJSONHandler(&buf, nil)))
		done := make(chan struct{})
		go func() {
			defer close(done)
			checker.run(ctx)
		}()
		time.Sleep(duration + time.Second)
		cancel()
		<-done
	})

	var logs []map[string]any
	decoder := json.NewDecoder(&buf)
	for decoder.More() {
		var entry map[string]any
		require.NoError(t, decoder.Decode(&entry))
		logs = append(logs, entry)
	}
	return logs
}

func logsWithMessage(logs []map[string]any, message string) []map[string]any {
	var found []map[string]any
	for _, entry := range logs {
		if entry["msg"] == message {
			found = append(found, entry)
		}
	}
	return found
}

func TestDesiredSeatsParityChecker_RecordsOnlyPersistentMismatch(t *testing.T) {
	matched := paritySnapshot(seatcapacity.Seats{General: 15, Member: 4}, seatcapacity.Seats{General: 15, Member: 4})
	stale := paritySnapshot(seatcapacity.Seats{General: 10, Member: 4}, seatcapacity.Seats{General: 10, Member: 4})

	t.Run("一致していれば食い違いを記録せず、1時間ごとに集計を残す", func(t *testing.T) {
		logs := runParityCheck(t, time.Hour, func(time.Duration) (repository.SeatControlSnapshot, error) { return matched, nil })

		require.Len(t, logs, 1)
		assert.Equal(t, "desired seats parity summary", logs[0]["msg"])
		assert.EqualValues(t, 60, logs[0]["matched"])
		assert.EqualValues(t, 0, logs[0]["recorded_mismatches"])
		assert.EqualValues(t, 0, logs[0]["unfit_rooms"])
	})

	t.Run("5分に満たない食い違いの繰り返しは記録しない", func(t *testing.T) {
		logs := runParityCheck(t, time.Hour, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
			if int(elapsed.Minutes())%6 == 0 {
				return matched, nil
			}
			return stale, nil
		})

		assert.Empty(t, logsWithMessage(logs, "desired seats mismatch persisted"))
		summaries := logsWithMessage(logs, "desired seats parity summary")
		require.Len(t, summaries, 1)
		assert.EqualValues(t, 50, summaries[0]["mismatched"])
	})

	t.Run("5分続いたら1回だけ件数と席数を記録し、終わったら長さを記録する", func(t *testing.T) {
		logs := runParityCheck(t, 30*time.Minute, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
			if elapsed > 20*time.Minute {
				return matched, nil
			}
			return stale, nil
		})

		records := logsWithMessage(logs, "desired seats mismatch persisted")
		require.Len(t, records, 1)
		delete(records[0], "time")
		assert.Equal(t, map[string]any{
			"level": "WARN", "msg": "desired seats mismatch persisted", "duration_sec": 300.0,
			"backend_general": 15.0, "backend_member": 4.0,
			"desired_general": 10.0, "desired_member": 4.0,
			"current_general": 10.0, "current_member": 4.0,
			"used_general": 9.0, "used_member": 1.0,
			"min_vacancy_rate": 0.2, "fixed": false, "membership": true,
			"general_mismatch_seen": true, "member_mismatch_seen": false, "unfit_rooms_seen": false,
		}, records[0])
		ended := logsWithMessage(logs, "desired seats mismatch ended")
		require.Len(t, ended, 1)
		assert.EqualValues(t, 20*60, ended[0]["duration_sec"])
		assert.Equal(t, "matched", ended[0]["ended_by"])
	})

	t.Run("食い違いの途中で一度だけ見た状態も、警告に残す", func(t *testing.T) {
		logs := runParityCheck(t, 10*time.Minute, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
			if int(elapsed.Minutes()) == 2 {
				// 一般席だけ一致し、メンバー席は部屋の定義から作れない値
				seats := seatcapacity.Seats{General: 15, Member: 5}
				return paritySnapshot(seats, seats), nil
			}
			return stale, nil
		})

		records := logsWithMessage(logs, "desired seats mismatch persisted")
		require.Len(t, records, 1)
		assert.EqualValues(t, 4, records[0]["desired_member"], "記録する時点の値は部屋の定義に合っている")
		assert.Equal(t, true, records[0]["general_mismatch_seen"])
		assert.Equal(t, true, records[0]["member_mismatch_seen"])
		assert.Equal(t, true, records[0]["unfit_rooms_seen"])
	})

	t.Run("前の食い違いで見た状態は、次の食い違いに持ち越さない", func(t *testing.T) {
		unfit := paritySnapshot(seatcapacity.Seats{General: 12, Member: 5}, seatcapacity.Seats{General: 12, Member: 5})
		waiting := paritySnapshot(seatcapacity.Seats{General: 10, Member: 4}, seatcapacity.Seats{General: 15, Member: 4})
		logs := runParityCheck(t, 20*time.Minute, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
			switch minutes := int(elapsed.Minutes()); {
			case minutes < 8:
				return unfit, nil
			case minutes == 8:
				return waiting, nil
			default:
				return stale, nil
			}
		})

		records := logsWithMessage(logs, "desired seats mismatch persisted")
		require.Len(t, records, 2)
		assert.Equal(t, true, records[0]["unfit_rooms_seen"])
		assert.Equal(t, false, records[1]["unfit_rooms_seen"])
		assert.Equal(t, false, records[1]["member_mismatch_seen"])
		ended := logsWithMessage(logs, "desired seats mismatch ended")
		require.Len(t, ended, 1)
		assert.Equal(t, "waiting", ended[0]["ended_by"])
	})

	// 警告が出ない場合でも、部屋の定義の違いは集計から分かる。
	unfitWaiting := paritySnapshot(seatcapacity.Seats{General: 12, Member: 4}, seatcapacity.Seats{General: 15, Member: 4})
	unfitMismatched := paritySnapshot(seatcapacity.Seats{General: 12, Member: 4}, seatcapacity.Seats{General: 12, Member: 4})
	for _, tc := range []struct {
		name           string
		waitingMinutes func(minutes int) bool
	}{
		{"毎回 waiting でも", func(int) bool { return true }},
		{"食い違いが5分になる前に waiting を挟んでも", func(minutes int) bool { return minutes%5 == 0 }},
	} {
		t.Run(tc.name+"、部屋の定義から作れない希望席数を集計で数える", func(t *testing.T) {
			logs := runParityCheck(t, time.Hour, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
				if tc.waitingMinutes(int(elapsed.Minutes())) {
					return unfitWaiting, nil
				}
				return unfitMismatched, nil
			})

			assert.Empty(t, logsWithMessage(logs, "desired seats mismatch persisted"))
			summaries := logsWithMessage(logs, "desired seats parity summary")
			require.Len(t, summaries, 1)
			assert.EqualValues(t, 60, summaries[0]["unfit_rooms"])
		})
	}
}

func TestDesiredSeatsParityChecker_ContinuesAfterFailure(t *testing.T) {
	matched := paritySnapshot(seatcapacity.Seats{General: 15, Member: 4}, seatcapacity.Seats{General: 15, Member: 4})

	logs := runParityCheck(t, time.Hour, func(elapsed time.Duration) (repository.SeatControlSnapshot, error) {
		switch int(elapsed.Minutes()) {
		case 1:
			return repository.SeatControlSnapshot{}, errors.New("synthetic-secret")
		case 2:
			panic("synthetic-secret")
		case 3:
			return repository.SeatControlSnapshot{}, fmt.Errorf("synthetic-secret: %w", repository.ErrInvalidSeatControlConstants)
		default:
			return matched, nil
		}
	})

	summaries := logsWithMessage(logs, "desired seats parity summary")
	require.Len(t, summaries, 1)
	assert.EqualValues(t, 3, summaries[0]["failed"])
	assert.EqualValues(t, 57, summaries[0]["matched"])
	failures := logsWithMessage(logs, "failed to read for desired seats parity check")
	require.Len(t, failures, 2)
	assert.Equal(t, "seat_parity_read_failed", failures[0]["error_class"])
	assert.Equal(t, "seat_parity_constants_invalid", failures[1]["error_class"], "設定の不備は Firestore の障害と区別する")
	raw, err := json.Marshal(logs)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "synthetic-secret", "エラーや panic の本文はログに出さない")
}

// 部屋構成が未設定・不正なら、Firestore を読まずに終わる（Repository が nil なので、読めば panic する）。
func TestGoroutineCheckDesiredSeatsParity_DisabledWithoutValidRoomConfig(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	app := &WorkspaceApp{}

	app.GoroutineCheckDesiredSeatsParity(context.Background(), "")
	assert.NotContains(t, logs.String(), `"level":"ERROR"`, "未設定は正常")

	app.GoroutineCheckDesiredSeatsParity(context.Background(), "synthetic-value")
	assert.Contains(t, logs.String(), `"level":"ERROR"`)
	assert.Contains(t, logs.String(), "SEAT_PARITY_ROOM_CONFIG")
	assert.Contains(t, logs.String(), "PROD, DEV")
	assert.NotContains(t, logs.String(), "synthetic-value", "設定された値は出さない")
}
