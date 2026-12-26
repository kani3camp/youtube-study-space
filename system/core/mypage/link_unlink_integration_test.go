//go:build integration

package mypage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/serviceaccess"
)

func newUnlinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	f := newLinkFixture(t)
	f.handler.Links = &AccountUnlinker{Store: f.store, Links: f.remover}
	return f
}

func TestUnlinkStopsLoginAtOnceAndKeepsWorkHistory(t *testing.T) {
	f := newUnlinkFixture(t)
	for _, uid := range []string{linkTarget, linkOther} {
		seedWork(t, f.store.Client, uid, f.now)
	}
	otherClaims := f.signIn(t, linkOther)
	oldClaims := f.signIn(t, linkTarget)
	lifetime := f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime
	expectSeconds(t, lifetime, 600)
	before := dumpDatabase(t, f.store.Client)
	require.Contains(t, before, "web-accounts/"+linkTarget)

	f.requireStatus(t, unlinkPath, http.StatusNoContent)
	require.False(t, f.exists(t, "web-accounts", linkTarget))
	require.Equal(t, []string{linkTarget}, f.users.deleted)
	requireOnlyLinkChanged(t, before, dumpDatabase(t, f.store.Client), linkTarget)

	// 同じブラウザーでも、ほかの端末に残ったログインでも、もう見られない。
	f.requireStatus(t, "/api/mypage", http.StatusConflict)
	f.requireStatus(t, "/api/auth/session/complete", http.StatusConflict)
	f.requireStatus(t, unlinkPath, http.StatusConflict)
	f.useClaims(linkOther, otherClaims)
	f.requireStatus(t, "/api/mypage", http.StatusOK)

	// 直後に再ログインでき、同じ履歴が見える。前のログインでは、見ることも解除もできない。
	f.signIn(t, linkTarget)
	require.Equal(t, lifetime, f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime)
	f.useClaims(linkTarget, oldClaims)
	f.requireStatus(t, "/api/mypage", http.StatusUnauthorized)
	f.requireStatus(t, unlinkPath, http.StatusUnauthorized)
	require.True(t, f.exists(t, "web-accounts", linkTarget))
	require.Len(t, f.users.deleted, 1)

	// 後始末のジョブも、再ログインした人には触れない。
	f.now = f.now.Add(linkSweepDelay)
	_, err := f.remover.Run(context.Background())
	require.NoError(t, err)
	require.True(t, f.exists(t, "web-accounts", linkTarget))
	require.Len(t, f.users.deleted, 1)
}

// 席に座っている本人が解除し、途中で失敗してやり直しても、席・履歴・ほかの人は更新時刻まで変わらない。
// newMonthFixture は、月の記録のAPIを、本番と同じ読み取りで用意する。
// 月の記録はFirestoreの読み取り時刻と同じ月だけを返すため、試験の時計を実時刻に合わせる。
func newMonthFixture(t *testing.T) *linkFixture {
	t.Helper()
	f := newUnlinkFixture(t)
	f.now = time.Now().UTC()
	f.handler.Months = newMonthlyHistory(&FirestoreSnapshotReader{Client: f.store.Client}, nil)
	return f
}

func (f *linkFixture) month(t *testing.T) (int, MonthResponse) {
	t.Helper()
	result := generationRequest(f.handler, monthPath, "synthetic-id")
	var month MonthResponse
	if result.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &month))
	} else {
		require.NotContains(t, result.Body.String(), "synthetic")
	}
	return result.Code, month
}

func TestUnlinkStopsOldLoginFromReadingMonth(t *testing.T) {
	f := newMonthFixture(t)
	start := monthOf(f.now)
	_, err := f.store.Client.Collection(repository.USERS).Doc(linkTarget).Set(context.Background(), map[string]any{"total-study-sec": int64(1)})
	require.NoError(t, err)
	_, err = f.store.Client.Collection(repository.WorkSegments).Doc("synthetic-month").Set(context.Background(), repository.WorkSegmentDoc{
		UserID: linkTarget, SessionID: "synthetic-session", SegmentType: repository.WorkState, WorkName: "synthetic work", StartedAt: start, EndedAt: start.Add(time.Second), DurationSec: 1,
	})
	require.NoError(t, err)
	oldClaims := f.signIn(t, linkTarget)
	code, before := f.month(t)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, before.Days)
	require.Len(t, before.Days[0].Segments, 1)
	require.Equal(t, "synthetic work", *before.Days[0].Segments[0].WorkName)
	require.EqualValues(t, 1, before.Days[0].Segments[0].DurationSec)

	f.requireStatus(t, unlinkPath, http.StatusNoContent)
	code, _ = f.month(t)
	require.Equal(t, http.StatusConflict, code)

	// 入り直すと同じ記録が見え、解除する前のログインでは見えないまま。
	f.signIn(t, linkTarget)
	code, after := f.month(t)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, after.Days)
	require.Equal(t, before.Days[0], after.Days[0])
	f.useClaims(linkTarget, oldClaims)
	code, _ = f.month(t)
	require.Equal(t, http.StatusUnauthorized, code)
}

func TestMonthReadBeforeUnlinkIsNotReturnedAfterIt(t *testing.T) {
	for _, relink := range []bool{false, true} {
		t.Run(fmt.Sprintf("relink=%t", relink), func(t *testing.T) {
			f := newMonthFixture(t)
			oldClaims := f.signIn(t, linkTarget)
			reader, read := f.handler.Months.Reader, false
			f.handler.Months.Reader = monthReaderFunc(func(ctx context.Context, uid string, start, end time.Time) (WorkSnapshot, error) {
				snapshot, err := reader.ReadMonth(ctx, uid, start, end)
				// 記録を読み終えてから返すまでの間に、別の端末で解除（と再連携）が済む。
				f.requireStatus(t, unlinkPath, http.StatusNoContent)
				if relink {
					f.signIn(t, linkTarget)
					f.useClaims(linkTarget, oldClaims)
				}
				read = true
				return snapshot, err
			})
			code, _ := f.month(t)
			require.True(t, read)
			require.Equal(t, map[bool]int{false: http.StatusConflict, true: http.StatusUnauthorized}[relink], code)
		})
	}
}

func TestUnlinkStopsLoginEvenWhenUserDeletionFails(t *testing.T) {
	f := newUnlinkFixture(t)
	for _, uid := range []string{linkTarget, linkOther} {
		seedWork(t, f.store.Client, uid, f.now)
		sitDown(t, f.store.Client, uid)
	}
	f.signIn(t, linkTarget)
	before := dumpDatabase(t, f.store.Client)
	unchanged := func() {
		t.Helper()
		requireOnlyLinkChanged(t, maps.Clone(before), dumpDatabase(t, f.store.Client), linkTarget)
	}
	f.users.before = func(string) error { return errors.New("private identity detail") }
	f.requireStatus(t, unlinkPath, http.StatusNoContent)
	unchanged()
	f.requireStatus(t, "/api/mypage", http.StatusConflict)
	require.Empty(t, f.users.deleted)

	// 消去が遅れて届き得る間は再ログインを待たせ、その後は受け付ける。
	id, ref := createVerifiedLink(t, f, linkTarget)
	_, err := f.service.Confirm(context.Background(), id, ref)
	require.Equal(t, "TEMPORARY_UNAVAILABLE", errorCode(err))
	_, err = f.store.Client.Collection("oauth-transactions").Doc(id).Delete(context.Background())
	require.NoError(t, err)

	f.users.before = nil
	f.now = f.now.Add(linkSweepDelay)
	counts, err := f.remover.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Swept: 1}, counts)
	require.Equal(t, []string{linkTarget}, f.users.deleted)
	require.False(t, f.exists(t, linkRemovals, linkTarget))
	unchanged()
}

func TestUnlinkFinishesAfterBrowserLeaves(t *testing.T) {
	f := newUnlinkFixture(t)
	claims := f.signIn(t, linkTarget)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deletionContext := make(chan error, 1)
	f.remover.Users = userDeleterFunc(func(ctx context.Context, _ string) error {
		cancel()
		deletionContext <- ctx.Err()
		return nil
	})
	binding := LoginBinding{UID: linkTarget, LinkGeneration: claims[myPageLinkGenerationClaim].(string)}
	require.NoError(t, (&AccountUnlinker{Store: f.store, Links: f.remover}).Unlink(ctx, binding, "absent"))
	require.NoError(t, <-deletionContext)
	doc, err := f.store.Client.Collection(linkRemovals).Doc(linkTarget).Get(context.Background())
	require.NoError(t, err)
	var removal linkRemoval
	require.NoError(t, doc.DataTo(&removal))
	require.Empty(t, removal.Claim, "後始末まで進み、再ログインを待たせない")
}

type userDeleterFunc func(context.Context, string) error

func (f userDeleterFunc) DeleteUser(ctx context.Context, uid string) error { return f(ctx, uid) }

func TestUnlinkRechecksRestrictionAndMaintenanceInTransaction(t *testing.T) {
	for _, deletion := range []bool{false, true} {
		f := newUnlinkFixture(t)
		claims := f.signIn(t, linkTarget)
		binding := LoginBinding{UID: linkTarget, LinkGeneration: claims[myPageLinkGenerationClaim].(string)}
		// 入口で許可を確かめた後に制限された場合。
		activateRestriction(t, f.store, linkTarget, deletion, f.now)
		before := dumpDatabase(t, f.store.Client)
		err := (&AccountUnlinker{Store: f.store, Links: f.remover}).Unlink(context.Background(), binding, "absent")
		want := "SERVICE_ACCESS_RESTRICTED"
		if deletion {
			want = "DATA_DELETION_IN_PROGRESS"
		}
		require.Equal(t, want, errorCode(err))
		f.requireStatus(t, unlinkPath, http.StatusForbidden)
		require.Equal(t, before, dumpDatabase(t, f.store.Client))
		require.Empty(t, f.users.deleted)
	}

	f := newUnlinkFixture(t)
	f.signIn(t, linkTarget)
	f.store.MaintenanceEnabled = true
	// メンテナンスの状態を読めないときは、通常運転と推測しない。
	f.requireStatus(t, unlinkPath, http.StatusServiceUnavailable)
	require.True(t, f.exists(t, "web-accounts", linkTarget))
}

func TestUnlinkAllowsPersonWithOlderConsent(t *testing.T) {
	f := newUnlinkFixture(t)
	f.signIn(t, linkTarget)
	_, err := f.store.Client.Collection("web-accounts").Doc(linkTarget).Update(context.Background(), []firestore.Update{{Path: "privacyPolicyVersion", Value: "older"}})
	require.NoError(t, err)
	f.requireStatus(t, "/api/mypage", http.StatusForbidden)
	f.requireStatus(t, unlinkPath, http.StatusNoContent)
	require.False(t, f.exists(t, "web-accounts", linkTarget))
}

// 解除の前にチャンネルを確かめていたログインと重なっても、必ず解除が残る。
func TestUnlinkWinsOverLoginVerifiedBeforeIt(t *testing.T) {
	f := newUnlinkFixture(t)
	ctx := context.Background()
	unlinker := &AccountUnlinker{Store: f.store, Links: f.remover}
	for range 20 {
		claims := f.signIn(t, linkTarget)
		binding := LoginBinding{UID: linkTarget, LinkGeneration: claims[myPageLinkGenerationClaim].(string)}
		id, ref := createVerifiedLink(t, f, linkTarget)
		var wg sync.WaitGroup
		var unlinkErr, loginErr error
		wg.Go(func() { unlinkErr = unlinker.Unlink(ctx, binding, "absent") })
		wg.Go(func() { _, loginErr = f.service.Confirm(ctx, id, ref) })
		wg.Wait()
		require.NoError(t, unlinkErr)
		require.False(t, f.exists(t, "web-accounts", linkTarget))
		if loginErr != nil {
			require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(loginErr))
		}
		_, err := f.store.Client.Collection("oauth-transactions").Doc(id).Delete(ctx)
		require.NoError(t, err)
	}
}

// 連携がない時に確かめたログインも、別の端末での連携と解除をまたいで確定できない。
func TestUnlinkRejectsFirstLoginVerifiedBeforeIt(t *testing.T) {
	f := newUnlinkFixture(t)
	ctx := context.Background()
	id, ref := createVerifiedLink(t, f, linkTarget)
	f.now = f.now.Add(time.Second)
	f.signIn(t, linkTarget)
	f.now = f.now.Add(time.Second)
	f.requireStatus(t, unlinkPath, http.StatusNoContent)

	f.now = f.now.Add(time.Second)
	token, err := f.service.Confirm(ctx, id, ref)
	require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(err))
	require.Empty(t, token)
	require.False(t, f.exists(t, "web-accounts", linkTarget))
	require.True(t, f.exists(t, linkRemovals, linkTarget))

	// 解除の後に確かめ直せば、ログインできる。
	f.signIn(t, linkTarget)
	require.True(t, f.exists(t, "web-accounts", linkTarget))
	require.False(t, f.exists(t, linkRemovals, linkTarget))
}

func TestConcurrentUnlinkRequestsDeleteOnce(t *testing.T) {
	f := newUnlinkFixture(t)
	claims := f.signIn(t, linkTarget)
	binding := LoginBinding{UID: linkTarget, LinkGeneration: claims[myPageLinkGenerationClaim].(string)}
	var mu sync.Mutex
	calls := 0
	f.users.before = func(string) error { mu.Lock(); defer mu.Unlock(); calls++; return nil }
	results := make([]error, 4)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			results[i] = (&AccountUnlinker{Store: f.store, Links: f.remover}).Unlink(context.Background(), binding, "absent")
		})
	}
	wg.Wait()
	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
		} else {
			require.Equal(t, "WEB_ACCOUNT_REQUIRED", errorCode(err))
		}
	}
	require.Equal(t, 1, succeeded)
	require.Equal(t, 1, calls)
}

// 解除した人が制限を逃れられないこと。制限の記録は連携とは別に残る。
func TestUnlinkThenRestrictionStillBlocksLogin(t *testing.T) {
	f := newUnlinkFixture(t)
	ctx := context.Background()
	f.signIn(t, linkTarget)
	f.requireStatus(t, unlinkPath, http.StatusNoContent)
	activateRestriction(t, f.store, linkTarget, false, f.now)
	id, ref := createVerifiedLink(t, f, linkTarget)
	_, err := f.service.Confirm(ctx, id, ref)
	require.Equal(t, "SERVICE_ACCESS_RESTRICTED", errorCode(err))
	access, err := (&serviceaccess.FirestoreStore{Client: f.store.Client}).Read(ctx, linkTarget)
	require.NoError(t, err)
	require.ErrorIs(t, access.Allowed(), serviceaccess.ErrRestricted)
	_, err = f.store.Client.Collection("web-accounts").Doc(linkTarget).Get(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
}
