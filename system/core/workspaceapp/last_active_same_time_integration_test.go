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

// 入室と退室の記録が同じ時刻の利用者は、実際の席の有無で連続を判定する。
// 席を移動してそのまま座っている人は連続中で、退室した人は休み中になる。
func TestStreakOfUserWithSameEnteredAndExitedTime(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	const userID = "UCsyntheticSameTime000001"
	day1 := time.Date(2026, 10, 19, 12, 0, 0, 0, timeutil.JapanLocation())
	day3 := day1.AddDate(0, 0, 2)
	in := func(seatID int, isMemberSeat bool) *utils.InOption {
		return &utils.InOption{
			IsSeatIDSet: true, SeatID: seatID, IsMemberSeat: isMemberSeat,
			MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "作業"},
		}
	}

	setup := func(t *testing.T) (raceApp, *repository.FirestoreControllerImplements, *time.Time) {
		t.Helper()
		integrationtest.ResetFirestore(t)
		require.NoError(t, i18n.LoadLocaleFolderFS())
		repo := integrationtest.NewFirestoreController(t)
		_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(context.Background(), raceConstants)
		require.NoError(t, err)
		require.NoError(t, repo.CreateUser(context.Background(), nil, userID, repository.UserDoc{}))
		now := day1
		app := newRaceApp(repo, raceConstants, func() time.Time { return now })
		app.SetProcessedUser(userID, "同時刻の利用者", "", false, false, true)
		return app, repo, &now
	}
	readUser := func(t *testing.T, repo *repository.FirestoreControllerImplements) repository.UserDoc {
		t.Helper()
		user, err := repo.ReadUser(context.Background(), nil, userID)
		require.NoError(t, err)
		return user
	}
	lastReply := func(app raceApp) string {
		messages := app.chat.Messages()
		return messages[len(messages)-1]
	}

	for _, tt := range []struct {
		name         string
		isMemberSeat bool
	}{{"一般席", false}, {"メンバー席", true}} {
		t.Run("移動の後、翌々日まで座っている/"+tt.name, func(t *testing.T) {
			ctx := context.Background()
			app, repo, now := setup(t)
			require.NoError(t, app.In(ctx, in(1, tt.isMemberSeat)))
			*now = day1.Add(time.Hour)
			require.NoError(t, app.In(ctx, in(2, tt.isMemberSeat)))
			user := readUser(t, repo)
			require.True(t, user.LastEntered.Equal(user.LastExited))

			*now = day3
			require.NoError(t, app.UpdateUserRP(ctx, userID, *now))
			require.NoError(t, app.ShowUserInfo(ctx, &utils.InfoOption{}))

			assert.True(t, readUser(t, repo).IsContinuousActive)
			assert.Contains(t, lastReply(app), "連続3日目")
		})
	}

	t.Run("同じ時刻に入室して退室し、翌々日まで来ていない", func(t *testing.T) {
		ctx := context.Background()
		app, repo, now := setup(t)
		require.NoError(t, app.In(ctx, in(1, false)))
		require.NoError(t, app.Out(ctx))
		user := readUser(t, repo)
		require.True(t, user.LastEntered.Equal(user.LastExited))

		*now = day3
		require.NoError(t, app.ShowUserInfo(ctx, &utils.InfoOption{}))
		assert.Contains(t, lastReply(app), "連続日数：なし")
		require.NoError(t, app.UpdateUserRP(ctx, userID, *now))

		user = readUser(t, repo)
		assert.False(t, user.IsContinuousActive)
		assert.True(t, user.CurrentActivityStateStarted.Equal(day1))
	})

	t.Run("同じ時刻に入室して退室し、日次処理の前の翌々日にまた入室する", func(t *testing.T) {
		ctx := context.Background()
		app, repo, now := setup(t)
		require.NoError(t, app.In(ctx, in(1, false)))
		require.NoError(t, app.Out(ctx))

		*now = day3
		require.NoError(t, app.In(ctx, in(1, false)))

		user := readUser(t, repo)
		assert.True(t, user.IsContinuousActive)
		assert.True(t, user.CurrentActivityStateStarted.Equal(day3), "休んだ日をまたいで数えない")
	})
}
