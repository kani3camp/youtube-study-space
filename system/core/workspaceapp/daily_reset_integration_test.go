//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

var errResetInterrupted = errors.New("synthetic reset interruption")

// interruptedResetRepository は、日次リセットを count 人目まで進めたところで失敗させる。
type interruptedResetRepository struct {
	*repository.FirestoreControllerImplements
	remaining int
}

func (r *interruptedResetRepository) ResetDailyTotalStudyTime(ctx context.Context, ref *firestore.DocumentRef, now time.Time) (bool, error) {
	if r.remaining == 0 {
		return false, errResetInterrupted
	}
	r.remaining--
	//nolint:wrapcheck // 本番と同じエラーをそのまま返す。
	return r.FirestoreControllerImplements.ResetDailyTotalStudyTime(ctx, ref, now)
}

// 日次リセットが遅れたり、途中で失敗して後から再実行されたりしても、0時より後の作業時間は消えない。
func TestDailyResetKeepsWorkSinceMidnight(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	midnight := time.Date(2026, 10, 24, 0, 0, 0, 0, timeutil.JapanLocation())
	const yesterdaySec = 5 * 60 * 60

	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, raceConstants)
	require.NoError(t, err)
	// absent の2人は今日は来ていない。night は日をまたいで座り、リセットの前に退室する。
	for _, id := range []string{"UCsyntheticAbsent00000001", "UCsyntheticAbsent00000002", "UCsyntheticNight000000001"} {
		require.NoError(t, repo.CreateUser(ctx, nil, id, repository.UserDoc{
			TotalStudySec: yesterdaySec, DailyTotalStudySec: yesterdaySec,
			LastEntered: midnight.Add(-10 * time.Hour), LastExited: midnight.Add(-5 * time.Hour),
		}))
	}
	enteredAt := midnight.Add(-time.Hour)
	createSeat(t, repo, repository.SeatDoc{
		SeatID: 1, UserID: "UCsyntheticNight000000001", SessionID: "synthetic-night", State: repository.WorkState,
		EnteredAt: enteredAt, CurrentStateStartedAt: enteredAt, CurrentSegmentStartedAt: enteredAt,
		Until: midnight.Add(time.Hour), CurrentStateUntil: midnight.Add(time.Hour),
	}, false)

	now := midnight.Add(30 * time.Minute)
	constants := raceConstants
	constants.LastResetDailyTotalStudySec = midnight.Add(-24 * time.Hour)
	newApp := func(repo repository.Repository) *WorkspaceApp {
		app := newRaceApp(repo, constants, func() time.Time { return now })
		app.alertOwnerBot = moderatorbot.DummyMessageBot{}
		return app.WorkspaceApp
	}
	dailySec := func(userID string) int {
		user, err := repo.ReadUser(ctx, nil, userID)
		require.NoError(t, err)
		return user.DailyTotalStudySec
	}

	// 1人だけ戻したところで失敗する。
	_, err = newApp(&interruptedResetRepository{FirestoreControllerImplements: repo, remaining: 1}).ResetDailyTotalStudyTime(ctx)
	require.ErrorIs(t, err, errResetInterrupted)

	night := newApp(repo)
	night.SetProcessedUser("UCsyntheticNight000000001", "夜の利用者", "", false, false, false)
	require.NoError(t, night.Out(ctx))
	require.Equal(t, 30*60, dailySec("UCsyntheticNight000000001"))

	// 朝に再実行する。
	now = midnight.Add(9 * time.Hour)
	count, err := newApp(repo).ResetDailyTotalStudyTime(ctx)
	require.NoError(t, err)

	assert.Equal(t, 1, count, "前の日の分が残っていた人だけを数える")
	assert.Equal(t, 30*60, dailySec("UCsyntheticNight000000001"))
	assert.Zero(t, dailySec("UCsyntheticAbsent00000001"))
	assert.Zero(t, dailySec("UCsyntheticAbsent00000002"))
	saved, err := repo.ReadSystemConstantsConfig(ctx, nil)
	require.NoError(t, err)
	assert.True(t, saved.LastResetDailyTotalStudySec.Equal(now))
}
