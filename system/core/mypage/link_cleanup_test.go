package mypage

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type linkCleanupFunc func(context.Context) (*LinkCleanupCounts, error)

func (f linkCleanupFunc) Run(ctx context.Context) (*LinkCleanupCounts, error) { return f(ctx) }

func TestLastUseCountsOnlyRecordedUseSinceRecordingBegan(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	recent := since.Add(20 * 24 * time.Hour)
	require.Equal(t, recent, lastUse(WebAccount{LastUsedAt: recent}, since))
	require.Equal(t, since, lastUse(WebAccount{LastUsedAt: since.Add(-time.Hour)}, since))
	// Googleでの確認・同意・公開メタデータの取得の時刻は、使った時刻の代わりにしない。
	require.Equal(t, since, lastUse(WebAccount{ChannelVerifiedAt: recent, PrivacyConsentedAt: recent, CreatedAt: recent, UpdatedAt: recent, MetadataFetchedAt: recent}, since))
}

// 記録の間隔・消去の期限・ジョブの間隔のどれかを変えて、28日と30日の余裕を失わないようにする。
func TestUnusedLinkTimingKeepsMarginOnBothSides(t *testing.T) {
	const day = 24 * time.Hour
	require.GreaterOrEqual(t, UnusedLinkAge-linkUseInterval-linkTimingMargin, 28*day)
	require.LessOrEqual(t, UnusedLinkAge+2*linkCleanupInterval+linkTimingMargin, 30*day)
	require.Greater(t, linkTimingMargin, MetadataCleanupBudget)
	require.GreaterOrEqual(t, UnusedLinkAge-linkUseRequiredAge, 21*day)
	require.Less(t, linkSweepDelay, linkCleanupInterval, "Firebaseの利用者の消去は、次の実行でやり直せる")
}

func TestHTTPRecordsUseAtMostOncePerInterval(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
		want int
	}{
		{"used recently", linkUseInterval - time.Second, 0},
		{"used an interval ago", linkUseInterval, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, _, _ := boundaryFixture()
			s.account.LastUsedAt = h.Auth.Now().Add(-tc.age)
			require.Equal(t, http.StatusOK, boundaryRequest(h, "GET", "/api/mypage", "").Code)
			require.Equal(t, http.StatusOK, boundaryRequest(h, "GET", "/api/mypage?view=current", "").Code)
			require.Equal(t, tc.want, s.uses)
		})
	}
}

func TestHTTPUseIsNotRecordedBeforeAuthorization(t *testing.T) {
	for _, setup := range []func(*boundaryStore, *boundaryVerifier){
		func(_ *boundaryStore, v *boundaryVerifier) { v.tokenErr = errors.New("synthetic") },
		func(s *boundaryStore, _ *boundaryVerifier) { s.account.LinkGeneration = "" },
		func(s *boundaryStore, _ *boundaryVerifier) { s.account.TermsVersion = "old" },
	} {
		h, s, v, _ := boundaryFixture()
		s.account.LastUsedAt = time.Time{}
		setup(s, v)
		require.NotEqual(t, http.StatusOK, boundaryRequest(h, "GET", "/api/mypage", "").Code)
		require.Zero(t, s.uses)
	}
}

// 使ったことを記録できないまま期限の近い人に成功を返すと、使った直後に消え得る。
func TestHTTPUseRecordingFailureStopsOnlyLostAuthorizationOrNearExpiry(t *testing.T) {
	failure := errors.New("private firestore detail")
	for _, tc := range []struct {
		name   string
		age    time.Duration
		err    error
		status int
		reads  int
	}{
		{"dependency failure, expiry is far", linkUseRequiredAge - time.Second, failure, http.StatusOK, 1},
		{"dependency failure, expiry is near", linkUseRequiredAge, failure, http.StatusServiceUnavailable, 0},
		{"dependency failure, one second before expiry", UnusedLinkAge - time.Second, apiError("TEMPORARY_UNAVAILABLE"), http.StatusServiceUnavailable, 0},
		{"dependency failure, never recorded", 0, failure, http.StatusServiceUnavailable, 0},
		{"unlinked meanwhile", linkUseInterval, apiError("WEB_ACCOUNT_REQUIRED"), http.StatusConflict, 0},
		{"relinked meanwhile", linkUseInterval, apiError("AUTH_REQUIRED"), http.StatusUnauthorized, 0},
		{"restricted meanwhile", linkUseInterval, &accessGateError{cause: apiError("SERVICE_ACCESS_RESTRICTED")}, http.StatusForbidden, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, _, reads := boundaryFixture()
			s.account.LastUsedAt = time.Time{}
			if tc.age > 0 {
				s.account.LastUsedAt = h.Auth.Now().Add(-tc.age)
			}
			s.useErr = tc.err
			w := boundaryRequest(h, "GET", "/api/mypage", "")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, tc.reads, *reads)
			require.NotContains(t, w.Body.String(), "private")
		})
	}
}

func TestCleanupRunsLinksEvenWhenMetadataFailsAndNeverHidesLinkFailure(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	empty := func(context.Context, time.Time, *MetadataCleanupCursor, int) (MetadataCleanupPage, error) {
		return MetadataCleanupPage{}, nil
	}
	broken := func(context.Context, time.Time, *MetadataCleanupCursor, int) (MetadataCleanupPage, error) {
		return MetadataCleanupPage{}, errors.New("synthetic")
	}
	for _, tc := range []struct {
		name      string
		scan      func(context.Context, time.Time, *MetadataCleanupCursor, int) (MetadataCleanupPage, error)
		linkErr   error
		succeeded bool
		stage     string
	}{
		{"both succeed", empty, nil, true, "complete"},
		{"links fail", empty, errLinkRemoval, false, "backlog"},
		{"metadata fails", broken, nil, false, "scan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var recorded MetadataCleanupObservation
			counts := LinkCleanupCounts{Scanned: 3, Removed: 1}
			if tc.linkErr != nil {
				counts.Failed = 1
			}
			job := MetadataCleanupJob{
				Store: cleanupStoreFake{scan: tc.scan}, Now: func() time.Time { return now }, BatchSize: 1, MaxPages: 1,
				Links: linkCleanupFunc(func(ctx context.Context) (*LinkCleanupCounts, error) {
					_, bounded := ctx.Deadline()
					require.True(t, bounded)
					return &counts, tc.linkErr
				}),
				Recorder: cleanupRecorderFunc(func(_ context.Context, o MetadataCleanupObservation) error { recorded = o; return nil }),
			}
			observation, err := job.Run(context.Background())
			require.Equal(t, tc.succeeded, err == nil)
			require.Equal(t, tc.succeeded, observation.Succeeded)
			require.Equal(t, tc.stage, observation.Stage)
			require.Equal(t, &counts, recorded.Links)
			require.True(t, validMetadataCleanupMonitoringObservation(recorded))
			require.Equal(t, !tc.succeeded, EvaluateMetadataCleanupHealth(&recorded, now, now).Alert)
		})
	}
	// 件数を返せない失敗は、公開メタデータの失敗と重なっても、有効でない実行と区別できる。
	for _, scan := range []func(context.Context, time.Time, *MetadataCleanupCursor, int) (MetadataCleanupPage, error){empty, broken} {
		stopped := MetadataCleanupJob{
			Store: cleanupStoreFake{scan: scan}, Now: func() time.Time { return now }, BatchSize: 1, MaxPages: 1,
			Links:    linkCleanupFunc(func(context.Context) (*LinkCleanupCounts, error) { return nil, errLinkRemoval }),
			Recorder: cleanupRecorderFunc(func(context.Context, MetadataCleanupObservation) error { return nil }),
		}
		observation, err := stopped.Run(context.Background())
		require.ErrorIs(t, err, errLinkRemoval)
		require.Equal(t, &LinkCleanupCounts{Incomplete: true}, observation.Links)
		require.True(t, validMetadataCleanupMonitoringObservation(observation))
	}
	disabled := MetadataCleanupJob{
		Store: cleanupStoreFake{scan: empty}, Now: func() time.Time { return now }, BatchSize: 1, MaxPages: 1,
		Links:    linkCleanupFunc(func(context.Context) (*LinkCleanupCounts, error) { return nil, nil }),
		Recorder: cleanupRecorderFunc(func(context.Context, MetadataCleanupObservation) error { return nil }),
	}
	observation, err := disabled.Run(context.Background())
	require.NoError(t, err)
	require.Nil(t, observation.Links, "有効でない実行は、0件の消去と区別できる")
	for _, links := range []LinkCleanupCounts{{Failed: 1}, {Incomplete: true}} {
		invalid := cleanupCompleteObservation(now)
		invalid.Links = &links
		require.False(t, validMetadataCleanupMonitoringObservation(invalid), "失敗した連携が残る実行を成功として保存しない")
	}
}
