package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/internal/awsruntime"
)

func TestOrganizeDatabaseFailuresDoNotLogPrivateDependencyDetails(t *testing.T) {
	const channelID = "PRIVATE_CHANNEL_ID_546"
	const content = "PRIVATE_WORK_CONTENT_966"
	const credential = "PRIVATE_CREDENTIAL_756"
	cause := errors.New("synthetic dependency sentinel")
	privateErr := fmt.Errorf("channel=%s content=%s credential=%s: %w", channelID, content, credential, cause)
	for _, tc := range []struct {
		name      string
		stage     string
		wantClass string
	}{
		{name: "firestore option", stage: "option", wantClass: "firestore_option_failed"},
		{name: "workspace init", stage: "init", wantClass: "workspace_init_failed"},
		{name: "organize failure", stage: "room", wantClass: "organize_failed"},
		{name: "organize timeout", stage: "timeout", wantClass: "deadline_exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previousLogger) })

			var optionErr, initErr error
			if tc.stage == "option" {
				optionErr = privateErr
			}
			if tc.stage == "init" {
				initErr = privateErr
			}
			app := &mockOrganizeDatabaseApp{organizeDBFunc: func(_ context.Context, isMemberRoom bool) error {
				if !isMemberRoom {
					return nil
				}
				if tc.stage == "timeout" {
					return fmt.Errorf("channel=%s credential=%s: %w", channelID, credential, context.DeadlineExceeded)
				}
				return privateErr
			}}
			restore := stubOrganizeDatabaseDeps(t, app, optionErr, initErr)
			t.Cleanup(restore)

			resp, err := OrganizeDatabase(context.Background())
			if err != nil || resp.Result != awsruntime.OK {
				t.Fatalf("handler response changed: response=%#v err=%v", resp, err)
			}
			if tc.stage == "room" {
				if len(app.messageToOwnerCalls) != 1 || !strings.Contains(app.messageToOwnerCalls[0], content) {
					t.Fatalf("existing owner delivery changed: %#v", app.messageToOwnerCalls)
				}
			} else if len(app.messageToOwnerCalls) != 0 {
				t.Fatalf("unexpected owner delivery: %#v", app.messageToOwnerCalls)
			}
			if !strings.Contains(logs.String(), `"error_class":"`+tc.wantClass+`"`) {
				t.Fatalf("missing safe failure class: %s", logs.String())
			}
			for _, private := range []string{channelID, content, credential} {
				if strings.Contains(logs.String(), private) {
					t.Fatalf("process log exposed dependency payload: %s", logs.String())
				}
			}
		})
	}
}

type mockOrganizeDatabaseApp struct {
	organizeDBFunc      func(ctx context.Context, isMemberRoom bool) error
	cleanUpFunc         func(ctx context.Context, isMemberRoom bool) error
	sendFunc            func(ctx context.Context)
	steps               []string
	messageToOwnerCalls []string
	closed              bool
	logsReplyFailures   bool
}

func (m *mockOrganizeDatabaseApp) LogReplyFailures() { m.logsReplyFailures = true }

func (m *mockOrganizeDatabaseApp) OrganizeDB(ctx context.Context, isMemberRoom bool) error {
	m.recordStep("seats", isMemberRoom)
	return m.organizeDBFunc(ctx, isMemberRoom)
}

func (m *mockOrganizeDatabaseApp) PostOrganizeReplies(context.Context) {
	m.steps = append(m.steps, "replies")
}

func (m *mockOrganizeDatabaseApp) OrganizeDBDeleteExpiredSeatLimits(ctx context.Context, isMemberRoom bool) error {
	m.recordStep("cleanup", isMemberRoom)
	if m.cleanUpFunc == nil {
		return nil
	}
	return m.cleanUpFunc(ctx, isMemberRoom)
}

func (m *mockOrganizeDatabaseApp) recordStep(operation string, isMemberRoom bool) {
	room := "general"
	if isMemberRoom {
		room = "member"
	}
	m.steps = append(m.steps, operation+":"+room)
}

func (m *mockOrganizeDatabaseApp) MessageToOwnerWithError(ctx context.Context, message string, err error) {
	m.steps = append(m.steps, "notify")
	m.messageToOwnerCalls = append(m.messageToOwnerCalls, message+": "+err.Error())
	if m.sendFunc != nil {
		m.sendFunc(ctx)
	}
}

func (m *mockOrganizeDatabaseApp) CloseFirestoreClient() {
	m.closed = true
}

// 両方のルームの自動退室・作業再開を終えてから、案内の投稿、掃除の順に行い、片方のルームの失敗でもう片方を止めない。
// オーナーへの直接の通知は最後に送る。どの失敗でも、ERROR ログはルームごとに1件までで、Lambda の再実行を招くエラーは返さない。
func TestOrganizeDatabaseRunsSeatsOfBothRoomsBeforeRepliesAndCleanUp(t *testing.T) {
	failure := errors.New("synthetic failure")
	// waitForTimeout は、時間切れまで待って Firestore と同じ gRPC のエラーを返す。
	waitForTimeout := func(ctx context.Context) error {
		<-ctx.Done()
		return status.Error(codes.DeadlineExceeded, "synthetic timeout")
	}
	type roomFunc func(ctx context.Context, isMemberRoom bool) error
	succeed := func(context.Context, bool) error { return nil }
	failIn := func(target bool) roomFunc {
		return func(_ context.Context, isMemberRoom bool) error {
			if isMemberRoom == target {
				return failure
			}
			return nil
		}
	}
	timeOutIn := func(target bool) roomFunc {
		return func(ctx context.Context, isMemberRoom bool) error {
			if isMemberRoom == target {
				return waitForTimeout(ctx)
			}
			return nil
		}
	}

	for _, tt := range []struct {
		name          string
		seats         roomFunc
		cleanUp       roomFunc
		wantSteps     []string
		wantErrorLogs int
	}{
		{"成功", succeed, succeed, []string{"seats:member", "seats:general", "replies", "cleanup:member", "cleanup:general"}, 0},
		{"メンバー席の失敗", failIn(true), succeed, []string{"seats:member", "seats:general", "replies", "cleanup:general", "notify"}, 1},
		{"一般席の失敗", failIn(false), succeed, []string{"seats:member", "seats:general", "replies", "cleanup:member", "notify"}, 1},
		{"両方の失敗", func(context.Context, bool) error { return failure }, succeed, []string{"seats:member", "seats:general", "replies", "notify", "notify"}, 2},
		{"メンバー側の掃除の失敗", succeed, failIn(true), []string{"seats:member", "seats:general", "replies", "cleanup:member", "cleanup:general", "notify"}, 1},
		{"メンバー席の時間切れ", timeOutIn(true), succeed, []string{"seats:member", "replies"}, 1},
		{"メンバー席の通信だけの時間切れ", func(_ context.Context, isMemberRoom bool) error {
			if isMemberRoom {
				return context.DeadlineExceeded
			}
			return nil
		}, succeed, []string{"seats:member", "seats:general", "replies", "cleanup:general"}, 1},
		{"一般席の時間切れ", timeOutIn(false), succeed, []string{"seats:member", "seats:general", "replies"}, 1},
		{"メンバー席の失敗の後の、一般席の時間切れ", func(ctx context.Context, isMemberRoom bool) error {
			if isMemberRoom {
				return failure
			}
			return waitForTimeout(ctx)
		}, succeed, []string{"seats:member", "seats:general", "replies", "notify"}, 2},
		{"メンバー側の掃除の時間切れ", succeed, timeOutIn(true), []string{"seats:member", "seats:general", "replies", "cleanup:member"}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previousLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previousLogger) })
			app := &mockOrganizeDatabaseApp{organizeDBFunc: tt.seats, cleanUpFunc: tt.cleanUp}
			t.Cleanup(stubOrganizeDatabaseDeps(t, app, nil, nil))
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			resp, err := OrganizeDatabase(ctx)

			require.NoError(t, err)
			assert.Equal(t, awsruntime.OK, resp.Result)
			assert.Equal(t, tt.wantSteps, app.steps)
			assert.Equal(t, tt.wantErrorLogs, strings.Count(logs.String(), `"level":"ERROR"`), logs.String())
			assert.True(t, app.closed)
		})
	}
}

// Discord の応答がなくても、席の処理と掃除を先に終え、通知は1件ずつ期限で打ち切る。
func TestOrganizeDatabaseSlowOwnerMessageDoesNotDelayRooms(t *testing.T) {
	previousTimeout := ownerMessageTimeout
	ownerMessageTimeout = 10 * time.Millisecond
	t.Cleanup(func() { ownerMessageTimeout = previousTimeout })
	synthetic := errors.New("synthetic failure")
	app := &mockOrganizeDatabaseApp{
		organizeDBFunc: func(_ context.Context, isMemberRoom bool) error {
			if isMemberRoom {
				return synthetic
			}
			return nil
		},
		cleanUpFunc: func(context.Context, bool) error { return synthetic },
		sendFunc: func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Error("通知に期限がない")
			}
		},
	}
	t.Cleanup(stubOrganizeDatabaseDeps(t, app, nil, nil))

	_, err := OrganizeDatabase(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"seats:member", "seats:general", "replies", "cleanup:general", "notify", "notify"}, app.steps)
}

func TestOrganizeDatabaseLogsInitializationFailureAndReturnsOK(t *testing.T) {
	initErr := errors.New("credential failed")
	restore := stubOrganizeDatabaseDeps(t, nil, initErr, nil)
	defer restore()

	resp, err := OrganizeDatabase(context.Background())
	if err != nil {
		t.Fatalf("expected nil error after logging init failure, got %v", err)
	}
	if resp.Result != awsruntime.OK {
		t.Fatalf("expected ok result, got %#v", resp)
	}
}

func TestOrganizeDatabaseLogsWorkspaceAppInitializationFailureAndReturnsOK(t *testing.T) {
	initErr := errors.New("workspace init failed")
	restore := stubOrganizeDatabaseDeps(t, nil, nil, initErr)
	defer restore()

	resp, err := OrganizeDatabase(context.Background())
	if err != nil {
		t.Fatalf("expected nil error after logging workspace init failure, got %v", err)
	}
	if resp.Result != awsruntime.OK {
		t.Fatalf("expected ok result, got %#v", resp)
	}
}

// 失敗の数を次の実行へ持ち越せないため、返信の失敗は席の処理を始める前から ERROR ログだけで知らせる。
func TestOrganizeDatabaseLogsReplyFailuresFromTheStart(t *testing.T) {
	app := &mockOrganizeDatabaseApp{}
	app.organizeDBFunc = func(context.Context, bool) error {
		if !app.logsReplyFailures {
			t.Error("OrganizeDB ran before LogReplyFailures")
		}
		return nil
	}
	defer stubOrganizeDatabaseDeps(t, app, nil, nil)()

	if _, err := OrganizeDatabase(context.Background()); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}

// cleanUpRunTime は、期限切れの着席制限を掃除する回の開始時刻。
var cleanUpRunTime = time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC)

// 掃除は毎時0分台に始まった回だけ行い、席の処理と案内は毎回行う。0分台の起動が抜けても、次の1時間後の回で行う。
func TestOrganizeDatabaseCleansUpSeatLimitsHourly(t *testing.T) {
	app := &mockOrganizeDatabaseApp{organizeDBFunc: func(context.Context, bool) error { return nil }}
	t.Cleanup(stubOrganizeDatabaseDeps(t, app, nil, nil))
	everyRun := []string{"seats:member", "seats:general", "replies"}

	var cleanUpMinutes []int
	for minute := 1; minute <= 180; minute++ { // 3:00 の起動が抜け、3:01 から 6:00 まで毎分起動する
		startedAt := cleanUpRunTime.Add(time.Duration(minute)*time.Minute + 59*time.Second)
		// 0分台に始まった回は、席の処理の間に1分台になっても掃除する。
		currentTime = func() time.Time { return startedAt }
		app.organizeDBFunc = func(context.Context, bool) error {
			currentTime = func() time.Time { return startedAt.Add(time.Minute) }
			return nil
		}
		app.steps = nil

		_, err := OrganizeDatabase(context.Background())

		require.NoError(t, err)
		require.GreaterOrEqual(t, len(app.steps), len(everyRun))
		require.Equal(t, everyRun, app.steps[:len(everyRun)])
		if cleanUp := app.steps[len(everyRun):]; len(cleanUp) > 0 {
			require.Equal(t, []string{"cleanup:member", "cleanup:general"}, cleanUp)
			cleanUpMinutes = append(cleanUpMinutes, minute)
		}
	}
	assert.Equal(t, []int{60, 120, 180}, cleanUpMinutes)
}

func stubOrganizeDatabaseDeps(t *testing.T, app organizeDatabaseApp, clientOptErr error, newAppErr error) func() {
	t.Helper()

	originalFirestoreClientOption := firestoreClientOption
	originalNewWorkspaceApp := newWorkspaceApp
	originalCurrentTime := currentTime

	currentTime = func() time.Time { return cleanUpRunTime }
	firestoreClientOption = func() (option.ClientOption, error) {
		return option.WithoutAuthentication(), clientOptErr
	}
	newWorkspaceApp = func(ctx context.Context, clientOption option.ClientOption) (organizeDatabaseApp, error) {
		if newAppErr != nil {
			return nil, newAppErr
		}
		return app, nil
	}

	return func() {
		firestoreClientOption = originalFirestoreClientOption
		newWorkspaceApp = originalNewWorkspaceApp
		currentTime = originalCurrentTime
	}
}
