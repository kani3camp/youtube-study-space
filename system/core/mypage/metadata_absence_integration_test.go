//go:build integration

package mypage

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"app.modules/core/serviceaccess"
	"app.modules/internal/integrationtest"
)

type absenceFixture struct {
	client   *firestore.Client
	store    *FirestoreAuthStore
	ref      *firestore.DocumentRef
	uid      string
	policy   Policy
	now      time.Time
	provider func() (Channel, error)
	lookups  int
}

func newAbsenceFixture(t *testing.T, name string) *absenceFixture {
	t.Helper()
	integrationtest.RequireFirestoreEmulator(t)
	ctx := context.Background()
	client, err := firestore.NewClient(ctx, "demo-youtube-study-space-ci", option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	uid := "UC" + name + strings.Repeat("0", 22-len(name))
	f := &absenceFixture{
		client: client, store: &FirestoreAuthStore{Client: client}, uid: uid, ref: client.Collection("web-accounts").Doc(uid),
		policy: Policy{Privacy: "p1", Terms: "t1"}, now: workFixture().AsOf,
		provider: func() (Channel, error) { return Channel{}, ErrPublicChannelMissing },
	}
	controlRef := client.Collection(serviceaccess.Collection).Doc(uid)
	_, err = controlRef.Delete(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := f.ref.Delete(ctx)
		require.NoError(t, err)
	})
	return f
}

func (f *absenceFixture) clock() time.Time { return f.now }

func (f *absenceFixture) refresh() *AccountMetadataRefresh {
	return &AccountMetadataRefresh{
		Access: &serviceaccess.FirestoreStore{Client: f.client}, Store: f.store, Policy: f.policy, Now: f.clock,
		Provider: metadataReaderFunc(func(context.Context, string) (Channel, error) {
			f.lookups++
			return f.provider()
		}),
	}
}

// processはサーバー1台分。プロセス内の記録は台ごとに持ち、Firestoreだけを共有する。
func (f *absenceFixture) process() *HTTPHandler {
	h, _, verifier, _ := boundaryFixture()
	h.Auth = &AuthService{Access: &serviceaccess.FirestoreStore{Client: f.client}, Store: f.store, Policy: f.policy, Now: f.clock}
	h.BFF.Now, h.BFF.Metadata = f.clock, f.refresh()
	h.BFF.Reader = readerFunc(func(context.Context, string) (WorkSnapshot, error) {
		s := workFixture()
		s.AsOf = f.now
		return s, nil
	})
	verifier.identity.UID = f.uid
	return h
}

func (f *absenceFixture) seed(t *testing.T, fetchedAge time.Duration) {
	t.Helper()
	handle, avatar := "@synthetic", "https://example.invalid/avatar"
	account := healthyAccount(f.now.Add(-fetchedAge))
	account.LinkGeneration, account.CreatedAt = testLinkGeneration, f.now.Add(-fetchedAge)
	account.Handle, account.AvatarURL = &handle, &avatar
	_, err := f.ref.Set(context.Background(), account)
	require.NoError(t, err)
}

func (f *absenceFixture) get(t *testing.T, h *HTTPHandler, path string) Response {
	t.Helper()
	w := boundaryRequest(h, "GET", path, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	return response
}

func (f *absenceFixture) document(t *testing.T) *firestore.DocumentSnapshot {
	t.Helper()
	doc, err := f.ref.Get(context.Background())
	require.NoError(t, err)
	return doc
}

func requireNoStoredMetadata(t *testing.T, doc *firestore.DocumentSnapshot) {
	t.Helper()
	for _, field := range []string{"displayName", "handle", "avatarUrl", "metadataFetchedAt"} {
		require.NotContains(t, doc.Data(), field)
	}
}

// 複数台で開き続けても、確認は1台につき1時間に1回、保存は最初の消去の1回だけにする。
// 覚えている間に戻ったチャンネルは、期間が過ぎた後の確認で必ず表示に戻る。
func TestAbsentChannelIsClearedOnceAndCheckedHourlyPerProcess(t *testing.T) {
	f := newAbsenceFixture(t, "absenthourly")
	f.seed(t, 25*time.Hour)
	start := f.now
	processes := []*HTTPHandler{f.process(), f.process()}
	var cleared *firestore.DocumentSnapshot
	for _, at := range []time.Duration{0, 31 * time.Second, 5 * time.Minute, 30 * time.Minute, time.Hour - 30*time.Second} {
		f.now = start.Add(at)
		for _, h := range processes {
			for _, path := range []string{"/api/mypage", "/api/mypage?view=current"} {
				response := f.get(t, h, path)
				require.Nil(t, response.Account.Data)
				require.Equal(t, MetadataTooOld, *response.Account.ReasonCode)
			}
		}
		doc := f.document(t)
		requireNoStoredMetadata(t, doc)
		if cleared == nil {
			cleared = doc
		}
		require.True(t, doc.UpdateTime.Equal(cleared.UpdateTime), "already empty metadata must not be written again")
	}
	require.Equal(t, len(processes), f.lookups, "each process must check an absent channel only once an hour")

	f.provider = func() (Channel, error) { return Channel{ID: f.uid, DisplayName: "Restored"}, nil }
	f.now = start.Add(time.Hour)
	for _, h := range processes {
		response := f.get(t, h, "/api/mypage")
		require.NotNil(t, response.Account.Data)
		require.Equal(t, "Restored", response.Account.Data.DisplayName)
	}
	require.Equal(t, len(processes)+1, f.lookups)
	require.Equal(t, "Restored", f.document(t).Data()["displayName"])
}

// 不在を覚えている間でも、Googleで本人のチャンネルを確かめ直したログインの内容はすぐに表示する。
func TestLoginShowsChannelImmediatelyWhileAbsenceIsRemembered(t *testing.T) {
	f := newAbsenceFixture(t, "absentlogin")
	f.seed(t, 25*time.Hour)
	h := f.process()
	require.Nil(t, f.get(t, h, "/api/mypage").Account.Data)
	require.Equal(t, 1, f.lookups)

	f.now = f.now.Add(time.Minute)
	h.Auth.Minter = &FirebaseBoundary{Client: &fakeFirebaseClient{}, ProjectID: "demo-youtube-study-space-ci", Now: f.clock}
	confirmSyntheticLink(t, h.Auth, f.store, f.uid, "Logged in again")
	response := f.get(t, h, "/api/mypage")
	require.NotNil(t, response.Account.Data)
	require.Equal(t, "Logged in again", response.Account.Data.DisplayName)
	require.Equal(t, 1, f.lookups, "metadata verified by the login needs no lookup")
}

func TestClearMissingMetadataWritesOnlyWhenAFieldRemains(t *testing.T) {
	f := newAbsenceFixture(t, "absentstore")
	ctx := context.Background()
	read := func() WebAccount {
		t.Helper()
		account, err := f.store.ReadAccount(ctx, f.uid)
		require.NoError(t, err)
		account.AccessCheckpoint = "absent"
		return account
	}
	f.seed(t, 25*time.Hour)
	stale := read()
	_, err := f.store.ClearMissingMetadata(ctx, f.uid, stale, f.policy, f.now)
	require.NoError(t, err)
	doc := f.document(t)
	requireNoStoredMetadata(t, doc)

	// ほかの処理が先に消していれば、前のリビジョンからでも、書かずに消去済みとして扱う。
	for _, expected := range []WebAccount{read(), stale} {
		result, err := f.store.ClearMissingMetadata(ctx, f.uid, expected, f.policy, f.now.Add(time.Hour))
		require.NoError(t, err)
		require.True(t, result.Revision.Equal(doc.UpdateTime))
		require.True(t, f.document(t).UpdateTime.Equal(doc.UpdateTime))
	}

	// 空でも、連携・同意の確認は省かない。
	other := read()
	other.LinkGeneration = strings.Repeat("b", len(testLinkGeneration))
	_, err = f.store.ClearMissingMetadata(ctx, f.uid, other, f.policy, f.now)
	require.Equal(t, "AUTH_REQUIRED", errorCode(err))
	_, err = f.store.ClearMissingMetadata(ctx, f.uid, read(), Policy{Privacy: "p2", Terms: "t1"}, f.now)
	require.Equal(t, "PRIVACY_RECONSENT_REQUIRED", errorCode(err))

	// 値がゼロでも項目が残る文書は、従来どおり項目ごと消す。定期の消去は項目の有無で対象を選ぶ。
	for _, field := range []firestore.Update{{Path: "metadataFetchedAt", Value: time.Time{}}, {Path: "displayName", Value: ""}, {Path: "handle", Value: nil}, {Path: "avatarUrl", Value: "https://example.invalid/avatar"}} {
		_, err := f.ref.Update(ctx, []firestore.Update{field})
		require.NoError(t, err)
		_, err = f.store.ClearMissingMetadata(ctx, f.uid, read(), f.policy, f.now)
		require.NoError(t, err)
		requireNoStoredMetadata(t, f.document(t))
	}

	// 別の処理が保存した新しい内容は、前のリビジョンの不在の判定では消さない。
	f.seed(t, 0)
	_, err = f.store.ClearMissingMetadata(ctx, f.uid, stale, f.policy, f.now)
	require.Error(t, err)
	require.Equal(t, "Sample", f.document(t).Data()["displayName"])
}
