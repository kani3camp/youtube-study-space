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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

// resetHookRepository は、日次リセットの対象を列挙した後、その利用者を戻す直前に beforeReset を呼ぶ。
type resetHookRepository struct {
	*repository.FirestoreControllerImplements
	beforeReset func(userID string)
}

func (r *resetHookRepository) ResetDailyTotalStudyTime(ctx context.Context, ref *firestore.DocumentRef, now time.Time) (bool, error) {
	r.beforeReset(ref.ID)
	//nolint:wrapcheck // 本番と同じエラーをそのまま返す。
	return r.FirestoreControllerImplements.ResetDailyTotalStudyTime(ctx, ref, now)
}

const (
	resetNightUserID = "UCsyntheticNight000000001"
	resetYesterday   = 5 * 60 * 60 // 前の日に退室済みの作業時間（秒）
)

// newDailyResetFixture は、前の日に5時間作業し、23時からまた座っている利用者を1人作る。
func newDailyResetFixture(t *testing.T) (repo *repository.FirestoreControllerImplements, midnight time.Time) {
	t.Helper()
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo = integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	midnight = time.Date(2026, 10, 24, 0, 0, 0, 0, timeutil.JapanLocation())

	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, raceConstants)
	require.NoError(t, err)
	createYesterdayUser(t, repo, resetNightUserID, midnight)
	enteredAt := midnight.Add(-time.Hour)
	createSeat(t, repo, repository.SeatDoc{
		SeatID: 1, UserID: resetNightUserID, SessionID: "synthetic-night", State: repository.WorkState,
		EnteredAt: enteredAt, CurrentStateStartedAt: enteredAt, CurrentSegmentStartedAt: enteredAt,
		Until: midnight.Add(time.Hour), CurrentStateUntil: midnight.Add(time.Hour),
	}, false)
	return repo, midnight
}

func createYesterdayUser(t *testing.T, repo *repository.FirestoreControllerImplements, userID string, midnight time.Time) {
	t.Helper()
	require.NoError(t, repo.CreateUser(context.Background(), nil, userID, repository.UserDoc{
		TotalStudySec: resetYesterday, DailyTotalStudySec: resetYesterday,
		LastEntered: midnight.Add(-10 * time.Hour), LastExited: midnight.Add(-5 * time.Hour),
	}))
}

// newDailyResetApp は、前の日のリセットまで終わった状態のアプリを作る。
func newDailyResetApp(repo repository.Repository, now func() time.Time) *WorkspaceApp {
	constants := raceConstants
	constants.LastResetDailyTotalStudySec = now().Add(-24 * time.Hour)
	app := newRaceApp(repo, constants, now)
	app.alertOwnerBot = moderatorbot.DummyMessageBot{}
	app.SetProcessedUser(resetNightUserID, "夜の利用者", "", false, false, false)
	return app.WorkspaceApp
}

func storedDailySec(t *testing.T, repo *repository.FirestoreControllerImplements, userID string) int {
	t.Helper()
	user, err := repo.ReadUser(context.Background(), nil, userID)
	require.NoError(t, err)
	return user.DailyTotalStudySec
}

// 日次リセットが遅れたり、途中で失敗して後から再実行されたりしても、0時より後の作業時間は消えない。
func TestDailyResetKeepsWorkSinceMidnight(t *testing.T) {
	repo, midnight := newDailyResetFixture(t)
	ctx := context.Background()
	// この2人は、今日は来ていない。
	absentUserIDs := []string{"UCsyntheticAbsent00000001", "UCsyntheticAbsent00000002"}
	for _, id := range absentUserIDs {
		createYesterdayUser(t, repo, id, midnight)
	}
	now := midnight.Add(30 * time.Minute)
	nowFunc := func() time.Time { return now }

	// 1人だけ戻したところで失敗する。
	_, err := newDailyResetApp(&interruptedResetRepository{FirestoreControllerImplements: repo, remaining: 1}, nowFunc).ResetDailyTotalStudyTime(ctx)
	require.ErrorIs(t, err, errResetInterrupted)
	require.NoError(t, newDailyResetApp(repo, nowFunc).Out(ctx))
	require.Equal(t, 30*60, storedDailySec(t, repo, resetNightUserID))

	// 朝に再実行する。
	now = midnight.Add(9 * time.Hour)
	count, err := newDailyResetApp(repo, nowFunc).ResetDailyTotalStudyTime(ctx)
	require.NoError(t, err)

	assert.Equal(t, 1, count, "前の日の分が残っていた人だけを数える")
	assert.Equal(t, 30*60, storedDailySec(t, repo, resetNightUserID))
	for _, id := range absentUserIDs {
		assert.Zero(t, storedDailySec(t, repo, id))
	}
	saved, err := repo.ReadSystemConstantsConfig(ctx, nil)
	require.NoError(t, err)
	assert.True(t, saved.LastResetDailyTotalStudySec.Equal(now))
}

// 前回のリセットと「日」や「月」の数字が同じでも、別の日ならリセットする。
func TestDailyResetRunsOnSameDayNumberOfAnotherDate(t *testing.T) {
	for _, tt := range []struct {
		name          string
		years, months int
	}{
		{"1か月後", 0, 1},
		{"1年後", 1, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, midnight := newDailyResetFixture(t)
			now := midnight.Add(9 * time.Hour)
			app := newDailyResetApp(repo, func() time.Time { return now })
			app.Configs.Constants.LastResetDailyTotalStudySec = now.AddDate(-tt.years, -tt.months, 0)

			_, err := app.ResetDailyTotalStudyTime(context.Background())

			require.NoError(t, err)
			assert.Zero(t, storedDailySec(t, repo, resetNightUserID))
		})
	}
}

// 日次リセットと退室のどちらが先に確定しても、当日の作業時間は0時から退室までの30秒だけになる。
func TestDailyResetRacesWithExit(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*repository.FirestoreControllerImplements, func() time.Time) {
		t.Helper()
		repo, midnight := newDailyResetFixture(t)
		now := midnight.Add(30 * time.Second)
		return repo, func() time.Time { return now }
	}

	t.Run("対象として列挙された直後に退室が確定する", func(t *testing.T) {
		repo, now := setup(t)
		exits := 0
		resetRepo := &resetHookRepository{FirestoreControllerImplements: repo, beforeReset: func(userID string) {
			require.Equal(t, resetNightUserID, userID)
			exits++
			require.NoError(t, newDailyResetApp(repo, now).Out(ctx))
		}}

		count, err := newDailyResetApp(resetRepo, now).ResetDailyTotalStudyTime(ctx)

		require.NoError(t, err)
		require.Equal(t, 1, exits)
		assert.Zero(t, count)
		assert.Equal(t, 30, storedDailySec(t, repo, resetNightUserID))
	})

	t.Run("退室が利用者を読んだ後にリセットが先に確定する", func(t *testing.T) {
		repo, now := setup(t)
		attempts := 0
		exitRepo := &hookedRepository{FirestoreControllerImplements: repo}
		exitRepo.afterAttempt = func(err error) error {
			attempts++
			if err == nil && attempts == 1 {
				return status.Error(codes.Aborted, "synthetic lock contention")
			}
			return err
		}
		exitRepo.beforeAttempt = func(attempt int) {
			if attempt == 2 {
				count, err := newDailyResetApp(repo, now).ResetDailyTotalStudyTime(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, count)
			}
		}

		require.NoError(t, newDailyResetApp(exitRepo, now).Out(ctx))

		require.Equal(t, 2, attempts)
		assert.Equal(t, 30, storedDailySec(t, repo, resetNightUserID))
	})
}

// 前の日の分を引かずに書く版の自動退室が0時の後に確定しても、日次リセット・表示・次の退室は、
// その値を0時から退室までの長さに抑えて扱う。
func TestDailyResetAfterExitByVersionWithoutDayCheck(t *testing.T) {
	repo, midnight := newDailyResetFixture(t)
	ctx := context.Background()
	exitedAt := midnight.Add(30 * time.Second)
	require.NoError(t, repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if err := repo.DeleteSeat(ctx, tx, 1, false); err != nil {
			return err
		}
		if err := repo.UpdateUserLastExitedDate(tx, resetNightUserID, exitedAt); err != nil {
			return err
		}
		return repo.UpdateUserTotalTime(tx, resetNightUserID, resetYesterday+60*60+30, resetYesterday+30)
	}))
	now := midnight.Add(time.Minute)
	nowFunc := func() time.Time { return now }

	count, err := newDailyResetApp(repo, nowFunc).ResetDailyTotalStudyTime(ctx)

	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Equal(t, 30, storedDailySec(t, repo, resetNightUserID))
}
