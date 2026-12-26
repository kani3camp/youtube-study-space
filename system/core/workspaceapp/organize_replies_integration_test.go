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

const (
	organizeExitUserID   = "UCsyntheticOrganizeExit1"
	organizeResumeUserID = "UCsyntheticOrganizeResum"
)

// prepareOrganizeSeats は、now に自動退室する席と、休憩から作業に戻る席を1つずつ作る。どちらも30分前に始めている。
func prepareOrganizeSeats(t *testing.T, now time.Time, isMemberRoom bool) *repository.FirestoreControllerImplements {
	t.Helper()
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	startedAt, expired := now.Add(-30*time.Minute), now.Add(-time.Second)
	exiting := repository.SeatDoc{
		SeatID: 1, UserID: organizeExitUserID, SessionID: "synthetic-organize-exit", UserDisplayName: "退室ユーザー", State: repository.WorkState,
		EnteredAt: startedAt, CurrentStateStartedAt: startedAt, CurrentSegmentStartedAt: startedAt, CurrentStateUntil: expired, Until: expired,
	}
	resuming := exiting
	resuming.SeatID, resuming.UserID, resuming.SessionID, resuming.UserDisplayName = 2, organizeResumeUserID, "synthetic-organize-resume", "再開ユーザー"
	resuming.State, resuming.Until = repository.BreakState, now.Add(time.Hour)
	for _, seat := range []repository.SeatDoc{exiting, resuming} {
		require.NoError(t, repo.CreateUser(t.Context(), nil, seat.UserID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: startedAt}))
		createSeat(t, repo, seat, isMemberRoom)
	}
	return repo
}

// requireSeatsOrganizedOnceAt は、退室と再開が now に1回ずつ記録されていることを確かめる。
func requireSeatsOrganizedOnceAt(t *testing.T, repo *repository.FirestoreControllerImplements, now time.Time) {
	t.Helper()
	assert.Empty(t, seatsOfUser(t, repo, organizeExitUserID))
	user, err := repo.ReadUser(t.Context(), nil, organizeExitUserID)
	require.NoError(t, err)
	assert.True(t, user.LastExited.Equal(now), "退室時刻: %v", user.LastExited)
	assert.Equal(t, 30*60, user.TotalStudySec, "作業時間は1回だけ加算される")

	resumed := seatsOfUser(t, repo, organizeResumeUserID)
	require.Len(t, resumed, 1)
	assert.Equal(t, repository.WorkState, resumed[0].State)
	assert.True(t, resumed[0].CurrentStateStartedAt.Equal(now), "再開時刻: %v", resumed[0].CurrentStateStartedAt)

	for _, userID := range []string{organizeExitUserID, organizeResumeUserID} {
		assert.Equal(t, 1, countDocsOfUser(t, repo, repository.WorkSegments, userID), "作業区間")
		assert.Equal(t, 1, countDocsOfUser(t, repo, repository.UserActivities, userID), "行動ログ")
	}
}

// 席を確定した後、案内を投稿する前に処理が消えても、失うのは案内だけで、席と作業の記録は正しい。
// 次の分の整理は、確定済みの席を記録し直さず、失った案内も投稿しない。
func TestOrganizeDBKeepsRecordsWhenStoppedBeforeReplies(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	for _, isMemberRoom := range []bool{false, true} {
		t.Run(fmt.Sprintf("メンバー席=%v", isMemberRoom), func(t *testing.T) {
			repo := prepareOrganizeSeats(t, now, isMemberRoom)
			stopped := newRaceApp(repo, raceConstants, func() time.Time { return now })
			require.NoError(t, stopped.OrganizeDB(t.Context(), isMemberRoom))
			assert.Empty(t, stopped.chat.Messages(), "席の確定の合間に投稿しない")
			requireSeatsOrganizedOnceAt(t, repo, now)

			next := newRaceApp(repo, raceConstants, func() time.Time { return now.Add(time.Minute) })
			require.NoError(t, next.OrganizeDB(t.Context(), isMemberRoom))
			next.PostOrganizeReplies(t.Context())

			assert.Empty(t, next.chat.Messages())
			requireSeatsOrganizedOnceAt(t, repo, now)
		})
	}
}

// 同じ分に2つの実行が重なり、同じ候補を読んだ後に片方が先に確定しても、記録も案内も1回だけになる。
func TestOrganizeDBOverlappingRunsAnnounceOnce(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	for _, operation := range []struct {
		name string
		run  func(ctx context.Context, app *WorkspaceApp) error
	}{
		{"自動退室", func(ctx context.Context, app *WorkspaceApp) error { return app.OrganizeDBAutoExit(ctx, false) }},
		{"作業再開", func(ctx context.Context, app *WorkspaceApp) error { return app.OrganizeDBResume(ctx, false) }},
	} {
		t.Run(operation.name, func(t *testing.T) {
			repo := prepareOrganizeSeats(t, now, false)
			faster := newRaceApp(repo, raceConstants, nowFunc)
			overlapped := false
			slower := newRaceApp(&hookedRepository{FirestoreControllerImplements: repo, beforeAttempt: func(int) {
				if !overlapped {
					overlapped = true
					assert.NoError(t, faster.OrganizeDB(t.Context(), false))
				}
			}}, raceConstants, nowFunc)

			require.NoError(t, operation.run(t.Context(), slower.WorkspaceApp))
			require.True(t, overlapped, "候補を読んだ後に、もう片方の実行が割り込んでいない")
			slower.PostOrganizeReplies(t.Context())
			faster.PostOrganizeReplies(t.Context())

			assert.Empty(t, slower.chat.Messages(), "先に確定された席の案内を投稿している")
			messages := faster.chat.Messages()
			require.Len(t, messages, 2)
			assert.Contains(t, messages[0], "退室ユーザー")
			assert.Contains(t, messages[1], "再開ユーザー")
			requireSeatsOrganizedOnceAt(t, repo, now)
		})
	}
}
