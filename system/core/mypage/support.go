package mypage

import (
	"crypto/subtle"
	"strings"
	"time"
)

// SupportPurpose はサーバー管理レコードに固定される。
// ブラウザから入力や確認区分が渡されても、それ自体は本人確認や操作の実行権限にならない。
type SupportPurpose string

const (
	SupportDelete     SupportPurpose = "delete"
	SupportRevoke     SupportPurpose = "revoke"
	SupportDisclosure SupportPurpose = "disclosure"
)

type SupportBinding struct {
	RequestRef    string         `firestore:"requestRef"`
	RequestID     string         `firestore:"requestId"`
	Environment   string         `firestore:"environment"`
	Purpose       SupportPurpose `firestore:"purpose"`
	ChallengeHash string         `firestore:"challengeHash"`
}

// SupportRequest はサーバー専用の受付レコード（チャレンジはランダム生成し、ハッシュのみ保存）。
// 確認に成功しても本人確認が完了したことを示すのみで、削除などの実行承認そのものにはならない。
type SupportRequest struct {
	// 削除処理で読み取った Firestore の文書メタデータ。受付の保存項目には含めない。
	createdCommit, verifiedCommit time.Time `firestore:"-"`

	RequestID          string         `firestore:"requestId"`
	Environment        string         `firestore:"environment"`
	Purpose            SupportPurpose `firestore:"purpose"`
	Status             string         `firestore:"status"`
	AcceptedAt         time.Time      `firestore:"acceptedAt"`
	DeleteBy           *time.Time     `firestore:"deleteBy"`
	TargetChannel      string         `firestore:"targetChannel"`
	ChallengeHash      string         `firestore:"challengeHash"`
	ChallengeExpiresAt time.Time      `firestore:"challengeExpiresAt"`
	VerifiedAt         *time.Time     `firestore:"verifiedAt"`
	ProofRef           string         `firestore:"proofRef"`
	OAuthTransactionID string         `firestore:"oauthTransactionId"`
	CompletedAt        *time.Time     `firestore:"completedAt"`

	DeleteVerification *supportDeleteVerification `firestore:"deleteVerification,omitempty"`
}

func validSupportEnvironment(environment string) bool {
	return environment == "development" || environment == "production"
}

func validSupportPurpose(purpose SupportPurpose) bool {
	return purpose == SupportDelete || purpose == SupportRevoke || purpose == SupportDisclosure
}

func validRequestID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func newSupportRecord(requestID, environment, channel string, purpose SupportPurpose, challengeHash string, acceptedAt, now time.Time) (SupportRequest, error) {
	if !validRequestID(requestID) || !validSupportEnvironment(environment) || !validSupportPurpose(purpose) || channel == "" || strings.Contains(channel, "/") || !validOpaque(challengeHash) || acceptedAt.IsZero() || acceptedAt.After(now) {
		return SupportRequest{}, apiError("INVALID_REQUEST")
	}
	value := SupportRequest{RequestID: requestID, Environment: environment, Purpose: purpose, Status: "awaiting_proof", AcceptedAt: acceptedAt.UTC(), TargetChannel: channel, ChallengeHash: challengeHash, ChallengeExpiresAt: now.UTC().Add(24 * time.Hour)}
	if purpose == SupportDelete {
		deadline := value.AcceptedAt.Add(7 * 24 * time.Hour)
		value.DeleteBy = &deadline
	}
	return value, nil
}

func checkSupport(value SupportRequest, environment, hash string, now time.Time) error {
	if !validSupportEnvironment(environment) || value.Environment != environment || !validRequestID(value.RequestID) || !validSupportPurpose(value.Purpose) || value.TargetChannel == "" || strings.Contains(value.TargetChannel, "/") || value.Status != "awaiting_proof" || value.DeleteVerification != nil || value.AcceptedAt.IsZero() || value.AcceptedAt.After(now) || !now.Before(value.ChallengeExpiresAt) || !validOpaque(hash) || subtle.ConstantTimeCompare([]byte(value.ChallengeHash), []byte(hash)) != 1 {
		return apiError("SUPPORT_CHALLENGE_INVALID")
	}
	return nil
}

func verifySupportRecord(value SupportRequest, binding SupportBinding, channel, transactionID, proofRef string, now time.Time) (SupportRequest, error) {
	if !validOpaque(binding.RequestRef) || binding.RequestID != value.RequestID || binding.Purpose != value.Purpose || binding.Environment != value.Environment || subtle.ConstantTimeCompare([]byte(binding.ChallengeHash), []byte(value.ChallengeHash)) != 1 || !validOpaque(transactionID) || !validOpaque(proofRef) {
		return value, apiError("SUPPORT_CHALLENGE_INVALID")
	}
	if err := checkSupport(value, binding.Environment, value.ChallengeHash, now); err != nil {
		return value, err
	}
	if channel != value.TargetChannel {
		return value, apiError("SUPPORT_CHANNEL_MISMATCH")
	}
	at := now.UTC()
	value.Status = "verified"
	value.VerifiedAt = &at
	value.ProofRef = proofRef
	value.OAuthTransactionID = transactionID
	// 本人確認の成功と同じ状態遷移で、チャレンジを消費する。
	value.ChallengeHash = ""
	value.ChallengeExpiresAt = time.Time{}
	return value, nil
}

func reissueSupportRecord(value SupportRequest, environment, hash string, now time.Time) (SupportRequest, error) {
	if !validSupportEnvironment(environment) || value.Environment != environment || value.Status != "awaiting_proof" || value.DeleteVerification != nil || value.AcceptedAt.IsZero() || value.AcceptedAt.After(now) || !validSupportPurpose(value.Purpose) || !validOpaque(hash) {
		return value, apiError("SUPPORT_CHALLENGE_INVALID")
	}
	value.ChallengeHash = hash
	value.ChallengeExpiresAt = now.UTC().Add(24 * time.Hour)
	return value, nil
}
