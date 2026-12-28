//go:build integration

package mypage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func verifySyntheticLink(t *testing.T, service *AuthService, store *FirestoreAuthStore, uid, name string) (string, string) {
	t.Helper()
	ctx := context.Background()
	id, err := opaque()
	require.NoError(t, err)
	ref, err := opaque()
	require.NoError(t, err)
	now := service.Now()
	require.NoError(t, store.Create(ctx, id, "", OAuthTransaction{
		Purpose: "login", Status: "pending",
		StateHash: digest("synthetic-state"), CreatedAt: now,
		ExpiresAt: now.Add(10 * time.Minute), PrivacyConsentedAt: now,
		PrivacyPolicyVersion: service.Policy.Privacy, TermsVersion: service.Policy.Terms,
	}, now))
	t.Cleanup(func() {
		_, err := store.Client.Collection("oauth-transactions").Doc(id).Delete(ctx)
		require.NoError(t, err)
	})
	require.NoError(t, store.Claim(ctx, id, digest("synthetic-state"), now))
	require.NoError(t, store.Verify(ctx, id, Channel{ID: uid, DisplayName: name}, ref, now))
	return id, ref
}

func confirmSyntheticLink(t *testing.T, service *AuthService, store *FirestoreAuthStore, uid, name string) string {
	t.Helper()
	id, ref := verifySyntheticLink(t, service, store, uid, name)
	token, err := service.Confirm(context.Background(), id, ref)
	require.NoError(t, err)
	return token
}

func generationRequest(h *HTTPHandler, path, token string) *httptest.ResponseRecorder {
	method := http.MethodGet
	if path == "/api/auth/session/complete" || path == "/api/auth/unlink" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, h.PublicOrigin+path, nil)
	req.Header.Set("Origin", h.PublicOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Firebase-AppCheck", "synthetic-app-proof")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type generationRequestVerifier struct{ *FirebaseBoundary }

func (generationRequestVerifier) VerifyAppCheck(context.Context, string) error { return nil }

func generationHandler(service *AuthService, store *FirestoreAuthStore, boundary *FirebaseBoundary) *HTTPHandler {
	return &HTTPHandler{
		Auth: service, Verifier: generationRequestVerifier{boundary}, PublicOrigin: "https://example.invalid",
		BFF: &BFF{Environment: "development", Now: service.Now, Reader: &FirestoreSnapshotReader{Client: store.Client}},
	}
}

func TestMyPageLinkGenerationMigrationAndReconnection(t *testing.T) {
	service, store, _, _, now := authTestService(t)
	ctx := context.Background()
	const uid = "UCsynthetic0000000000031"
	const project = "demo-youtube-study-space-ci"
	const page = "/api/mypage"
	const complete = "/api/auth/session/complete"
	accountRef := store.Client.Collection("web-accounts").Doc(uid)
	botRef := store.Client.Collection("users").Doc(uid)
	for _, ref := range []*firestore.DocumentRef{accountRef, botRef} {
		t.Cleanup(func() { _, err := ref.Delete(ctx); require.NoError(t, err) })
	}
	first := now.Add(-7 * 24 * time.Hour)
	legacy := WebAccount{CreatedAt: first, FirstWebLoginAt: &first, PrivacyPolicyVersion: service.Policy.Privacy, TermsVersion: service.Policy.Terms}
	_, err := accountRef.Set(ctx, legacy)
	require.NoError(t, err)
	botRecord := map[string]interface{}{"total-study-sec": int64(600)}
	_, err = botRef.Set(ctx, botRecord)
	require.NoError(t, err)

	clock := now
	service.Now = func() time.Time { return clock }
	sdk := &fakeFirebaseClient{}
	boundary := &FirebaseBoundary{Client: sdk, ProjectID: project, Now: service.Now}
	service.Minter = boundary
	handler := generationHandler(service, store, boundary)
	metadata, err := NewPublicYouTubeMetadata("synthetic-key", &http.Client{Transport: providerTransport(func(*http.Request) (*http.Response, error) {
		return providerResponse(http.StatusOK, `{"items":[{"id":"`+uid+`","snippet":{"title":"Synthetic refreshed display"}}]}`), nil
	})})
	require.NoError(t, err)
	handler.BFF.Metadata = &AccountMetadataRefresh{Access: service.Access, Provider: metadata, Store: store, Policy: service.Policy, Now: service.Now}
	useIdentity := func(claims map[string]interface{}, authTime time.Time) {
		sdk.token = &auth.Token{
			UID: uid, Subject: uid, Audience: project, Issuer: "https://securetoken.google.com/" + project,
			Expires: clock.Add(time.Hour).Unix(), IssuedAt: clock.Unix(), AuthTime: authTime.Unix(),
			Firebase: auth.FirebaseInfo{SignInProvider: "custom"}, Claims: claims,
		}
	}
	requireUnauthorized := func(path string) {
		t.Helper()
		result := generationRequest(handler, path, "synthetic-id")
		require.Equal(t, http.StatusUnauthorized, result.Code, result.Body.String())
		require.Equal(t, "AUTH_REQUIRED", responseCode(t, result))
	}

	useIdentity(nil, first)
	requireUnauthorized(page)
	requireUnauthorized(complete)
	legacyID, legacyRef := verifySyntheticLink(t, service, store, uid, "Synthetic old API confirmation")
	// 旧APIの形式で作られた確認には、確認対象の連携文書を識別する時刻がない。
	_, err = store.Client.Collection("oauth-transactions").Doc(legacyID).Update(ctx, []firestore.Update{
		{Path: "verifiedAccountCreatedAt", Value: firestore.Delete},
	})
	require.NoError(t, err)
	unboundToken, err := service.Confirm(ctx, legacyID, legacyRef)
	require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(err))
	require.Empty(t, unboundToken)
	confirmSyntheticLink(t, service, store, uid, "Synthetic first link")
	oldClaims := sdk.mintedClaims
	useIdentity(oldClaims, now)
	require.Equal(t, 204, generationRequest(handler, complete, "synthetic-id").Code)
	require.Equal(t, 200, generationRequest(handler, page, "synthetic-id").Code)
	current, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, first, current.CreatedAt)
	require.Equal(t, first, *current.FirstWebLoginAt)

	clock = now.Add(24 * time.Hour)
	useIdentity(oldClaims, now)
	require.Equal(t, 204, generationRequest(handler, complete, "synthetic-refreshed-id").Code)
	refreshedPage := generationRequest(handler, page, "synthetic-refreshed-id")
	require.Equal(t, 200, refreshedPage.Code, refreshedPage.Body.String())
	require.Contains(t, refreshedPage.Body.String(), "Synthetic refreshed display")
	require.Equal(t, 200, generationRequest(handler, page+"?view=current", "synthetic-refreshed-id").Code)
	refreshed, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, current.LinkGeneration, refreshed.LinkGeneration)
	require.Equal(t, clock, refreshed.MetadataFetchedAt)

	delayedID, delayedRef := verifySyntheticLink(t, service, store, uid, "Synthetic stale confirmation")
	// アカウントの再作成に同じ UID と同じ Firebase の認証時刻が使われても、旧世代のアクセスは認めない。
	_, err = accountRef.Delete(ctx)
	require.NoError(t, err)
	missing := generationRequest(handler, page, "synthetic-id")
	require.Equal(t, "WEB_ACCOUNT_REQUIRED", responseCode(t, missing))
	token, err := service.Confirm(ctx, delayedID, delayedRef)
	require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(err))
	require.Empty(t, token)
	_, err = store.ReadAccount(ctx, uid)
	require.Equal(t, "WEB_ACCOUNT_REQUIRED", errorCode(err))
	confirmSyntheticLink(t, service, store, uid, "Synthetic reconnected link")
	require.NotEqual(t, oldClaims, sdk.mintedClaims)
	token, err = service.Confirm(ctx, delayedID, delayedRef)
	require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(err))
	require.Empty(t, token)
	useIdentity(sdk.mintedClaims, now)
	require.Equal(t, 204, generationRequest(handler, complete, "synthetic-id").Code)
	result := generationRequest(handler, page, "synthetic-id")
	require.Equal(t, 200, result.Code, result.Body.String())
	require.Contains(t, result.Body.String(), "Synthetic reconnected link")
	var pageData Response
	require.NoError(t, json.Unmarshal(result.Body.Bytes(), &pageData))
	require.NotNil(t, pageData.Summary.Data)
	expectSeconds(t, pageData.Summary.Data.Lifetime, 600)

	useIdentity(oldClaims, now)
	requireUnauthorized(page)
	requireUnauthorized(page + "?view=current")
	requireUnauthorized(complete)
	oldBinding := LoginBinding{UID: uid, LinkGeneration: current.LinkGeneration}
	require.Equal(t, "AUTH_REQUIRED", errorCode(store.CompleteSession(ctx, oldBinding, "absent", service.Policy, clock)))
	useIdentity(nil, first)
	requireUnauthorized(page)
	requireUnauthorized(complete)
	refreshed.AccessCheckpoint = "absent"
	_, err = store.SaveMetadata(ctx, uid, refreshed, Channel{ID: uid, DisplayName: "Synthetic delayed display"}, service.Policy, clock)
	require.Equal(t, "AUTH_REQUIRED", errorCode(err))
	bot, err := botRef.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, botRecord, bot.Data())
}

func TestAuthEmulatorRefreshKeepsItsOwnMyPageLinkGeneration(t *testing.T) {
	switch os.Getenv("FIREBASE_AUTH_EMULATOR_HOST") {
	case "":
		t.Skip("requires the optional loopback Firebase Auth Emulator")
	case "127.0.0.1:9099":
	default:
		t.Fatal("Firebase Auth Emulator must use 127.0.0.1:9099")
	}
	service, store, _, _, _ := authTestService(t)
	ctx := context.Background()
	const project = "demo-youtube-study-space-ci"
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: project}, option.WithoutAuthentication())
	require.NoError(t, err)
	sdk, err := app.Auth(ctx)
	require.NoError(t, err)
	var elapsed time.Duration
	service.Now = func() time.Time { return time.Now().Add(elapsed) }
	boundary := &FirebaseBoundary{Client: sdk, ProjectID: project, Now: service.Now}
	service.Minter = boundary
	handler := generationHandler(service, store, boundary)
	const uid, otherUID = "UCsynthetic0000000000041", "UCsynthetic0000000000042"
	for _, id := range []string{uid, otherUID} {
		t.Cleanup(func() {
			_, err := store.Client.Collection("web-accounts").Doc(id).Delete(ctx)
			require.NoError(t, err)
			err = sdk.DeleteUser(ctx, id)
			require.True(t, err == nil || auth.IsUserNotFound(err))
		})
	}

	type authTokens struct {
		IDToken      string `json:"idToken"`
		RefreshToken string `json:"refreshToken"`
	}
	post := func(endpoint, body string, target interface{}) {
		t.Helper()
		client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		response, err := client.Post("http://127.0.0.1:9099/"+endpoint+"?key=synthetic", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		defer func() { require.NoError(t, response.Body.Close()) }()
		require.Equal(t, http.StatusOK, response.StatusCode)
		require.NoError(t, json.NewDecoder(response.Body).Decode(target))
	}
	signIn := func(customToken string) authTokens {
		t.Helper()
		body, err := json.Marshal(map[string]interface{}{"token": customToken, "returnSecureToken": true})
		require.NoError(t, err)
		var tokens authTokens
		post("identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken", string(body), &tokens)
		require.NotEmpty(t, tokens.IDToken)
		require.NotEmpty(t, tokens.RefreshToken)
		return tokens
	}
	refresh := func(tokens authTokens) string {
		t.Helper()
		body, err := json.Marshal(map[string]string{"grantType": "refresh_token", "refreshToken": tokens.RefreshToken})
		require.NoError(t, err)
		var refreshed struct {
			IDToken string `json:"id_token"`
		}
		post("securetoken.googleapis.com/v1/token", string(body), &refreshed)
		require.NotEmpty(t, refreshed.IDToken)
		return refreshed.IDToken
	}
	const page, complete = "/api/mypage", "/api/auth/session/complete"
	old := signIn(confirmSyntheticLink(t, service, store, uid, "Synthetic earlier link"))
	other := signIn(confirmSyntheticLink(t, service, store, otherUID, "Synthetic independent account"))
	earlier := generationRequest(handler, page, refresh(old))
	require.Equal(t, 200, earlier.Code, earlier.Body.String())
	require.Contains(t, earlier.Body.String(), "Synthetic earlier link")

	account, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	second := signIn(confirmSyntheticLink(t, service, store, uid, "Synthetic second-device login"))
	relogged, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, account.LinkGeneration, relogged.LinkGeneration)
	assertBothDevicesWork := func() {
		t.Helper()
		for _, id := range []string{old.IDToken, refresh(old), second.IDToken, refresh(second)} {
			require.Equal(t, 204, generationRequest(handler, complete, id).Code)
			result := generationRequest(handler, page, id)
			require.Equal(t, 200, result.Code, result.Body.String())
		}
	}
	assertBothDevicesWork()

	service.Minter = mintFunc(func(context.Context, LoginBinding) (string, error) {
		return "", errors.New("synthetic mint failure")
	})
	id, ref := verifySyntheticLink(t, service, store, uid, "Synthetic failed login")
	token, err := service.Confirm(ctx, id, ref)
	require.Equal(t, "TEMPORARY_UNAVAILABLE", errorCode(err))
	require.Empty(t, token)
	_, err = service.Confirm(ctx, id, ref)
	require.Equal(t, "OAUTH_TRANSACTION_CONSUMED", errorCode(err))
	afterFailure, err := store.ReadAccount(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, account.LinkGeneration, afterFailure.LinkGeneration)
	require.Equal(t, relogged.CreatedAt, afterFailure.CreatedAt)
	require.NotNil(t, afterFailure.FirstWebLoginAt)
	// 各段階で同一UIDのAPIを繰り返すため、トークンの有効期間内でレート制限の枠を回復させる。
	elapsed += 2 * time.Minute
	assertBothDevicesWork()
	elapsed += 2 * time.Minute

	// 外部発行を待つ間に連携を作り直しても、先に消費した確認から発行されるトークンには旧世代が入る。
	var replacementToken string
	service.Minter = mintFunc(func(ctx context.Context, binding LoginBinding) (string, error) {
		_, err := store.Client.Collection("web-accounts").Doc(uid).Delete(ctx)
		require.NoError(t, err)
		relink := *service
		relink.Minter = boundary
		replacementToken = confirmSyntheticLink(t, &relink, store, uid, "Synthetic latest link")
		return boundary.Mint(ctx, binding)
	})
	delayed := signIn(confirmSyntheticLink(t, service, store, uid, "Synthetic delayed mint"))
	current := signIn(replacementToken)
	currentID := refresh(current)
	require.Equal(t, 204, generationRequest(handler, complete, currentID).Code)
	currentPage := generationRequest(handler, page, currentID)
	require.Equal(t, 200, currentPage.Code, currentPage.Body.String())
	require.Contains(t, currentPage.Body.String(), "Synthetic latest link")

	for _, id := range []string{old.IDToken, refresh(old), second.IDToken, refresh(second), delayed.IDToken, refresh(delayed)} {
		require.Equal(t, 401, generationRequest(handler, page, id).Code)
		require.Equal(t, 401, generationRequest(handler, complete, id).Code)
	}
	otherID := refresh(other)
	require.Equal(t, 204, generationRequest(handler, complete, otherID).Code)
	otherPage := generationRequest(handler, page, otherID)
	require.Equal(t, 200, otherPage.Code, otherPage.Body.String())
	require.Contains(t, otherPage.Body.String(), "Synthetic independent account")
	require.NotContains(t, otherPage.Body.String(), "Synthetic latest link")
}

func TestConcurrentConfirmationsPreserveEstablishedLink(t *testing.T) {
	for _, established := range []bool{false, true} {
		name := "new link"
		if established {
			name = "existing link"
		}
		t.Run(name, func(t *testing.T) {
			service, store, _, minter, _ := authTestService(t)
			ctx := context.Background()
			const uid = "UCsynthetic0000000000051"
			ref := store.Client.Collection("web-accounts").Doc(uid)
			t.Cleanup(func() { _, err := ref.Delete(ctx); require.NoError(t, err) })
			var original string
			if established {
				confirmSyntheticLink(t, service, store, uid, "Synthetic existing link")
				account, err := store.ReadAccount(ctx, uid)
				require.NoError(t, err)
				original = account.LinkGeneration
			}

			firstID, firstRef := verifySyntheticLink(t, service, store, uid, "Synthetic first confirmation")
			secondID, secondRef := verifySyntheticLink(t, service, store, uid, "Synthetic second confirmation")
			results := make(chan error, 2)
			start := make(chan struct{})
			for _, request := range []struct{ id, ref string }{{firstID, firstRef}, {secondID, secondRef}} {
				go func() {
					<-start
					_, err := service.Confirm(ctx, request.id, request.ref)
					results <- err
				}()
			}
			close(start)
			firstErr, secondErr := <-results, <-results
			account, err := store.ReadAccount(ctx, uid)
			require.NoError(t, err)
			require.True(t, validOpaque(account.LinkGeneration))
			if established {
				require.NoError(t, firstErr)
				require.NoError(t, secondErr)
				require.Equal(t, original, account.LinkGeneration)
				require.EqualValues(t, 3, minter.calls.Load())
			} else {
				if firstErr != nil {
					firstErr, secondErr = secondErr, firstErr
				}
				require.NoError(t, firstErr)
				require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(secondErr))
				require.EqualValues(t, 1, minter.calls.Load())
			}
		})
	}
}

func TestLinkConfirmationRetryKeepsOriginalAccountObservation(t *testing.T) {
	for _, operation := range []string{"verify", "consume"} {
		for _, replace := range []bool{false, true} {
			change := "update"
			if replace {
				change = "recreate"
			}
			t.Run(operation+"/"+change, func(t *testing.T) {
				service, store, _, minter, now := authTestService(t)
				ctx := context.Background()
				const uid = "UCsynthetic0000000000052"
				ref := store.Client.Collection("web-accounts").Doc(uid)
				t.Cleanup(func() { _, err := ref.Delete(ctx); require.NoError(t, err) })
				confirmSyntheticLink(t, service, store, uid, "Synthetic original link")
				account, err := store.ReadAccount(ctx, uid)
				require.NoError(t, err)
				replacement := account
				replacement.DisplayName = "Synthetic concurrent write"
				if replace {
					replacement.LinkGeneration, err = opaque()
					require.NoError(t, err)
				}

				// Emulatorの実トランザクションをロールバックし、競合する書き込みの後にSDKの再試行を起こす。
				var attempts int
				var commitInjected bool
				conn, err := grpc.NewClient("passthrough:///"+os.Getenv("FIRESTORE_EMULATOR_HOST"),
					grpc.WithTransportCredentials(insecure.NewCredentials()),
					grpc.WithPerRPCCredentials(snapshotEmulatorCredentials{}),
					grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
						if _, ok := req.(*firestorepb.BeginTransactionRequest); ok {
							attempts++
						}
						commit, ok := req.(*firestorepb.CommitRequest)
						if !ok || commitInjected {
							return invoke(ctx, method, req, reply, conn, opts...)
						}
						commitInjected = true
						rollback := &firestorepb.RollbackRequest{Database: commit.GetDatabase(), Transaction: commit.GetTransaction()}
						if _, err := firestorepb.NewFirestoreClient(conn).Rollback(ctx, rollback); err != nil {
							return fmt.Errorf("rollback synthetic transaction: %w", err)
						}
						if replace {
							if _, err := ref.Delete(ctx); err != nil {
								return fmt.Errorf("delete synthetic account during retry: %w", err)
							}
						}
						if _, err := ref.Set(ctx, replacement); err != nil {
							return fmt.Errorf("write synthetic account during retry: %w", err)
						}
						return status.Error(codes.Aborted, "synthetic transaction contention")
					}))
				require.NoError(t, err)
				client, err := firestore.NewClient(ctx, "demo-youtube-study-space-ci", option.WithGRPCConn(conn))
				if err != nil {
					if closeErr := conn.Close(); closeErr != nil {
						t.Error(closeErr)
					}
					t.Fatal(err)
				}
				t.Cleanup(func() { require.NoError(t, client.Close()) })
				retryingStore := &FirestoreAuthStore{Client: client}
				if operation == "verify" {
					id, _ := seedTransaction(t, service, "pending", now)
					t.Cleanup(func() {
						_, err := store.Client.Collection("oauth-transactions").Doc(id).Delete(ctx)
						require.NoError(t, err)
					})
					require.NoError(t, store.Claim(ctx, id, digest("synthetic-state"), now))
					err = retryingStore.Verify(ctx, id, Channel{ID: uid, DisplayName: "Synthetic retried verification"}, digest("synthetic-confirmation"), now)
				} else {
					id, confirmation := verifySyntheticLink(t, service, store, uid, "Synthetic retried confirm")
					_, err = retryingStore.Consume(ctx, id, confirmation, "absent", service.Policy, now)
					if replace {
						_, readErr := store.ReadVerified(ctx, id, now)
						require.NoError(t, readErr, "aborted transaction must leave the confirmation unconsumed")
					}
				}

				require.True(t, commitInjected)
				require.Equal(t, 2, attempts)
				after, readErr := store.ReadAccount(ctx, uid)
				require.NoError(t, readErr)
				if replace {
					require.Equal(t, "OAUTH_TRANSACTION_CHANGED", errorCode(err))
					require.Equal(t, "Synthetic concurrent write", after.DisplayName)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, replacement.LinkGeneration, after.LinkGeneration)
				require.EqualValues(t, 1, minter.calls.Load())
			})
		}
	}
}
