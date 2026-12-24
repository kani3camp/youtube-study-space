//go:build integration

package workspaceapp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/internal/integrationtest"
)

// 同じ席の退室と入室が同じ時刻で記録されても、Firestore に保存した履歴から最近の着席時間を求められる。
func TestRecentSittingTimeWithSimultaneousActivities(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	const (
		userID = "UCsyntheticSitting0000001"
		seatID = 3
	)
	noon := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	recentRange := time.Duration(raceConstants.RecentRangeMin) * time.Minute
	ctx := context.Background()

	setup := func(t *testing.T) (app raceApp, repo *repository.FirestoreControllerImplements, now *time.Time, in func(min int)) {
		t.Helper()
		integrationtest.ResetFirestore(t)
		require.NoError(t, i18n.LoadLocaleFolderFS())
		repo = integrationtest.NewFirestoreController(t)
		_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, raceConstants)
		require.NoError(t, err)
		require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{}))
		clock := noon
		now = &clock
		app = newRaceApp(repo, raceConstants, func() time.Time { return clock })
		app.SetProcessedUser(userID, "着席の利用者", "", false, false, false)
		in = func(min int) {
			t.Helper()
			require.NoError(t, app.In(ctx, &utils.InOption{
				IsSeatIDSet: true, SeatID: seatID,
				MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: min},
			}))
			require.Len(t, seatsOfUser(t, repo, userID), 1)
		}
		return app, repo, now, in
	}
	recent := func(t *testing.T, app raceApp) time.Duration {
		t.Helper()
		duration, err := app.GetRecentUserSittingTimeForSeat(ctx, userID, seatID, false)
		require.NoError(t, err)
		return duration
	}

	t.Run("自動退室の直後に、時計の遅れた Bot で同じ席へ再入室する", func(t *testing.T) {
		app, repo, now, in := setup(t)
		in(10)
		exitedAt := noon.Add(11 * time.Minute)
		require.NoError(t, autoExit(repo, func() time.Time { return exitedAt }))
		*now = exitedAt.Add(-time.Second)
		assert.Equal(t, 11*time.Minute-time.Second, recent(t, app), "現在より後の退室は、現在までを数える")
		in(60)
		assert.Equal(t, 11*time.Minute-time.Second, recent(t, app), "現在より後の再入室は、まだ数えない")
		user, err := repo.ReadUser(ctx, nil, userID)
		require.NoError(t, err)
		require.True(t, user.LastEntered.Equal(user.LastExited))

		*now = noon.Add(12 * time.Minute)
		assert.Equal(t, 12*time.Minute, recent(t, app))
		require.NoError(t, app.ShowSeatInfo(ctx, &utils.SeatOption{ShowDetails: true}))
		messages := app.chat.Messages()
		assert.Contains(t, messages[len(messages)-1], "12分")
	})

	t.Run("同じ時刻に何度も出入りした席でも、着席制限を判定する", func(t *testing.T) {
		app, _, now, in := setup(t)
		in(120)
		*now = noon.Add(30 * time.Minute)
		for range 2 {
			require.NoError(t, app.Out(ctx))
			in(120)
		}

		*now = noon.Add(62 * time.Minute)
		assert.Equal(t, 62*time.Minute, recent(t, app))
		limited, err := app.CheckIfUserSittingTooMuchForSeat(ctx, userID, seatID, false)
		require.NoError(t, err)
		assert.True(t, limited)
	})

	t.Run("現在より後に記録された退室で、着席制限が早く掛からない", func(t *testing.T) {
		app, repo, now, in := setup(t)
		in(raceConstants.RecentThresholdMin)
		exitedAt := noon.Add(time.Duration(raceConstants.RecentThresholdMin+1) * time.Minute)
		require.NoError(t, autoExit(repo, func() time.Time { return exitedAt }))

		for _, tt := range []struct {
			at   time.Time
			want bool
		}{{exitedAt.Add(-time.Minute), false}, {exitedAt, true}} {
			*now = tt.at
			limited, err := app.CheckIfUserSittingTooMuchForSeat(ctx, userID, seatID, false)
			require.NoError(t, err)
			assert.Equal(t, tt.want, limited, "時刻 %v", tt.at)
		}
	})

	t.Run("入室と同じ時刻に退室した席", func(t *testing.T) {
		app, _, now, in := setup(t)
		in(60)
		*now = noon.Add(10 * time.Minute)
		require.NoError(t, app.Out(ctx))
		*now = noon.Add(20 * time.Minute)
		in(60)
		require.NoError(t, app.Out(ctx))

		*now = noon.Add(30 * time.Minute)
		assert.Equal(t, 10*time.Minute, recent(t, app))
	})

	t.Run("期間の始まりちょうどに退室して再入室し、いまも座っている", func(t *testing.T) {
		app, _, now, in := setup(t)
		in(300)
		boundary := noon.Add(10 * time.Minute)
		*now = boundary
		require.NoError(t, app.Out(ctx))
		in(300)

		*now = boundary.Add(recentRange)
		assert.Equal(t, recentRange, recent(t, app))
	})

	t.Run("期間の始まりちょうどに入室して退室し、いまは座っていない", func(t *testing.T) {
		app, _, now, in := setup(t)
		in(60)
		require.NoError(t, app.Out(ctx))

		*now = noon.Add(recentRange)
		assert.Zero(t, recent(t, app))
	})

	t.Run("期間の始まりちょうどに再入室し、その後に退室した", func(t *testing.T) {
		app, _, now, in := setup(t)
		in(60)
		boundary := noon.Add(10 * time.Minute)
		*now = boundary
		require.NoError(t, app.Out(ctx))
		in(60)
		*now = boundary.Add(15 * time.Minute)
		require.NoError(t, app.Out(ctx))

		*now = boundary.Add(recentRange)
		assert.Equal(t, 15*time.Minute, recent(t, app))
	})

	t.Run("退室のない2回目の入室は、不整合として検出する", func(t *testing.T) {
		app, repo, now, in := setup(t)
		in(60)
		require.NoError(t, repo.CreateUserActivityDoc(ctx, nil, repository.UserActivityDoc{
			UserID: userID, ActivityType: repository.EnterRoomActivity, SeatID: seatID, TakenAt: noon,
		}))

		*now = noon.Add(10 * time.Minute)
		_, err := app.GetRecentUserSittingTimeForSeat(ctx, userID, seatID, false)
		require.ErrorIs(t, err, utils.ErrEnterExitNotAlternating)
	})
}
