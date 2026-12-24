package mypage

import (
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/supportdelete"
)

// 初回確保で照合した受付・索引・証跡を固定する。受付IDやチャレンジは複製しない。
// LegacyProof は旧形式の OAuth 証跡を初回確認した場合だけ保存する。
type deletionReceiptBinding struct {
	Receipt        string    `firestore:"receipt"`
	LegacyProof    string    `firestore:"legacyProof"`
	VerifiedCommit time.Time `firestore:"verifiedCommit,omitempty"`
}

func (s *FirestoreDeletionStore) readDeletionReceipt(tx *firestore.Transaction, selector supportdelete.Selector, asOf time.Time) (SupportRequest, error) {
	var receipt SupportRequest
	doc, err := tx.Get(s.Client.Collection("support-requests").Doc(selector.RequestRef))
	if err != nil {
		return receipt, supportdelete.ErrUnavailable
	}
	dry := DryRunSelector{Environment: selector.Target.Environment, RequestRef: selector.RequestRef, Purpose: SupportDelete, Now: asOf}
	if doc.DataTo(&receipt) != nil || validateDryRunReceipt(receipt, dry) != nil ||
		receipt.TargetChannel != selector.Target.ChannelID || receipt.ProofRef != selector.ProofRef {
		return receipt, supportdelete.ErrConflict
	}
	if validateStoredDeleteVerification(doc, receipt, dry) != nil {
		return receipt, supportdelete.ErrConflict
	}
	receipt.createdCommit, receipt.verifiedCommit = doc.CreateTime, doc.UpdateTime
	return receipt, nil
}

func (s *FirestoreDeletionStore) deletionBindingFor(selector supportdelete.Selector, receipt SupportRequest, legacyProof string) deletionReceiptBinding {
	format, verification := "legacy-oauth", ""
	if receipt.DeleteVerification != nil {
		format, verification = "receipt-verification-v1", receipt.DeleteVerification.Binding
	}
	fields := []string{
		"support-delete-receipt-v1", format, selector.Target.ProjectID, selector.RequestRef, selector.ExecutionRef,
		receipt.Environment, string(receipt.Purpose), receipt.TargetChannel, receipt.ProofRef, receipt.RequestID,
		s.deletionIndex(receipt).ID, receipt.OAuthTransactionID, supportProofTimestamp(receipt.AcceptedAt),
		supportProofTimestamp(*receipt.DeleteBy), supportProofTimestamp(*receipt.VerifiedAt), verification, legacyProof,
	}
	if !receipt.verifiedCommit.IsZero() {
		fields = append(fields, supportProofTimestamp(receipt.createdCommit), supportProofTimestamp(receipt.verifiedCommit))
	}
	return deletionReceiptBinding{LegacyProof: legacyProof, VerifiedCommit: receipt.verifiedCommit, Receipt: digest(strings.Join(fields, "|"))}
}

func (s *FirestoreDeletionStore) deletionIndex(receipt SupportRequest) *firestore.DocumentRef {
	return s.Client.Collection("support-request-ids").Doc(digest(receipt.Environment + ":" + receipt.RequestID))
}

func (s *FirestoreDeletionStore) checkDeletionIndex(tx *firestore.Transaction, selector supportdelete.Selector, receipt SupportRequest) error {
	err := checkSupportIndex(tx, s.deletionIndex(receipt), selector.Target.Environment, selector.RequestRef)
	if status.Code(err) == codes.NotFound || errorCode(err) == "SUPPORT_CHALLENGE_INVALID" {
		return supportdelete.ErrConflict
	}
	if err != nil {
		return supportdelete.ErrUnavailable
	}
	return nil
}

// OAuth の不在は TTL 消失として許容できる。存在する文書は、完了時に
// 同じトランザクションで帰属と確認情報を照合してから削除する。
func (s *FirestoreDeletionStore) readDeletionOAuth(tx *firestore.Transaction, selector supportdelete.Selector, receipt SupportRequest) (string, error) {
	doc, err := tx.Get(s.Client.Collection("oauth-transactions").Doc(receipt.OAuthTransactionID))
	if status.Code(err) == codes.NotFound {
		return "", nil
	}
	if err != nil {
		return "", supportdelete.ErrUnavailable
	}
	dry := DryRunSelector{Environment: selector.Target.Environment, RequestRef: selector.RequestRef, Purpose: SupportDelete}
	oauth, err := readStoredDeletionOAuth(doc, receipt, dry)
	if err != nil {
		return "", supportdelete.ErrConflict
	}
	if receipt.DeleteVerification != nil {
		return "", nil
	}
	return digest(strings.Join([]string{
		"support-delete-legacy-proof-v1", oauth.Support.ChallengeHash, supportProofTimestamp(oauth.CreatedAt),
		supportProofTimestamp(oauth.VerifiedAt), supportProofTimestamp(oauth.ExpiresAt),
	}, "|")), nil
}

func (s *FirestoreDeletionStore) readClaimedDeletionReceipt(tx *firestore.Transaction, e deletionCheckpoint) (SupportRequest, error) {
	claim, err := tx.Get(s.Client.Collection(supportDeleteClaims).Doc(e.Selector.ProofRef))
	if status.Code(err) == codes.NotFound {
		return SupportRequest{}, supportdelete.ErrConflict
	}
	if err != nil {
		return SupportRequest{}, supportdelete.ErrUnavailable
	}
	if len(claim.Data()) != 2 || claim.Data()["executionRef"] != e.Selector.ExecutionRef || claim.Data()["requestRef"] != e.Selector.RequestRef {
		return SupportRequest{}, supportdelete.ErrConflict
	}
	receipt, err := s.readDeletionReceipt(tx, e.Selector, e.Cutoff)
	if err != nil {
		return SupportRequest{}, err
	}
	// 取消の復旧で受付の更新時刻が変わっても、初回確保時の上限を延ばさない。
	updated := receipt.verifiedCommit
	receipt.verifiedCommit = e.ReceiptBinding.VerifiedCommit
	if !receipt.verifiedCommit.IsZero() && (!receipt.createdCommit.Before(receipt.verifiedCommit) ||
		receipt.verifiedCommit.After(updated) || !receipt.verifiedCommit.Before(claim.CreateTime)) {
		return SupportRequest{}, supportdelete.ErrConflict
	}
	if s.deletionBindingFor(e.Selector, receipt, e.ReceiptBinding.LegacyProof) != e.ReceiptBinding || !receipt.AcceptedAt.Equal(e.AcceptedAt) ||
		!receipt.DeleteBy.Equal(e.DeleteBy) || (receipt.DeleteVerification == nil) != (e.ReceiptBinding.LegacyProof != "") {
		return SupportRequest{}, supportdelete.ErrConflict
	}
	// 確定時刻を保存していない checkpoint では、確保後に更新された受付から
	// 上限を推測しない。上限が不明なまま残る試行は消去できない。
	if receipt.verifiedCommit.IsZero() && updated.Before(claim.CreateTime) {
		receipt.verifiedCommit = updated
	}
	if err := s.checkDeletionIndex(tx, e.Selector, receipt); err != nil {
		return SupportRequest{}, err
	}
	legacyProof, err := s.readDeletionOAuth(tx, e.Selector, receipt)
	if err != nil {
		return SupportRequest{}, err
	}
	if legacyProof != "" && legacyProof != e.ReceiptBinding.LegacyProof {
		return SupportRequest{}, supportdelete.ErrConflict
	}
	return receipt, nil
}
