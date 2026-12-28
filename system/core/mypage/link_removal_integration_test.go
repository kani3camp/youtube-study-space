//go:build integration

package mypage

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"firebase.google.com/go/v4/auth"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/serviceaccess"
	"app.modules/internal/integrationtest"
)

const (
	linkTarget = "UCsynthetic0000000000061"
	linkOther  = "UCsynthetic0000000000062"
)

// fakeUserDeleter は消した利用者を記録する。beforeは実際に消す直前の状態を試験から見るために使う。
type fakeUserDeleter struct {
	deleted []string
	before  func(string) error
}

func (f *fakeUserDeleter) DeleteUser(_ context.Context, uid string) error {
	if f.before != nil {
		if err := f.before(uid); err != nil {
			return err
		}
	}
	f.deleted = append(f.deleted, uid)
	return nil
}

type storedDocument struct {
	Data    map[string]any
	Updated time.Time
}

// dumpDatabase はデータベースの全コレクション・全文書を読む。対象を列挙しないので、
// 作業履歴の保存先が増えても、消去が触れたことに気づける。
func dumpDatabase(t *testing.T, client *firestore.Client) map[string]storedDocument {
	t.Helper()
	ctx := context.Background()
	dump := map[string]storedDocument{}
	collections := client.Collections(ctx)
	for {
		collection, err := collections.Next()
		if errors.Is(err, iterator.Done) {
			return dump
		}
		require.NoError(t, err)
		docs, err := collection.Documents(ctx).GetAll()
		require.NoError(t, err)
		for _, doc := range docs {
			dump[collection.ID+"/"+doc.Ref.ID] = storedDocument{doc.Data(), doc.UpdateTime}
		}
	}
}

// requireOnlyLinkChanged は、対象の人の連携と後始末の印のほかは、更新時刻まで同じであることを確かめる。
func requireOnlyLinkChanged(t *testing.T, before, after map[string]storedDocument, uids ...string) {
	t.Helper()
	for _, uid := range uids {
		for _, dump := range []map[string]storedDocument{before, after} {
			delete(dump, "web-accounts/"+uid)
			delete(dump, linkRemovals+"/"+uid)
		}
	}
	require.NotEmpty(t, before)
	require.Equal(t, before, after)
}

// seedWork は、作業に関わるコレクションと、連携のそばにある受付・制限・配信の文書を1人分ずつ作る。
func seedWork(t *testing.T, client *firestore.Client, uid string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	put := func(collection, id string, data map[string]any) {
		_, err := client.Collection(collection).Doc(id).Set(ctx, data)
		require.NoError(t, err)
	}
	put(repository.USERS, uid, map[string]any{"total-study-sec": int64(600), "daily-total-study-sec": int64(120), "is-continuous-active": true, "current-activity-state-started": now.Add(-72 * time.Hour), "last-exited": now.Add(-40 * 24 * time.Hour)})
	for _, collection := range []string{repository.WorkSegments, repository.WorkMonths, historyBudgets, repository.UserActivities, repository.OrderHistory, repository.SeatLimitsBlackList, repository.SeatLimitsWhiteList, repository.MemberSeatLimitsBlackList, repository.MemberSeatLimitsWhiteList} {
		put(collection, "synthetic-"+uid, map[string]any{"user-id": uid, "started-at": now.Add(-40 * 24 * time.Hour), "ended-at": now.Add(-40*24*time.Hour + time.Hour), "work-name": "synthetic work"})
	}
	for _, collection := range []string{repository.SEATS, repository.MemberSeats} {
		put(collection, "synthetic-"+uid, map[string]any{"user-id": "synthetic-visitor-" + uid, "work-name": "synthetic work"})
	}
	put(repository.LiveChatHistory, "synthetic-"+uid, map[string]any{"author-channel-id": uid})
	put("support-requests", digest(uid), map[string]any{"targetChannel": uid, "status": "received"})
	put("oauth-transactions", digest("oauth"+uid), map[string]any{"purpose": "support", "channel": map[string]any{"channelId": uid}})
	put(repository.CONFIG, "synthetic-"+uid, map[string]any{"value": "unchanged"})
}

// sitDown は、本人が一般席とメンバー席に座っている状態を作る。
func sitDown(t *testing.T, client *firestore.Client, uid string) {
	t.Helper()
	for _, collection := range []string{repository.SEATS, repository.MemberSeats} {
		_, err := client.Collection(collection).Doc("synthetic-"+uid).Update(context.Background(), []firestore.Update{{Path: "user-id", Value: uid}})
		require.NoError(t, err)
	}
}

type linkFixture struct {
	service *AuthService
	store   *FirestoreAuthStore
	remover *FirestoreLinkRemover
	users   *fakeUserDeleter
	sdk     *fakeFirebaseClient
	handler *HTTPHandler
	now     time.Time
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	service, store, _, _, now := authTestService(t)
	integrationtest.ResetFirestore(t)
	// 消去は有効化の文書の更新時刻からも数えるため、1年前に有効にした状態になるよう試験の時計を進めておく。
	now = now.Add(365 * 24 * time.Hour)
	f := &linkFixture{service: service, store: store, users: &fakeUserDeleter{}, sdk: &fakeFirebaseClient{}, now: now}
	clock := func() time.Time { return f.now }
	service.Now = clock
	boundary := &FirebaseBoundary{Client: f.sdk, ProjectID: "demo-youtube-study-space-ci", Now: clock}
	service.Minter = boundary
	f.handler = generationHandler(service, store, boundary)
	f.remover = &FirestoreLinkRemover{Client: store.Client, Users: f.users, Now: clock}
	f.enableCleanup(t, now.Add(-365*24*time.Hour))
	return f
}

// enableCleanup は、運営がすべてのAPIの記録の開始を確かめて、定期の消去を有効にした状態を作る。
// サーバーが文書に付けた更新時刻を返す。
func (f *linkFixture) enableCleanup(t *testing.T, recordedSince time.Time) time.Time {
	t.Helper()
	written, err := linkCleanupRef(f.store.Client).Set(context.Background(), map[string]any{"useRecordedSince": recordedSince})
	require.NoError(t, err)
	return written.UpdateTime
}

func (f *linkFixture) disableCleanup(t *testing.T) {
	t.Helper()
	_, err := linkCleanupRef(f.store.Client).Delete(context.Background())
	require.NoError(t, err)
}

// signIn は実際のログインと同じ経路で連携を作り、以後のリクエストの本人にする。
func (f *linkFixture) signIn(t *testing.T, uid string) map[string]any {
	t.Helper()
	confirmLink(t, f, uid)
	claims := f.sdk.mintedClaims
	f.useClaims(uid, claims)
	return claims
}

func confirmLink(t *testing.T, f *linkFixture, uid string) {
	t.Helper()
	id, ref := createVerifiedLink(t, f, uid)
	_, err := f.service.Confirm(context.Background(), id, ref)
	require.NoError(t, err)
	_, err = f.store.Client.Collection("oauth-transactions").Doc(id).Delete(context.Background())
	require.NoError(t, err)
}

func createVerifiedLink(t *testing.T, f *linkFixture, uid string) (string, string) {
	t.Helper()
	return verifySyntheticLink(t, f.service, f.store, uid, "Synthetic link")
}

func (f *linkFixture) useClaims(uid string, claims map[string]any) {
	const project = "demo-youtube-study-space-ci"
	f.sdk.token = &auth.Token{
		UID: uid, Subject: uid, Audience: project, Issuer: "https://securetoken.google.com/" + project,
		Expires: f.now.Add(time.Hour).Unix(), IssuedAt: f.now.Unix(), AuthTime: f.now.Unix(),
		Firebase: auth.FirebaseInfo{SignInProvider: "custom"}, Claims: claims,
	}
}

func (f *linkFixture) requireStatus(t *testing.T, path string, want int) Response {
	t.Helper()
	result := generationRequest(f.handler, path, "synthetic-id")
	require.Equal(t, want, result.Code, result.Body.String())
	var page Response
	if want == http.StatusOK {
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &page))
	}
	return page
}

func (f *linkFixture) exists(t *testing.T, collection, uid string) bool {
	t.Helper()
	_, err := f.store.Client.Collection(collection).Doc(uid).Get(context.Background())
	if status.Code(err) == codes.NotFound {
		return false
	}
	require.NoError(t, err)
	return true
}

func (f *linkFixture) account(t *testing.T, uid string) WebAccount {
	t.Helper()
	account, err := f.store.ReadAccount(context.Background(), uid)
	require.NoError(t, err)
	return account
}

func TestUnusedLinkExpiryKeepsWorkHistoryAndOtherPeople(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for _, uid := range []string{linkTarget, linkOther} {
		seedWork(t, f.store.Client, uid, f.now)
	}
	claims := f.signIn(t, linkTarget)
	lifetime := f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime
	expectSeconds(t, lifetime, 600)

	f.now = f.now.Add(UnusedLinkAge)
	f.signIn(t, linkOther)
	before := dumpDatabase(t, f.store.Client)
	require.Contains(t, before, "web-accounts/"+linkTarget)
	require.Contains(t, before, repository.WorkSegments+"/synthetic-"+linkTarget)

	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 2, Removed: 1}, counts)
	require.Equal(t, []string{linkTarget}, f.users.deleted)
	require.False(t, f.exists(t, "web-accounts", linkTarget))
	require.True(t, f.exists(t, "web-accounts", linkOther))
	requireOnlyLinkChanged(t, before, dumpDatabase(t, f.store.Client), linkTarget)

	// 消えた後も、再ログインした後も、前のログインは使えない。
	f.useClaims(linkTarget, claims)
	f.requireStatus(t, "/api/mypage", http.StatusConflict)
	f.signIn(t, linkTarget)
	require.Equal(t, lifetime, f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime)
	f.useClaims(linkTarget, claims)
	f.requireStatus(t, "/api/mypage", http.StatusUnauthorized)
	require.False(t, f.exists(t, linkRemovals, linkTarget), "再ログインしたら後始末の印を残さない")
}

func (f *linkFixture) putAccount(t *testing.T, uid string, account WebAccount) {
	t.Helper()
	_, err := f.store.Client.Collection("web-accounts").Doc(uid).Set(context.Background(), account)
	require.NoError(t, err)
	if account.MetadataFetchedAt.IsZero() {
		// 公開メタデータを消した後の文書と同じく、取得日時の項目がない状態にする。
		_, err = f.store.Client.Collection("web-accounts").Doc(uid).Update(context.Background(), []firestore.Update{{Path: "metadataFetchedAt", Value: firestore.Delete}})
		require.NoError(t, err)
	}
}

func TestUnusedLinkExpiryBoundary(t *testing.T) {
	f := newLinkFixture(t)
	const kept, expired = "UCsynthetic0000000000071", "UCsynthetic0000000000072"
	f.putAccount(t, kept, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge + time.Second)})
	f.putAccount(t, expired, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge)})
	counts, err := f.remover.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 2, Removed: 1}, counts)
	require.Equal(t, []string{expired}, f.users.deleted)
	require.True(t, f.exists(t, "web-accounts", kept))

	// 走査で対象に見えた後に使った人は、消す直前の読み直しで残す。
	outcome, err := f.remover.ExpireUnused(context.Background(), kept)
	require.NoError(t, err)
	require.Equal(t, linkChanged, outcome)
	require.True(t, f.exists(t, "web-accounts", kept))
}

// 使った時刻がまだない人は、有効にした時刻から数え始める。
// 公開メタデータの消去が先でも後でも、取得がいつでも、消える時刻は変わらない。
func TestPeopleWithoutUseTimeAreCountedFromActivation(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	activated := f.now
	f.enableCleanup(t, activated)
	uids := map[string]time.Duration{
		"UCsynthetic0000000000081": time.Hour, "UCsynthetic0000000000082": 10 * 24 * time.Hour,
		"UCsynthetic0000000000083": MetadataCleanupAge, "UCsynthetic0000000000084": 100 * 24 * time.Hour,
	}
	for uid, fetched := range uids {
		f.putAccount(t, uid, WebAccount{DisplayName: "synthetic", MetadataFetchedAt: activated.Add(-fetched), CreatedAt: activated.Add(-200 * 24 * time.Hour)})
	}
	_, err := f.store.Client.Collection("web-accounts").Doc(linkOther).Set(ctx, map[string]any{"createdAt": activated.Add(-200 * 24 * time.Hour)})
	require.NoError(t, err)
	var signals cleanupBufferWriter
	runner, err := NewFirestoreMetadataCleanupRunner(f.store.Client, "demo-youtube-study-space-ci", f.users, &JSONMetadataCleanupHealthRecorder{Writer: &signals}, func() time.Time { return f.now }, 10, 10)
	require.NoError(t, err)
	for _, at := range []time.Duration{0, linkCleanupInterval, 10 * 24 * time.Hour, 20 * 24 * time.Hour, UnusedLinkAge - time.Second} {
		f.now = activated.Add(at)
		observation, err := runner.Run(ctx)
		require.NoError(t, err)
		require.Equal(t, &LinkCleanupCounts{Scanned: 5}, observation.Links)
	}
	require.Empty(t, f.users.deleted)
	for uid := range uids {
		require.Zero(t, f.account(t, uid).LastUsedAt, "消去のジョブは、使った時刻を代わりに書かない")
	}
	f.now = activated.Add(UnusedLinkAge)
	observation, err := runner.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 5, Removed: 5}, observation.Links)
}

// 公開メタデータの消去が人の確認まで残す文書は、同じ実行の連携の消去でも消さない。
// あわせて、公開メタデータの失敗が続いていても、連携の消去が止まったことを保存した結果で見分けられる。
func TestCleanupKeepsZeroMetadataTimeAndReportsStoppedLinks(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.putAccount(t, linkTarget, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge)})
	_, err := f.store.Client.Collection("web-accounts").Doc(linkTarget).Update(ctx, []firestore.Update{{Path: "metadataFetchedAt", Value: time.Time{}}})
	require.NoError(t, err)
	f.putAccount(t, linkOther, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge)})
	before := dumpDatabase(t, f.store.Client)
	var signals cleanupBufferWriter
	runner, err := NewFirestoreMetadataCleanupRunner(f.store.Client, "demo-youtube-study-space-ci", f.users, &JSONMetadataCleanupHealthRecorder{Writer: &signals}, func() time.Time { return f.now }, 10, 10)
	require.NoError(t, err)
	run := func(links *LinkCleanupCounts) {
		t.Helper()
		observation, err := runner.Run(ctx)
		require.Error(t, err)
		require.Equal(t, 1, observation.Failed)
		require.Equal(t, "backlog", observation.Stage)
		require.Equal(t, links, observation.Links)
		state, err := runner.Monitor.Load(ctx)
		require.NoError(t, err)
		require.Equal(t, links, state.Latest.Links)
		health, err := runner.CheckHealth(ctx)
		require.NoError(t, err)
		require.True(t, health.Alert)
	}
	run(&LinkCleanupCounts{Scanned: 2, Removed: 1, Held: 1})
	require.Equal(t, []string{linkOther}, f.users.deleted)
	require.Equal(t, before["web-accounts/"+linkTarget], dumpDatabase(t, f.store.Client)["web-accounts/"+linkTarget])

	f.now = f.now.Add(linkCleanupInterval)
	_, err = linkCleanupRef(f.store.Client).Set(ctx, map[string]any{"useRecordedSince": "2026-12-24"})
	require.NoError(t, err)
	run(&LinkCleanupCounts{Incomplete: true})

	f.now = f.now.Add(linkCleanupInterval)
	f.disableCleanup(t)
	run(nil)
	require.Equal(t, before["web-accounts/"+linkTarget], dumpDatabase(t, f.store.Client)["web-accounts/"+linkTarget])
}

// 走査を最後まで進められなかったことは、1人分の失敗がなくても結果に残す。
func TestCleanupReportsInterruptedScan(t *testing.T) {
	f := newLinkFixture(t)
	f.putAccount(t, linkTarget, WebAccount{LastUsedAt: f.now})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 有効にする記録を読んだ後、対象の一覧を読む前に止める。
	f.remover.Now = func() time.Time { cancel(); return f.now }
	counts, err := f.remover.Run(ctx)
	require.Error(t, err)
	require.Equal(t, &LinkCleanupCounts{Incomplete: true}, counts)
}

// 有効にする記録がなければ、期限を過ぎた人にも後始末の印にも触れない。
func TestCleanupDoesNothingUntilActivated(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.putAccount(t, linkTarget, WebAccount{LastUsedAt: f.now.Add(-100 * 24 * time.Hour)})
	_, err := f.remover.removalRef(linkOther).Set(ctx, linkRemoval{RemovedAt: f.now.Add(-100 * 24 * time.Hour)})
	require.NoError(t, err)
	f.disableCleanup(t)
	before := dumpDatabase(t, f.store.Client)
	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Nil(t, counts)
	for _, direct := range []func(context.Context, string) (linkOutcome, error){f.remover.ExpireUnused, f.remover.Sweep} {
		for _, uid := range []string{linkTarget, linkOther} {
			outcome, err := direct(ctx, uid)
			require.NoError(t, err)
			require.Contains(t, []linkOutcome{linkHeld, linkChanged}, outcome)
		}
	}
	require.Empty(t, f.users.deleted)
	require.Equal(t, before, dumpDatabase(t, f.store.Client))

	// 形の違う記録では動かさず、失敗として気づけるようにする。
	_, err = linkCleanupRef(f.store.Client).Set(ctx, map[string]any{"useRecordedSince": "2026-12-24"})
	require.NoError(t, err)
	counts, err = f.remover.Run(ctx)
	require.ErrorIs(t, err, errLinkRemoval)
	require.Nil(t, counts)
	require.Empty(t, f.users.deleted)
}

// 実行の途中で止めると、次の人から消さない。
func TestDeactivationStopsCleanupInTheMiddleOfARun(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for _, uid := range []string{linkTarget, linkOther} {
		f.putAccount(t, uid, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge)})
	}
	f.users.before = func(string) error {
		f.disableCleanup(t)
		return nil
	}
	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 2, Removed: 1, Held: 1}, counts)
	require.Len(t, f.users.deleted, 1)
}

// 使った時刻を記録しない版が動いていた期間があったら、有効にし直した時刻から数え直す。
func TestReactivationGivesFullPeriodAfterRecordingGap(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.putAccount(t, linkTarget, WebAccount{LastUsedAt: f.now.Add(-UnusedLinkAge + time.Second)})
	f.now = f.now.Add(time.Hour)
	reactivated := f.now
	f.enableCleanup(t, reactivated)
	f.now = reactivated.Add(UnusedLinkAge - time.Second)
	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 1}, counts)
	f.now = reactivated.Add(UnusedLinkAge)
	counts, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 1, Removed: 1}, counts)
}

// 古い時刻を書いて有効にしても、サーバーが付けた更新時刻から数える。
// すぐにはだれも消えず、そこから期限を過ぎたら消える。
func TestStaleActivationTimeIsCountedFromServerUpdateTime(t *testing.T) {
	stale := time.Now().Add(-365 * 24 * time.Hour)
	for name, prepare := range map[string]func(*testing.T, *linkFixture){
		"first activation": func(t *testing.T, f *linkFixture) {},
		"recreated": func(t *testing.T, f *linkFixture) {
			f.enableCleanup(t, stale)
			f.disableCleanup(t)
		},
		"overwritten": func(t *testing.T, f *linkFixture) { f.enableCleanup(t, stale.Add(-time.Hour)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLinkFixture(t)
			ctx := context.Background()
			f.disableCleanup(t)
			prepare(t, f)
			f.putAccount(t, linkTarget, WebAccount{LastUsedAt: stale})
			_, err := f.store.Client.Collection("web-accounts").Doc(linkOther).Set(ctx, map[string]any{"createdAt": stale})
			require.NoError(t, err)
			activated := f.enableCleanup(t, stale)
			for _, at := range []time.Duration{0, UnusedLinkAge - time.Second} {
				f.now = activated.Add(at)
				counts, err := f.remover.Run(ctx)
				require.NoError(t, err)
				require.Equal(t, &LinkCleanupCounts{Scanned: 2}, counts)
				for _, uid := range []string{linkTarget, linkOther} {
					outcome, err := f.remover.ExpireUnused(ctx, uid)
					require.NoError(t, err)
					require.Equal(t, linkChanged, outcome, "消す直前の読み直しでも、同じ時刻から数える")
				}
			}
			require.Empty(t, f.users.deleted)
			f.now = activated.Add(UnusedLinkAge)
			counts, err := f.remover.Run(ctx)
			require.NoError(t, err)
			require.Equal(t, &LinkCleanupCounts{Scanned: 2, Removed: 2}, counts)
		})
	}
}

// 開始の遅れ・走査の時間・時計のずれを足し、どこか1回が失敗しても、
// 最後に使ってから28日より前には消えず、30日までに連携も利用者も消える。
func TestUnusedLinkDisappearsBetween28And30DaysDespiteOneFailure(t *testing.T) {
	const jitter, day = linkTimingMargin - MetadataCleanupBudget, 24 * time.Hour
	f := newLinkFixture(t)
	ctx := context.Background()
	recorded := f.now
	for _, failure := range []string{"none", "whole run", "user deletion"} {
		for _, lateUse := range []time.Duration{0, linkUseInterval - time.Second} {
			// 期限のちょうど1秒前に終わった走査から始まる並びと、それをずらした並び。
			for _, phase := range []time.Duration{-time.Second, 0, 4 * time.Hour, 8 * time.Hour} {
				f.putAccount(t, linkTarget, WebAccount{LastUsedAt: recorded})
				f.users.deleted, f.users.before = nil, nil
				lastUsed, failed := recorded.Add(lateUse), false
				var linkGone, userGone time.Time
				for run := -2; run <= 3 && userGone.IsZero(); run++ {
					started := recorded.Add(UnusedLinkAge + phase + time.Duration(run)*linkCleanupInterval)
					if run > 0 {
						started = started.Add(jitter)
					}
					f.now = started
					eligible := !started.Before(recorded.Add(UnusedLinkAge))
					if failure == "whole run" && eligible && !failed {
						failed = true
						continue
					}
					f.users.before = nil
					if failure == "user deletion" && !failed {
						f.users.before = func(string) error { failed = true; return errors.New("synthetic") }
					}
					_, err := f.remover.Run(ctx)
					require.Equal(t, f.users.before != nil && failed, err != nil)
					finished := started.Add(MetadataCleanupBudget)
					if linkGone.IsZero() && !f.exists(t, "web-accounts", linkTarget) {
						linkGone = started
					}
					if len(f.users.deleted) > 0 {
						userGone = finished
					}
				}
				require.Equal(t, failure != "none", failed)
				require.False(t, linkGone.IsZero())
				require.False(t, userGone.IsZero())
				require.GreaterOrEqual(t, linkGone.Sub(lastUsed), 28*day+linkTimingMargin, "%s %s %s", failure, lateUse, phase)
				require.LessOrEqual(t, userGone.Sub(lastUsed), 30*day, "%s %s %s", failure, lateUse, phase)
				_, err := f.remover.removalRef(linkTarget).Delete(ctx)
				require.NoError(t, err)
			}
		}
	}
}

func TestUseIsRecordedAtIntervalAndSeparatelyFromChannelVerification(t *testing.T) {
	f := newLinkFixture(t)
	claims := f.signIn(t, linkTarget)
	verified := f.now
	account := f.account(t, linkTarget)
	require.True(t, account.LastUsedAt.Equal(verified))
	require.True(t, account.ChannelVerifiedAt.Equal(verified))

	f.now = verified.Add(linkUseInterval - time.Second)
	f.useClaims(linkTarget, claims)
	f.requireStatus(t, "/api/mypage", http.StatusOK)
	require.Equal(t, account.Revision, f.account(t, linkTarget).Revision, "記録の間隔のうちは書き込まない")

	f.now = verified.Add(linkUseInterval)
	f.useClaims(linkTarget, claims)
	f.requireStatus(t, "/api/mypage?view=current", http.StatusOK)
	account = f.account(t, linkTarget)
	require.True(t, account.LastUsedAt.Equal(f.now))
	require.True(t, account.ChannelVerifiedAt.Equal(verified), "使っても、Googleで確かめた時刻は進まない")
}

func TestUnusedLinkExpiryRespectsDeletionAndKeepsRestriction(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for uid, deletion := range map[string]bool{linkTarget: true, linkOther: false} {
		f.signIn(t, uid)
		activateRestriction(t, f.store, uid, deletion, f.now)
	}
	f.now = f.now.Add(UnusedLinkAge)
	before := dumpDatabase(t, f.store.Client)
	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 2, Held: 1, Removed: 1}, counts)
	require.Equal(t, []string{linkOther}, f.users.deleted)
	requireOnlyLinkChanged(t, before, dumpDatabase(t, f.store.Client), linkOther)

	// 連携が消えても制限は残り、ログインし直して逃れることはできない。
	id, ref := createVerifiedLink(t, f, linkOther)
	_, err = f.service.Confirm(ctx, id, ref)
	require.Equal(t, "SERVICE_ACCESS_RESTRICTED", errorCode(err))
	require.False(t, f.exists(t, "web-accounts", linkOther))
	access, err := (&serviceaccess.FirestoreStore{Client: f.store.Client}).Read(ctx, linkOther)
	require.NoError(t, err)
	require.ErrorIs(t, access.Allowed(), serviceaccess.ErrRestricted)
}

// 利用者を消している間のログインは待たせ、消し終わった後のログインの利用者は消さない。
func TestLoginDuringLinkRemovalIsNeverDeleted(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.signIn(t, linkTarget)
	f.now = f.now.Add(UnusedLinkAge)
	f.users.before = func(string) error {
		id, ref := createVerifiedLink(t, f, linkTarget)
		_, err := f.service.Confirm(ctx, id, ref)
		require.Equal(t, "TEMPORARY_UNAVAILABLE", errorCode(err))
		require.False(t, f.exists(t, "web-accounts", linkTarget))
		return nil
	}
	_, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Len(t, f.users.deleted, 1)

	f.signIn(t, linkTarget)
	f.now = f.now.Add(linkSweepDelay)
	counts, err := f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Scanned: 1}, counts)
	require.Len(t, f.users.deleted, 1, "再ログインした人の利用者を消さない")
}

// 席に座っている本人の連携を消し、途中で失敗してやり直しても、席・履歴・ほかの人は更新時刻まで変わらない。
func TestLinkRemovalResumesAfterUserDeletionFailure(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for _, uid := range []string{linkTarget, linkOther} {
		seedWork(t, f.store.Client, uid, f.now)
		sitDown(t, f.store.Client, uid)
	}
	f.signIn(t, linkTarget)
	f.now = f.now.Add(UnusedLinkAge)
	unchanged := func(before map[string]storedDocument) {
		t.Helper()
		requireOnlyLinkChanged(t, maps.Clone(before), dumpDatabase(t, f.store.Client), linkTarget)
	}
	before := dumpDatabase(t, f.store.Client)
	require.Contains(t, before, repository.SEATS+"/synthetic-"+linkTarget)
	f.users.before = func(string) error { return errors.New("private identity detail") }
	counts, err := f.remover.Run(ctx)
	require.ErrorIs(t, err, errLinkRemoval)
	require.NotContains(t, err.Error(), "private")
	require.Equal(t, 1, counts.Failed)
	require.False(t, f.exists(t, "web-accounts", linkTarget), "途中で失敗してもログインは止まったまま")
	require.True(t, f.exists(t, linkRemovals, linkTarget))
	unchanged(before)

	f.users.before = nil
	f.now = f.now.Add(linkSweepDelay)
	counts, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{Swept: 1}, counts)
	require.Equal(t, []string{linkTarget}, f.users.deleted)
	require.False(t, f.exists(t, linkRemovals, linkTarget))
	unchanged(before)

	counts, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, &LinkCleanupCounts{}, counts)
	unchanged(before)
}

// 時間切れにした利用者の消去が、再ログインの後に遅れて成立した場合。
// そのログインは切れるが、もう一度ログインすれば同じ履歴に戻れ、ほかの人には影響しない。
func TestLateUserDeletionOnlyRequiresAnotherLogin(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for _, uid := range []string{linkTarget, linkOther} {
		seedWork(t, f.store.Client, uid, f.now)
	}
	f.signIn(t, linkTarget)
	f.now = f.now.Add(UnusedLinkAge)
	f.signIn(t, linkOther)
	f.users.before = func(string) error { return context.DeadlineExceeded }
	_, err := f.remover.Run(ctx)
	require.Error(t, err)

	f.now = f.now.Add(linkClaimTTL)
	f.signIn(t, linkTarget)
	lifetime := f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime
	// 利用者が消えるとID Tokenは更新できなくなる。連携の文書は残っている。
	f.sdk.err = errors.New("synthetic user not found")
	f.requireStatus(t, "/api/mypage", http.StatusUnauthorized)
	f.sdk.err = nil

	f.users.before = nil
	f.signIn(t, linkTarget)
	require.Equal(t, lifetime, f.requireStatus(t, "/api/mypage", http.StatusOK).Summary.Data.Lifetime)
	for range 3 {
		f.now = f.now.Add(linkCleanupInterval)
		counts, err := f.remover.Run(ctx)
		require.NoError(t, err)
		require.Equal(t, &LinkCleanupCounts{Scanned: 2}, counts)
	}
	require.Empty(t, f.users.deleted, "入り直した人の利用者を、後の実行が消さない")
	require.True(t, f.exists(t, "web-accounts", linkOther))
}

// 連携を消した後に、発行済みのCustom TokenでFirebaseの利用者だけが作り直されても残さない。
func TestLinkRemovalSweepsUserRecreatedByIssuedToken(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.signIn(t, linkTarget)
	f.now = f.now.Add(UnusedLinkAge)
	_, err := f.remover.Run(ctx)
	require.NoError(t, err)
	f.now = f.now.Add(linkSweepDelay - time.Second)
	_, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Len(t, f.users.deleted, 1, "発行済みのトークンが使える間は待つ")
	f.now = f.now.Add(time.Second)
	_, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{linkTarget, linkTarget}, f.users.deleted)
	require.False(t, f.exists(t, linkRemovals, linkTarget))
}

// 印を消さない版のAPIで再ログインしていて、印と連携の両方が残っている場合。
func TestLinkSweepKeepsUserOfRestoredLink(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	f.signIn(t, linkTarget)
	_, err := f.remover.removalRef(linkTarget).Set(ctx, linkRemoval{RemovedAt: f.now.Add(-linkSweepDelay)})
	require.NoError(t, err)
	_, err = f.remover.Run(ctx)
	require.NoError(t, err)
	require.Empty(t, f.users.deleted)
	require.True(t, f.exists(t, "web-accounts", linkTarget))
	require.False(t, f.exists(t, linkRemovals, linkTarget))
}

func TestConcurrentUseAndExpiryHaveExactlyOneWinner(t *testing.T) {
	f := newLinkFixture(t)
	ctx := context.Background()
	for range 5 {
		claims := f.signIn(t, linkTarget)
		binding := LoginBinding{UID: linkTarget, LinkGeneration: claims[myPageLinkGenerationClaim].(string)}
		f.now = f.now.Add(UnusedLinkAge)
		var wg sync.WaitGroup
		var useErr, expireErr error
		var outcome linkOutcome
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, useErr = f.store.RecordUse(ctx, binding, "absent", f.service.Policy, f.now)
		}()
		go func() {
			defer wg.Done()
			outcome, expireErr = f.remover.ExpireUnused(ctx, linkTarget)
		}()
		wg.Wait()
		require.NoError(t, expireErr)
		if outcome == linkRemoved {
			require.Equal(t, "WEB_ACCOUNT_REQUIRED", errorCode(useErr))
			require.False(t, f.exists(t, "web-accounts", linkTarget))
		} else {
			require.NoError(t, useErr)
			require.True(t, f.account(t, linkTarget).LastUsedAt.Equal(f.now))
		}
	}
}

func TestConcurrentExpiryOfSamePersonDeletesOnce(t *testing.T) {
	f := newLinkFixture(t)
	f.signIn(t, linkTarget)
	f.now = f.now.Add(UnusedLinkAge)
	outcomes := make(chan linkOutcome, 4)
	var mu sync.Mutex
	calls := 0
	f.users.before = func(string) error { mu.Lock(); calls++; mu.Unlock(); return nil }
	var wg sync.WaitGroup
	for range cap(outcomes) {
		wg.Go(func() {
			outcome, err := f.remover.ExpireUnused(context.Background(), linkTarget)
			if err == nil {
				outcomes <- outcome
			}
		})
	}
	wg.Wait()
	close(outcomes)
	removed := 0
	for outcome := range outcomes {
		if outcome == linkRemoved {
			removed++
		}
	}
	require.Equal(t, 1, removed)
	require.Equal(t, 1, calls)
}
