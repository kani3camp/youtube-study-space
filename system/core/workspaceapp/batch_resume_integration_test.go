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
	"app.modules/core/utils"
	"app.modules/internal/integrationtest"
)

const (
	expiringBreakUserID   = "UCsyntheticResumeExpired1"
	expiringBreakUserName = "休憩ユーザー"
	// expiringBreakWorkSec は、休憩前の作業時間（秒）。
	expiringBreakWorkSec = 20 * 60
)

// prepareExpiringBreakSeat は、20分の作業の後に休憩している利用者だけがいる状態を作り、保存された座席を返す。
func prepareExpiringBreakSeat(t *testing.T, until, breakUntil time.Time, isMemberRoom bool) (*repository.FirestoreControllerImplements, repository.SeatDoc) {
	t.Helper()
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	breakStartedAt := until.Add(-10 * time.Minute)
	seat := repository.SeatDoc{
		SeatID: 1, UserID: expiringBreakUserID, SessionID: "synthetic-resume-expired", UserDisplayName: expiringBreakUserName, WorkName: "読書",
		State: repository.BreakState, EnteredAt: breakStartedAt.Add(-expiringBreakWorkSec * time.Second), Until: until,
		CurrentStateStartedAt: breakStartedAt, CurrentStateUntil: breakUntil, CurrentSegmentStartedAt: breakStartedAt,
		CumulativeWorkSec: expiringBreakWorkSec, DailyCumulativeWorkSec: expiringBreakWorkSec,
	}
	require.NoError(t, repo.CreateUser(ctx, nil, seat.UserID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: seat.EnteredAt}))
	createSeat(t, repo, seat, isMemberRoom)
	require.NoError(t, repo.CreateWorkSegmentDoc(ctx, nil, repository.WorkSegmentDoc{
		UserID: seat.UserID, SeatID: seat.SeatID, IsMemberSeat: isMemberRoom, SessionID: seat.SessionID, WorkName: seat.WorkName, SegmentType: repository.WorkState,
		StartedAt: seat.EnteredAt, EndedAt: breakStartedAt, DurationSec: expiringBreakWorkSec,
	}))
	snapshot, err := repo.ReadSeat(ctx, nil, seat.SeatID, isMemberRoom)
	require.NoError(t, err)
	return repo, snapshot
}

// requireSeatLeftToAutoExit は、座席・作業区間・行動ログのどれも変更されていないことを確認する。
func requireSeatLeftToAutoExit(t *testing.T, repo *repository.FirestoreControllerImplements, snapshot repository.SeatDoc) {
	t.Helper()
	seats := seatsOfUser(t, repo, snapshot.UserID)
	require.Len(t, seats, 1)
	assert.True(t, snapshot.Equal(seats[0]), "退室予定に達した席が変更されている: %+v", seats[0])
	assert.Equal(t, 1, countDocsOfUser(t, repo, repository.WorkSegments, snapshot.UserID), "作業区間が追加されている")
	assert.Zero(t, countDocsOfUser(t, repo, repository.UserActivities, snapshot.UserID), "行動ログが追加されている")
}

// requireResumedAt は、resumedAt から作業を始めた席になっていることを確認する。
func requireResumedAt(t *testing.T, repo *repository.FirestoreControllerImplements, resumedAt time.Time) {
	t.Helper()
	seats := seatsOfUser(t, repo, expiringBreakUserID)
	require.Len(t, seats, 1)
	assert.Equal(t, repository.WorkState, seats[0].State)
	assert.True(t, seats[0].CurrentStateStartedAt.Equal(resumedAt), "復帰した時刻: %v", seats[0].CurrentStateStartedAt)
}

// requireExitedByNextBatch は、now の定時処理で退室し、合計の作業時間が wantWorkSec になることを確認する。
func requireExitedByNextBatch(t *testing.T, repo *repository.FirestoreControllerImplements, now time.Time, isMemberRoom bool, wantWorkSec int) {
	t.Helper()
	ctx := context.Background()
	app := newRaceApp(repo, raceConstants, func() time.Time { return now })
	require.NoError(t, app.OrganizeDB(ctx, isMemberRoom))
	assert.Empty(t, app.alerts.Alerts())
	assert.Empty(t, seatsOfUser(t, repo, expiringBreakUserID))
	user, err := repo.ReadUser(ctx, nil, expiringBreakUserID)
	require.NoError(t, err)
	assert.True(t, user.LastExited.Equal(now))
	assert.Equal(t, wantWorkSec, user.TotalStudySec, "復帰しなければ、休憩前の作業時間だけが加算される")
	assert.Equal(t, wantWorkSec, user.DailyTotalStudySec)
}

// 自動退室予定（Until）に達した休憩席は自動復帰させず、次の自動退室で退室させる。
// 復帰させると、Until から次の自動退室までの時間が作業時間に余分に加算される。
func TestOrganizeDBResumeLeavesExpiredSeatToAutoExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	until := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	ctx := context.Background()

	for _, isMemberRoom := range []bool{false, true} {
		for _, tt := range []struct {
			name       string
			breakUntil time.Duration // 以下、いずれも Until からの差
			autoExitAt time.Duration // 復帰の直前に行う自動退室の時刻
			listAt     time.Duration // 復帰の候補を選ぶ時刻
			startAt    time.Duration // 復帰のトランザクションを始める時刻
			readAt     time.Duration // トランザクション内の席の読み取りが終わる時刻
			wantResume bool
		}{
			{"退室予定の1秒前は復帰する", -10 * time.Second, -5 * time.Second, -5 * time.Second, -5 * time.Second, -time.Second, true},
			{"退室予定と同時刻は復帰しない", -10 * time.Second, 0, 0, 0, 0, false},
			{"休憩の終了予定が退室予定と同じで、自動退室の直後に退室予定を過ぎた", 0, 0, time.Second, time.Second, time.Second, false},
			{"候補を選んだ後、復帰の処理が退室予定より遅れた", -10 * time.Second, -5 * time.Second, -5 * time.Second, time.Second, time.Second, false},
			{"席の読み取りを待つ間に退室予定と同時刻になった", -10 * time.Second, -5 * time.Second, -5 * time.Second, -time.Second, 0, false},
			{"席の読み取りを待つ間に退室予定を過ぎた", -10 * time.Second, -5 * time.Second, -5 * time.Second, -time.Second, time.Second, false},
		} {
			t.Run(fmt.Sprintf("メンバー席=%v/%s", isMemberRoom, tt.name), func(t *testing.T) {
				repo, snapshot := prepareExpiringBreakSeat(t, until, until.Add(tt.breakUntil), isMemberRoom)

				now := until.Add(tt.autoExitAt)
				hooked := &hookedRepository{FirestoreControllerImplements: repo}
				app := newRaceApp(hooked, raceConstants, func() time.Time { return now })
				require.NoError(t, app.OrganizeDBAutoExit(ctx, isMemberRoom))
				require.Len(t, seatsOfUser(t, repo, snapshot.UserID), 1, "自動退室は退室予定を過ぎてから行う")

				now = until.Add(tt.listAt)
				hooked.beforeAttempt = func(int) { now = until.Add(tt.startAt) }
				hooked.afterSeatRead = func() { now = until.Add(tt.readAt) }
				require.NoError(t, app.OrganizeDBResume(ctx, isMemberRoom))
				app.PostOrganizeReplies(ctx)
				require.True(t, now.Equal(until.Add(tt.readAt)), "復帰のトランザクションで席を読んでいない")
				assert.Empty(t, app.alerts.Alerts())

				exitAt := until.Add(time.Minute)
				wantWorkSec := expiringBreakWorkSec
				if tt.wantResume {
					requireResumedAt(t, repo, now)
					assert.Len(t, app.chat.Messages(), 1)
					wantWorkSec += int(exitAt.Sub(now).Seconds())
				} else {
					requireSeatLeftToAutoExit(t, repo, snapshot)
					assert.Empty(t, app.chat.Messages(), "復帰しなかった利用者に投稿しない")
				}
				requireExitedByNextBatch(t, repo, exitAt, isMemberRoom, wantWorkSec)
			})
		}
	}
}

// !resume も、自動退室予定（Until）に達した席では作業を再開させず、次の自動退室で退室させる。
// 期限は、現在席の検索が終わった後の時刻で判定する。
func TestResumeCommandLeavesExpiredSeatToAutoExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	until := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	ctx := context.Background()

	for isMemberRoom, wantCommand := range map[bool]string{false: "!in", true: "/in"} {
		wantRejection := "@休憩ユーザー さん、自動退室の時刻を過ぎたため再開できません🙏 続ける場合は、自動退室のあとに「" + wantCommand + "」で入り直してください"
		for _, tt := range []struct {
			name       string
			startAt    time.Duration // コマンドを受け付けた時刻（Until からの差）
			readAt     time.Duration // 現在席の検索が終わる時刻（Until からの差）
			wantResume bool
		}{
			{"退室予定の1秒前は再開する", -time.Second, -time.Second, true},
			{"退室予定と同時刻は再開しない", 0, 0, false},
			{"退室予定を過ぎたら再開しない", time.Second, time.Second, false},
			{"現在席の検索を待つ間に退室予定を過ぎた", -time.Second, time.Second, false},
		} {
			t.Run(fmt.Sprintf("メンバー席=%v/%s", isMemberRoom, tt.name), func(t *testing.T) {
				repo, snapshot := prepareExpiringBreakSeat(t, until, until, isMemberRoom)

				now := until.Add(tt.startAt)
				hooked := &hookedRepository{FirestoreControllerImplements: repo, afterSeatFound: func() { now = until.Add(tt.readAt) }}
				app := newRaceApp(hooked, raceConstants, func() time.Time { return now })
				app.SetProcessedUser(snapshot.UserID, snapshot.UserDisplayName, "", false, false, isMemberRoom)
				require.NoError(t, app.Resume(ctx, &utils.WorkNameOption{IsWorkNameSet: true, WorkName: "再開後の作業"}))

				exitAt := until.Add(time.Minute)
				wantWorkSec := expiringBreakWorkSec
				require.Len(t, app.chat.Messages(), 1)
				if tt.wantResume {
					requireResumedAt(t, repo, now)
					assert.Contains(t, app.chat.Messages()[0], "作業を再開します")
					wantWorkSec += int(exitAt.Sub(now).Seconds())
				} else {
					requireSeatLeftToAutoExit(t, repo, snapshot)
					assert.Equal(t, wantRejection, app.chat.Messages()[0])
				}
				requireExitedByNextBatch(t, repo, exitAt, isMemberRoom, wantWorkSec)
			})
		}
	}
}
