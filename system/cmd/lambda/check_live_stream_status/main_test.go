package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/api/option"

	"app.modules/core/guardians"
	"app.modules/internal/awsruntime"
)

type fakeLiveStreamChecker struct {
	checkDeadline  time.Time
	reportDeadline time.Time
	reports        int
	closed         bool
}

func (c *fakeLiveStreamChecker) Check(ctx context.Context) guardians.CheckResult {
	c.checkDeadline, _ = ctx.Deadline()
	return guardians.CheckResult{}
}

func (c *fakeLiveStreamChecker) Report(ctx context.Context, _ guardians.CheckResult) {
	c.reportDeadline, _ = ctx.Deadline()
	c.reports++
}

func (c *fakeLiveStreamChecker) CloseFirestoreClient() {
	c.closed = true
}

func TestCheckLiveStreamFirestoreInitFailureReturnsOK(t *testing.T) {
	restore := stubCheckLiveStreamDeps(t, errors.New("cred"), nil, nil)
	defer restore()

	resp, err := CheckLiveStream(context.Background())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if resp.Result != awsruntime.OK {
		t.Fatalf("expected ok result, got %#v", resp)
	}
}

func TestCheckLiveStreamCheckerInitFailureReturnsOK(t *testing.T) {
	restore := stubCheckLiveStreamDeps(t, nil, errors.New("init failed"), nil)
	defer restore()

	resp, err := CheckLiveStream(context.Background())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if resp.Result != awsruntime.OK {
		t.Fatalf("expected ok result, got %#v", resp)
	}
}

// 確認が時間切れになっても知らせられるよう、確認より長い期限で通知する。
func TestCheckLiveStreamReportsWithRemainingGracePeriod(t *testing.T) {
	checker := &fakeLiveStreamChecker{}
	restore := stubCheckLiveStreamDeps(t, nil, nil, checker)
	defer restore()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	resp, err := CheckLiveStream(ctx)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if resp.Result != awsruntime.OK {
		t.Fatalf("expected ok result, got %#v", resp)
	}
	if checker.reports != 1 {
		t.Fatalf("expected one report, got %d", checker.reports)
	}
	if got := checker.reportDeadline.Sub(checker.checkDeadline); got != awsruntime.DefaultGraceSeconds*time.Second {
		t.Fatalf("expected the report to have the grace period left, got %v", got)
	}
	if !checker.closed {
		t.Fatal("expected CloseFirestoreClient to be called")
	}
}

func stubCheckLiveStreamDeps(
	t *testing.T,
	firestoreErr error,
	newAppErr error,
	app liveStreamChecker,
) func() {
	t.Helper()
	origF := firestoreClientOptionCheck
	origN := newLiveStreamChecker

	firestoreClientOptionCheck = func() (option.ClientOption, error) {
		return option.WithoutAuthentication(), firestoreErr
	}
	newLiveStreamChecker = func(ctx context.Context, clientOption option.ClientOption) (liveStreamChecker, error) {
		if newAppErr != nil {
			return nil, newAppErr
		}
		return app, nil
	}

	return func() {
		firestoreClientOptionCheck = origF
		newLiveStreamChecker = origN
	}
}
