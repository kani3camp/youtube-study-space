package mypage

import (
	"strings"
	"time"
)

// supportDeleteVerification は受付に結び付く確認記録。
// チャンネル ID・チャレンジ・証拠参照の複製は保存しない。
type supportDeleteVerification struct {
	Version         int64     `firestore:"version"`
	Binding         string    `firestore:"binding"`
	OAuthStartedAt  time.Time `firestore:"oauthStartedAt"`
	OAuthVerifiedAt time.Time `firestore:"oauthVerifiedAt"`
	OAuthExpiresAt  time.Time `firestore:"oauthExpiresAt"`
}

func supportOAuthWindowValid(accepted, started, verified, consumed, expires time.Time) bool {
	return !started.IsZero() && !started.Before(accepted) && !verified.IsZero() &&
		!started.After(verified) && !verified.After(consumed) && consumed.Before(expires) &&
		expires.Sub(started) <= 10*time.Minute
}

// Firestore の時刻の精度はマイクロ秒。
func supportProofTimestamp(t time.Time) string {
	return t.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

func (v supportDeleteVerification) bindingFor(requestRef string, receipt SupportRequest) string {
	return digest(strings.Join([]string{
		"support-delete-verification-v1", requestRef, receipt.RequestID, receipt.Environment,
		string(receipt.Purpose), receipt.TargetChannel, receipt.ProofRef, receipt.OAuthTransactionID,
		supportProofTimestamp(receipt.AcceptedAt), supportProofTimestamp(*receipt.VerifiedAt),
		supportProofTimestamp(v.OAuthStartedAt), supportProofTimestamp(v.OAuthVerifiedAt), supportProofTimestamp(v.OAuthExpiresAt),
	}, "|"))
}

func validateDeleteVerification(receipt SupportRequest, selector DryRunSelector) error {
	v := receipt.DeleteVerification
	if selector.Purpose != SupportDelete || receipt.Purpose != SupportDelete || v == nil || v.Version != 1 ||
		receipt.VerifiedAt == nil ||
		!supportOAuthWindowValid(receipt.AcceptedAt, v.OAuthStartedAt, v.OAuthVerifiedAt, *receipt.VerifiedAt, v.OAuthExpiresAt) ||
		v.Binding != v.bindingFor(selector.RequestRef, receipt) {
		return ErrDryRunUnavailable
	}
	return nil
}
