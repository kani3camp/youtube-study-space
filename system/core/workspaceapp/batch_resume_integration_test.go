//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// 自動退室予定（Until）に達した休憩席は自動復帰させず、次の自動退室で退室させる。
// 復帰させると、Until から次の自動退室までの時間が作業時間に余分に加算される。
func TestOrganizeDBResumeLeavesExpiredSeatToAutoExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	until := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	const (
		userID     = "UCsyntheticResumeExpired1"
		workedTime = 20 * time.Minute // 休憩前の作業時間
	)
	ctx := context.Background()

	for _, isMemberRoom := range []bool{false, true} {
		for _, tt := range []struct {
			name       string
			breakUntil time.Duration // 以下、いずれも Until からの差
			autoExitAt time.Duration // 復帰の直前に行う自動退室の時刻
			listAt     time.Duration // 復帰の候補を選ぶ時刻
			resumeAt   time.Duration // 復帰のトランザクションの時刻
			wantResume bool
		}{
			{"退室予定の1秒前は復帰する", -10 * time.Second, -time.Second, -time.Second, -time.Second, true},
			{"退室予定と同時刻は復帰しない", -10 * time.Second, 0, 0, 0, false},
			{"休憩の終了予定が退室予定と同じで、自動退室の直後に退室予定を過ぎた", 0, 0, time.Second, time.Second, false},
			{"候補を選んだ後、復帰の処理が退室予定より遅れた", -10 * time.Second, -5 * time.Second, -5 * time.Second, time.Second, false},
		} {
			t.Run(fmt.Sprintf("メンバー席=%v/%s", isMemberRoom, tt.name), func(t *testing.T) {
				integrationtest.ResetFirestore(t)
				require.NoError(t, i18n.LoadLocaleFolderFS())
				repo := integrationtest.NewFirestoreController(t)
				breakStartedAt := until.Add(-10 * time.Minute)
				seat := repository.SeatDoc{
					SeatID: 1, UserID: userID, SessionID: "synthetic-resume-expired", UserDisplayName: "休憩ユーザー", WorkName: "読書",
					State: repository.BreakState, EnteredAt: breakStartedAt.Add(-workedTime), Until: until,
					CurrentStateStartedAt: breakStartedAt, CurrentStateUntil: until.Add(tt.breakUntil), CurrentSegmentStartedAt: breakStartedAt,
					CumulativeWorkSec: int(workedTime.Seconds()), DailyCumulativeWorkSec: int(workedTime.Seconds()),
				}
				require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: seat.EnteredAt}))
				createSeat(t, repo, seat, isMemberRoom)
				require.NoError(t, repo.CreateWorkSegmentDoc(ctx, nil, repository.WorkSegmentDoc{
					UserID: userID, SeatID: seat.SeatID, IsMemberSeat: isMemberRoom, SessionID: seat.SessionID, WorkName: seat.WorkName, SegmentType: repository.WorkState,
					StartedAt: seat.EnteredAt, EndedAt: breakStartedAt, DurationSec: seat.CumulativeWorkSec,
				}))
				snapshot, err := repo.ReadSeat(ctx, nil, seat.SeatID, isMemberRoom)
				require.NoError(t, err)

				now := until.Add(tt.autoExitAt)
				hooked := &hookedRepository{FirestoreControllerImplements: repo}
				app := newRaceApp(hooked, raceConstants, func() time.Time { return now })
				require.NoError(t, app.OrganizeDBAutoExit(ctx, isMemberRoom))
				require.Len(t, seatsOfUser(t, repo, userID), 1, "自動退室は退室予定を過ぎてから行う")

				now = until.Add(tt.listAt)
				hooked.beforeAttempt = func(int) { now = until.Add(tt.resumeAt) }
				require.NoError(t, app.OrganizeDBResume(ctx, isMemberRoom))
				hooked.beforeAttempt = nil
				seats := seatsOfUser(t, repo, userID)
				require.Len(t, seats, 1)
				wantWorkSec := seat.CumulativeWorkSec
				if tt.wantResume {
					assert.Equal(t, repository.WorkState, seats[0].State)
					assert.True(t, seats[0].CurrentStateStartedAt.Equal(until.Add(tt.resumeAt)))
					assert.Len(t, app.chat.Messages(), 1)
					wantWorkSec += int((time.Minute - tt.resumeAt).Seconds())
				} else {
					assert.True(t, snapshot.Equal(seats[0]), "退室予定に達した席が変更されている: %+v", seats[0])
					assert.Empty(t, app.chat.Messages(), "復帰しなかった利用者に投稿しない")
				}

				// 次の定時処理で退室する。
				now = until.Add(time.Minute)
				require.NoError(t, app.OrganizeDB(ctx, isMemberRoom))
				assert.Empty(t, seatsOfUser(t, repo, userID))
				assert.Empty(t, app.alerts.Alerts())
				user, err := repo.ReadUser(ctx, nil, userID)
				require.NoError(t, err)
				assert.True(t, user.LastExited.Equal(now))
				assert.Equal(t, wantWorkSec, user.TotalStudySec, "復帰しなければ、休憩前の作業時間だけが加算される")
				assert.Equal(t, wantWorkSec, user.DailyTotalStudySec)
			})
		}
	}
}
