package mypage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"app.modules/core/serviceaccess"
)

// APIError は許可リストに含まれる安定したエラーコードのみを保持する。
// 依存先の生エラーは公開メッセージや通常のログ項目に出さない。
type APIError struct{ Code string }

func (e *APIError) Error() string { return e.Code }
func apiError(code string) error  { return &APIError{Code: code} }
func errorCode(err error) string {
	var e *APIError
	if errors.As(err, &e) {
		switch e.Code {
		case "INVALID_REQUEST", "PAYLOAD_TOO_LARGE", "PRIVACY_CONSENT_REQUIRED", "POLICY_VERSION_OUTDATED", "AUTH_REQUIRED", "APP_CHECK_REQUIRED", "SERVICE_ACCESS_RESTRICTED", "DATA_DELETION_IN_PROGRESS", "OAUTH_TRANSACTION_REQUIRED", "OAUTH_TRANSACTION_PENDING", "OAUTH_TRANSACTION_EXPIRED", "OAUTH_TRANSACTION_CONSUMED", "OAUTH_TRANSACTION_CHANGED", "PRIVACY_RECONSENT_REQUIRED", "SUPPORT_CHALLENGE_INVALID", "SUPPORT_CHANNEL_MISMATCH", "INTAKE_KEY_CONFLICT", "OAUTH_FAILED", "OAUTH_SCOPE_INSUFFICIENT", "CHANNEL_UNAVAILABLE", "CHANNEL_AMBIGUOUS", "WEB_ACCOUNT_REQUIRED", "RATE_LIMITED", "MAINTENANCE_ACTIVE", "PREMIUM_REQUIRED", "TEMPORARY_UNAVAILABLE", "INTERNAL_ERROR":
			return e.Code
		}
	}
	return "INTERNAL_ERROR"
}

type Policy struct {
	Privacy string
	Terms   string
}

type Channel struct {
	ID          string  `firestore:"channelId"`
	DisplayName string  `firestore:"displayName"`
	Handle      *string `firestore:"handle"`
	AvatarURL   *string `firestore:"avatarUrl"`
}

type OAuthTransaction struct {
	Purpose              string          `firestore:"purpose"`
	Support              *SupportBinding `firestore:"support"`
	StateHash            string          `firestore:"stateHash"`
	Status               string          `firestore:"status"`
	PrivacyPolicyVersion string          `firestore:"privacyPolicyVersion"`
	TermsVersion         string          `firestore:"termsVersion"`
	PrivacyConsentedAt   time.Time       `firestore:"privacyConsentedAt"`
	CreatedAt            time.Time       `firestore:"createdAt"`
	ExpiresAt            time.Time       `firestore:"expiresAt"`
	ConfirmationRef      string          `firestore:"confirmationRef"`
	Channel              Channel         `firestore:"channel"`
	VerifiedAt           time.Time       `firestore:"verifiedAt"`
	ConsumedAt           time.Time       `firestore:"consumedAt"`
	// nilは連携文書を照合していない確認、ゼロ時刻は照合時に文書がなかった確認を表す。
	VerifiedAccountCreatedAt *time.Time `firestore:"verifiedAccountCreatedAt,omitempty"`
}

type WebAccount struct {
	Revision         time.Time `firestore:"-"`
	AccessCheckpoint string    `firestore:"-"`
	ChannelAbsent    bool      `firestore:"-"` // 公開メタデータの再取得で、不在を確かめて消去まで終えた結果だけtrue。
	LinkGeneration   string    `firestore:"linkGeneration,omitempty"`
	// AccessBlockedはデコード互換のためだけに残す。認可の判断にはServiceAccessControlを使う。
	AccessBlocked        bool       `firestore:"accessBlocked"`
	PrivacyPolicyVersion string     `firestore:"privacyPolicyVersion"`
	TermsVersion         string     `firestore:"termsVersion"`
	PrivacyConsentedAt   time.Time  `firestore:"privacyConsentedAt"`
	FirstWebLoginAt      *time.Time `firestore:"firstWebLoginAt"`
	DisplayName          string     `firestore:"displayName"`
	Handle               *string    `firestore:"handle"`
	AvatarURL            *string    `firestore:"avatarUrl"`
	MetadataFetchedAt    time.Time  `firestore:"metadataFetchedAt"`
	// LastUsedAtはマイページを使った時刻、ChannelVerifiedAtは最後にGoogleで本人のチャンネルを確かめた時刻。
	// 使い続けてもChannelVerifiedAtは進まない。LastUsedAtの意味はlastUseで決める。
	LastUsedAt        time.Time `firestore:"lastUsedAt,omitempty"`
	ChannelVerifiedAt time.Time `firestore:"channelVerifiedAt,omitempty"`
	CreatedAt         time.Time `firestore:"createdAt"`
	UpdatedAt         time.Time `firestore:"updatedAt"`
}

type LoginBinding struct {
	UID, LinkGeneration string
}

// AuthStoreの各操作はアトミックとし、トランザクションのコールバック内で外部プロバイダーを呼ばない。
// どちらのストアにもOAuthやFirebaseのトークンは保存しない。
type AuthStore interface {
	Create(context.Context, string, string, OAuthTransaction, time.Time) error
	Claim(context.Context, string, string, time.Time) error
	Verify(context.Context, string, Channel, string, time.Time) error
	Fail(context.Context, string) error
	ReadVerified(context.Context, string, time.Time) (OAuthTransaction, error)
	Consume(context.Context, string, string, string, Policy, time.Time) (LoginBinding, error)
	ReadAccount(context.Context, string) (WebAccount, error)
	CompleteSession(context.Context, LoginBinding, string, Policy, time.Time) error
	RecordUse(context.Context, LoginBinding, string, Policy, time.Time) (WebAccount, error)
}

// プロバイダー実装は確認済みチャンネルを返す前に交換した OAuth トークンを破棄する。
// 付与スコープにyoutube.readonlyがあることも確認する必要がある。
type YouTubeOAuth interface {
	AuthorizationURL(state string) string
	Resolve(context.Context, string) ([]Channel, error)
}

type CustomTokenMinter interface {
	Mint(context.Context, LoginBinding) (string, error)
}

type AuthService struct {
	Maintenance MaintenanceReader
	Access      serviceaccess.Reader
	Store       AuthStore
	Provider    YouTubeOAuth
	Minter      CustomTokenMinter
	Policy      Policy
	Support     *FirestoreSupportStore
	Now         func() time.Time
	// 任意の診断キュー。送信は非ブロッキングで、認証の成否に関与しない。
	OAuthFailures chan<- OAuthFailureObservation
}

type StartRequest struct {
	SupportChallenge     *string `json:"supportChallenge,omitempty"`
	PrivacyPolicyVersion string  `json:"privacyPolicyVersion"`
	PrivacyAccepted      bool    `json:"privacyAccepted"`
	TermsVersion         string  `json:"termsVersion"`
	TermsAccepted        bool    `json:"termsAccepted"`
}

type StartResponse struct {
	AuthorizationURL string    `json:"authorizationUrl"`
	ExpiresAt        time.Time `json:"expiresAt"`
}

type ChannelResponse struct {
	Purpose         string         `json:"purpose"`
	SupportPurpose  SupportPurpose `json:"supportPurpose,omitempty"`
	DisplayName     string         `json:"displayName"`
	Handle          *string        `json:"handle"`
	AvatarURL       *string        `json:"avatarUrl"`
	ConfirmationRef string         `json:"confirmationRef"`
}

func opaque() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate opaque reference: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (s *AuthService) Start(ctx context.Context, previousID string, request StartRequest) (StartResponse, string, error) {
	if request.SupportChallenge == nil && s.Maintenance != nil {
		if err := s.Maintenance.Check(ctx); err != nil {
			return StartResponse{}, "", fmt.Errorf("check maintenance before OAuth start: %w", err)
		}
	}
	if !request.PrivacyAccepted || !request.TermsAccepted {
		return StartResponse{}, "", apiError("PRIVACY_CONSENT_REQUIRED")
	}
	if s.Policy.Privacy == "" || s.Policy.Terms == "" {
		return StartResponse{}, "", apiError("INTERNAL_ERROR")
	}
	if request.PrivacyPolicyVersion != s.Policy.Privacy || request.TermsVersion != s.Policy.Terms {
		return StartResponse{}, "", apiError("POLICY_VERSION_OUTDATED")
	}
	id, err := opaque()
	if err != nil {
		return StartResponse{}, "", err
	}
	state, err := opaque()
	if err != nil {
		return StartResponse{}, "", err
	}
	now := s.Now().UTC()
	tx := OAuthTransaction{Purpose: "login", StateHash: digest(state), Status: "pending", PrivacyPolicyVersion: request.PrivacyPolicyVersion, TermsVersion: request.TermsVersion, PrivacyConsentedAt: now, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	var storeErr error
	if request.SupportChallenge != nil {
		if s.Support == nil || !validOpaque(*request.SupportChallenge) {
			return StartResponse{}, "", apiError("SUPPORT_CHALLENGE_INVALID")
		}
		binding, err := s.Support.Resolve(ctx, *request.SupportChallenge, now)
		if err != nil {
			return StartResponse{}, "", err
		}
		store, ok := s.Store.(supportAuthStore)
		if !ok {
			return StartResponse{}, "", apiError("TEMPORARY_UNAVAILABLE")
		}
		tx.Purpose = "support"
		tx.Support = &binding
		storeErr = store.CreateSupport(ctx, id, previousID, tx, s.Support.Environment, now)
	} else {
		storeErr = s.Store.Create(ctx, id, previousID, tx, now)
	}
	if err := storeErr; err != nil {
		return StartResponse{}, "", fmt.Errorf("start OAuth transaction: %w", err)
	}
	return StartResponse{AuthorizationURL: s.Provider.AuthorizationURL(state), ExpiresAt: tx.ExpiresAt}, id, nil
}

func (s *AuthService) CallbackWithPurpose(ctx context.Context, id, state, code string, denied bool) (purpose string, err error) {
	defer func() { s.observeOAuthFailure(err) }()
	if store, ok := s.Store.(interface {
		ReadPurpose(context.Context, string) (string, error)
	}); ok {
		purpose, err = store.ReadPurpose(ctx, id)
		if err != nil {
			return purpose, oauthFailure(oauthStagePurposeRead, fmt.Errorf("read OAuth purpose: %w", err))
		}
		if purpose == "login" && s.Maintenance != nil {
			if err := s.Maintenance.Check(ctx); err != nil {
				return purpose, oauthFailure(oauthStageMaintenance, fmt.Errorf("check maintenance before callback: %w", err))
			}
		}
	}
	return purpose, s.callback(ctx, id, state, code, denied)
}

func (s *AuthService) Callback(ctx context.Context, id, state, code string, denied bool) (err error) {
	defer func() { s.observeOAuthFailure(err) }()
	return s.callback(ctx, id, state, code, denied)
}

func (s *AuthService) callback(ctx context.Context, id, state, code string, denied bool) error {
	if id == "" || state == "" {
		return oauthFailure(oauthStageCallbackInput, apiError("OAUTH_TRANSACTION_REQUIRED"))
	}
	if err := s.Store.Claim(ctx, id, digest(state), s.Now().UTC()); err != nil {
		return oauthFailure(oauthStageClaim, fmt.Errorf("claim OAuth callback: %w", err))
	}
	if denied {
		if err := s.Store.Fail(ctx, id); err != nil {
			return oauthFailure(oauthStageFail, fmt.Errorf("fail denied OAuth transaction: %w", err))
		}
		return oauthFailure(oauthStageDenied, apiError("OAUTH_FAILED"))
	}
	channels, err := s.Provider.Resolve(ctx, code)
	if err != nil {
		if failErr := s.Store.Fail(ctx, id); failErr != nil {
			return oauthFailure(oauthStageFail, fmt.Errorf("fail OAuth transaction: %w", failErr))
		}
		return oauthFailure(oauthStageResolve, fmt.Errorf("resolve OAuth channel: %w", err))
	}
	if len(channels) != 1 || channels[0].ID == "" || channels[0].DisplayName == "" {
		if err := s.Store.Fail(ctx, id); err != nil {
			return oauthFailure(oauthStageFail, fmt.Errorf("fail unavailable channel: %w", err))
		}
		if len(channels) > 1 {
			return oauthFailure(oauthStageChannelSelection, apiError("CHANNEL_AMBIGUOUS"))
		}
		return oauthFailure(oauthStageChannelSelection, apiError("CHANNEL_UNAVAILABLE"))
	}
	confirmation, err := opaque()
	if err != nil {
		return oauthFailure(oauthStageConfirmation, err)
	}
	if err := s.Store.Verify(ctx, id, channels[0], confirmation, s.Now().UTC()); err != nil {
		return oauthFailure(oauthStageVerify, fmt.Errorf("verify OAuth transaction: %w", err))
	}
	return nil
}

func (s *AuthService) Channel(ctx context.Context, id string) (ChannelResponse, error) {
	tx, err := s.Store.ReadVerified(ctx, id, s.Now().UTC())
	if err != nil {
		return ChannelResponse{}, fmt.Errorf("read verified channel: %w", err)
	}
	purpose := transactionPurpose(tx)
	if purpose == "support" {
		if s.Support == nil || tx.Support == nil {
			return ChannelResponse{}, apiError("SUPPORT_CHALLENGE_INVALID")
		}
		if err := s.Support.CheckBinding(ctx, *tx.Support, tx.Channel.ID, s.Now().UTC()); err != nil {
			return ChannelResponse{}, fmt.Errorf("check support binding: %w", err)
		}
		return ChannelResponse{Purpose: purpose, SupportPurpose: tx.Support.Purpose, DisplayName: tx.Channel.DisplayName, Handle: tx.Channel.Handle, AvatarURL: tx.Channel.AvatarURL, ConfirmationRef: tx.ConfirmationRef}, nil
	}
	if purpose != "login" {
		return ChannelResponse{}, apiError("INVALID_REQUEST")
	}
	if s.Maintenance != nil {
		if err := s.Maintenance.Check(ctx); err != nil {
			return ChannelResponse{}, fmt.Errorf("check maintenance before channel read: %w", err)
		}
	}
	if _, err := readAccess(ctx, s.Access, tx.Channel.ID, ""); err != nil {
		return ChannelResponse{}, err
	}
	return ChannelResponse{Purpose: purpose, DisplayName: tx.Channel.DisplayName, Handle: tx.Channel.Handle, AvatarURL: tx.Channel.AvatarURL, ConfirmationRef: tx.ConfirmationRef}, nil
}

func (s *AuthService) Confirm(ctx context.Context, id, confirmation string) (string, error) {
	if confirmation == "" {
		return "", apiError("INVALID_REQUEST")
	}
	value, err := s.Store.ReadVerified(ctx, id, s.Now().UTC())
	if err != nil {
		return "", fmt.Errorf("read confirmed channel: %w", err)
	}
	return s.confirmLogin(ctx, id, confirmation, value)
}

// confirmLogin は、すでに読み取り済みの検証済みトランザクションを使って通常ログインを完了する
// （/confirm の制限時間内で同じ読み取りを繰り返さないため）。
// 渡された value は用途の判定とアクセス確認の対象チャンネル取得にのみ使い、
// 一度限りの消費自体は Consume のトランザクション内で状態・参照・同意・アクセス状態を読み直して検証する。
func (s *AuthService) confirmLogin(ctx context.Context, id, confirmation string, value OAuthTransaction) (string, error) {
	if confirmation == "" {
		return "", apiError("INVALID_REQUEST")
	}
	if transactionPurpose(value) != "login" || value.Support != nil {
		return "", apiError("SUPPORT_CHALLENGE_INVALID")
	}
	if s.Maintenance != nil {
		if err := s.Maintenance.Check(ctx); err != nil {
			return "", fmt.Errorf("check maintenance before confirmation: %w", err)
		}
	}
	checkpoint, err := readAccess(ctx, s.Access, value.Channel.ID, "")
	if err != nil {
		return "", err
	}
	binding, err := s.Store.Consume(ctx, id, confirmation, checkpoint, s.Policy, s.Now().UTC())
	if err != nil {
		return "", fmt.Errorf("consume confirmed channel: %w", err)
	}
	// 発行前にConsumeをコミットする。タイムアウトや発行失敗時に、このトランザクションを再試行できない。
	// プロバイダーがトークンを発行済みの可能性があっても同じ扱いにする。
	if _, err := readAccess(ctx, s.Access, binding.UID, checkpoint); err != nil {
		return "", err
	}
	if s.Maintenance != nil {
		if err := s.Maintenance.Check(ctx); err != nil {
			return "", fmt.Errorf("check maintenance before token mint: %w", err)
		}
	}
	token, err := s.Minter.Mint(ctx, binding)
	if err != nil {
		return "", apiError("TEMPORARY_UNAVAILABLE")
	}
	if _, err := readAccess(ctx, s.Access, binding.UID, checkpoint); err != nil {
		return "", err
	}
	return token, nil
}

func checkTransaction(tx OAuthTransaction, now time.Time, expected string) error {
	if !now.Before(tx.ExpiresAt) {
		return apiError("OAUTH_TRANSACTION_EXPIRED")
	}
	if tx.Status == "consumed" {
		return apiError("OAUTH_TRANSACTION_CONSUMED")
	}
	if tx.Status != expected {
		return apiError("OAUTH_TRANSACTION_PENDING")
	}
	return nil
}

func checkLinkGeneration(account WebAccount, generation string) error {
	if !validOpaque(generation) || account.LinkGeneration != generation {
		return apiError("AUTH_REQUIRED")
	}
	return nil
}

func checkPolicy(account WebAccount, policy Policy) error {
	if account.PrivacyPolicyVersion != policy.Privacy || account.TermsVersion != policy.Terms {
		return apiError("PRIVACY_RECONSENT_REQUIRED")
	}
	return nil
}

type supportAuthStore interface {
	CreateSupport(context.Context, string, string, OAuthTransaction, string, time.Time) error
	ConsumeSupport(context.Context, string, string, Policy, string, string, time.Time) error
}

type ConfirmResponse struct {
	Purpose     string `json:"purpose"`
	CustomToken string `json:"customToken,omitempty"`
	// RequestRefは既存の本人確認受付参照を表す。SupportRequestRefは、
	// 認証付き状態照会だけに使う、サーバーで結び付けた申請レコードを識別する。
	RequestRef        string `json:"requestRef,omitempty"`
	SupportRequestRef string `json:"supportRequestRef,omitempty"`
}

func transactionPurpose(tx OAuthTransaction) string {
	if tx.Purpose == "" && tx.Support == nil {
		return "login"
	}
	return tx.Purpose
}

func (s *AuthService) ConfirmResult(ctx context.Context, id, confirmation string) (ConfirmResponse, error) {
	tx, err := s.Store.ReadVerified(ctx, id, s.Now().UTC())
	if err != nil {
		return ConfirmResponse{}, fmt.Errorf("read confirmation purpose: %w", err)
	}
	if transactionPurpose(tx) == "login" {
		token, err := s.confirmLogin(ctx, id, confirmation, tx)
		if err != nil {
			return ConfirmResponse{}, err
		}
		return ConfirmResponse{Purpose: "login", CustomToken: token}, nil
	}
	store, ok := s.Store.(supportAuthStore)
	if !ok || s.Support == nil || transactionPurpose(tx) != "support" || tx.Support == nil {
		return ConfirmResponse{}, apiError("SUPPORT_CHALLENGE_INVALID")
	}
	proofRef, err := opaque()
	if err != nil {
		return ConfirmResponse{}, err
	}
	if err := store.ConsumeSupport(ctx, id, confirmation, s.Policy, s.Support.Environment, proofRef, s.Now().UTC()); err != nil {
		return ConfirmResponse{}, fmt.Errorf("confirm support purpose: %w", err)
	}
	return ConfirmResponse{Purpose: "support", RequestRef: proofRef, SupportRequestRef: tx.Support.RequestRef}, nil
}
