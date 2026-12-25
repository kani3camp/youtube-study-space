package mypage

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/serviceaccess"
	"app.modules/core/supportdelete"
)

const (
	supportDeleteExecutions = "support-delete-executions"
	supportDeleteClaims     = "support-delete-proof-claims"
)

// FirestoreDeletionStoreは外から渡すアダプターである。コンストラクターはADC探索や実ワークフローを開始しない。
// 証拠確保と保護状態を一緒にコミットし、完了時は最新の実行保護世代にある同じ申請だけを解除する。
type FirestoreDeletionStore struct{ Client *firestore.Client }

const supportOperatorAudit = "support-operator-audit"

type operatorAuditEvent struct {
	SchemaVersion int64          `firestore:"schemaVersion"`
	Environment   string         `firestore:"environment"`
	Purpose       SupportPurpose `firestore:"purpose"`
	Action        string         `firestore:"action"`
	Actor         string         `firestore:"actor"`
	Binding       string         `firestore:"binding"`
	Fingerprint   string         `firestore:"fingerprint"`
	At            time.Time      `firestore:"at"`
}

func (s *FirestoreDeletionStore) check(selector supportdelete.Selector) error {
	if s == nil || s.Client == nil || selector.Validate() != nil || !strings.HasPrefix(s.Client.Collection(supportDeleteExecutions).Doc(selector.ExecutionRef).Path, "projects/"+selector.Target.ProjectID+"/databases/(default)/documents/") {
		return supportdelete.ErrUnavailable
	}
	return nil
}

type deletionCheckpoint struct {
	supportdelete.Execution
	ReceiptBinding deletionReceiptBinding `firestore:"receiptBinding"`
}

func readDeletionExecution(doc *firestore.DocumentSnapshot) (deletionCheckpoint, error) {
	var e deletionCheckpoint
	if doc == nil || doc.DataTo(&e) != nil || e.Validate() != nil {
		return e, supportdelete.ErrUnavailable
	}
	data := doc.Data()
	fields := 13
	if _, exists := data["remainingSince"]; exists {
		if e.RemainingSince.IsZero() {
			return e, supportdelete.ErrUnavailable
		}
		fields++
	}
	if len(data) != fields {
		return e, supportdelete.ErrUnavailable
	}
	for _, key := range []string{"selector", "manifest", "ownerRef", "revision", "generation", "guardSince", "cutoff", "acceptedAt", "deleteBy", "updatedAt", "cursor", "evidenceDigest", "receiptBinding"} {
		if _, ok := data[key]; !ok {
			return e, supportdelete.ErrUnavailable
		}
	}
	binding, ok := data["receiptBinding"].(map[string]any)
	size := 2
	if _, exists := binding["verifiedCommit"]; exists {
		if e.ReceiptBinding.VerifiedCommit.IsZero() {
			return e, supportdelete.ErrUnavailable
		}
		size++
	}
	if !ok || len(binding) != size || binding["receipt"] != e.ReceiptBinding.Receipt ||
		binding["legacyProof"] != e.ReceiptBinding.LegacyProof || !supportdelete.ValidRef(e.ReceiptBinding.Receipt) ||
		(e.ReceiptBinding.LegacyProof != "" && !supportdelete.ValidRef(e.ReceiptBinding.LegacyProof)) {
		return e, supportdelete.ErrUnavailable
	}
	selector, ok := data["selector"].(map[string]interface{})
	if !ok || len(selector) != 4 {
		return e, supportdelete.ErrUnavailable
	}
	for _, key := range []string{"target", "requestRef", "executionRef", "proofRef"} {
		if _, ok := selector[key]; !ok {
			return e, supportdelete.ErrUnavailable
		}
	}
	target, ok := selector["target"].(map[string]interface{})
	if !ok || len(target) != 3 {
		return e, supportdelete.ErrUnavailable
	}
	for _, key := range []string{"environment", "projectID", "channelID"} {
		if _, ok := target[key]; !ok {
			return e, supportdelete.ErrUnavailable
		}
	}
	manifest, ok := data["manifest"].(map[string]interface{})
	if !ok || len(manifest) != 2 {
		return e, supportdelete.ErrUnavailable
	}
	for _, key := range []string{"ref", "mode"} {
		if _, ok := manifest[key]; !ok {
			return e, supportdelete.ErrUnavailable
		}
	}
	return e, nil
}

func deletionComplete(doc *firestore.DocumentSnapshot) bool {
	if doc == nil || (len(doc.Data()) != 4 && len(doc.Data()) != 5) {
		return false
	}
	d := doc.Data()
	version, ok := d["schemaVersion"].(int64)
	when, timeOK := d["completedAt"].(time.Time)
	accepted, acceptedOK := d["acceptedAt"].(time.Time)
	deadline, deadlineOK := d["deleteBy"].(time.Time)
	return ok && version == 1 && timeOK && !when.IsZero() && acceptedOK && !accepted.IsZero() && deadlineOK && deadline.Equal(accepted.Add(7*24*time.Hour)) && !when.Before(accepted)
}

func (s *FirestoreDeletionStore) Acquire(ctx context.Context, start supportdelete.Start) (supportdelete.Execution, error) {
	if s.check(start.Selector) != nil || start.Manifest.Validate() != nil || !supportdelete.ValidRef(start.OwnerRef) || start.Now.IsZero() {
		return supportdelete.Execution{}, supportdelete.ErrInvalid
	}
	var result supportdelete.Execution
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		execRef := s.Client.Collection(supportDeleteExecutions).Doc(start.Selector.ExecutionRef)
		doc, err := tx.Get(execRef)
		if err == nil {
			if deletionComplete(doc) {
				if doc.Data()["completionBinding"] != completionBinding(start.Selector, start.Manifest) {
					return supportdelete.ErrConflict
				}
				return supportdelete.ErrCompleted
			}
			e, readErr := readDeletionExecution(doc)
			if readErr != nil {
				return readErr
			}
			if e.Selector != start.Selector || e.Manifest != start.Manifest {
				return supportdelete.ErrConflict
			}
			if e.OwnerRef != start.OwnerRef {
				return supportdelete.ErrBusy
			}
			if _, err := s.readClaimedDeletionReceipt(tx, e); err != nil {
				return err
			}
			result = e.Execution
			return nil
		}
		if status.Code(err) != codes.NotFound {
			return supportdelete.ErrUnavailable
		}
		selector := start.Selector
		receipt, err := s.readDeletionReceipt(tx, selector, start.Now)
		if err != nil {
			return err
		}
		legacyProof, err := s.readDeletionOAuth(tx, selector, receipt)
		if err != nil {
			return err
		}
		if receipt.DeleteVerification == nil && legacyProof == "" {
			return supportdelete.ErrUnavailable
		}
		binding := s.deletionBindingFor(selector, receipt, legacyProof)
		if err := s.checkDeletionIndex(tx, selector, receipt); err != nil {
			return err
		}
		if err := s.checkSoleDeletionReceipt(tx, selector); err != nil {
			return err
		}
		claimRef := s.Client.Collection(supportDeleteClaims).Doc(selector.ProofRef)
		_, err = tx.Get(claimRef)
		if status.Code(err) != codes.NotFound {
			if err == nil {
				return supportdelete.ErrConflict
			}
			return supportdelete.ErrUnavailable
		}
		controls := &serviceaccess.FirestoreStore{Client: s.Client}
		old, err := controls.ReadTransaction(tx, selector.Target.ChannelID)
		if err != nil {
			return supportdelete.ErrUnavailable
		}
		if old.Control.PrivacyDeletion.Active {
			return supportdelete.ErrConflict
		}
		next, _, err := serviceaccess.Transition(old, serviceaccess.Change{Reason: serviceaccess.PrivacyDeletion, Active: true, ReasonCode: "PRIVACY_DELETION", Reference: selector.RequestRef}, start.Now)
		if err != nil {
			return supportdelete.ErrUnavailable
		}
		result = supportdelete.Execution{Selector: selector, Manifest: start.Manifest, OwnerRef: start.OwnerRef, Revision: 1, Generation: next.Generation, GuardSince: next.PrivacyDeletion.Since, Cutoff: next.PrivacyDeletion.Since, AcceptedAt: receipt.AcceptedAt, DeleteBy: *receipt.DeleteBy, UpdatedAt: start.Now.UTC().Truncate(time.Microsecond), EvidenceDigest: digest(selector.ExecutionRef + ":" + selector.ProofRef)}
		if result.Validate() != nil {
			return supportdelete.ErrInvalid
		}
		if tx.Create(claimRef, map[string]interface{}{"executionRef": selector.ExecutionRef, "requestRef": selector.RequestRef}) != nil || tx.Create(execRef, deletionCheckpoint{Execution: result, ReceiptBinding: binding}) != nil || tx.Set(s.Client.Collection(serviceaccess.Collection).Doc(selector.Target.ChannelID), next) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	return result, deletionStoreError(err)
}

// 初回確保は、対象チャンネルの受付が今回の1件だけの場合に限る。
// 競合時は claim・checkpoint・利用状態のどれも書かない。
func (s *FirestoreDeletionStore) checkSoleDeletionReceipt(tx *firestore.Transaction, selector supportdelete.Selector) error {
	receipts, err := tx.Documents(s.Client.Collection("support-requests").Where("targetChannel", "==", selector.Target.ChannelID).Select().Limit(2)).GetAll()
	if err != nil {
		return supportdelete.ErrUnavailable
	}
	if len(receipts) != 1 || receipts[0].Ref.ID != selector.RequestRef {
		return supportdelete.ErrConflict
	}
	return nil
}

func deletionStoreError(err error) error {
	if err == nil {
		return nil
	}
	for _, v := range []error{supportdelete.ErrCompleted, supportdelete.ErrConflict, supportdelete.ErrBusy, supportdelete.ErrInvalid} {
		if errors.Is(err, v) {
			return v
		}
	}
	return supportdelete.ErrUnavailable
}

func (s *FirestoreDeletionStore) readFence(tx *firestore.Transaction, expected supportdelete.Execution, exactGeneration bool) (SupportRequest, serviceaccess.Snapshot, error) {
	doc, err := tx.Get(s.Client.Collection(supportDeleteExecutions).Doc(expected.Selector.ExecutionRef))
	if err != nil {
		return SupportRequest{}, serviceaccess.Snapshot{}, supportdelete.ErrUnavailable
	}
	e, err := readDeletionExecution(doc)
	if err != nil {
		return SupportRequest{}, serviceaccess.Snapshot{}, err
	}
	if e.Execution != expected {
		return SupportRequest{}, serviceaccess.Snapshot{}, supportdelete.ErrConflict
	}
	receipt, err := s.readClaimedDeletionReceipt(tx, e)
	if err != nil {
		return SupportRequest{}, serviceaccess.Snapshot{}, err
	}
	control, err := (&serviceaccess.FirestoreStore{Client: s.Client}).ReadTransaction(tx, e.Selector.Target.ChannelID)
	if err != nil || !control.Exists || !control.Control.PrivacyDeletion.Active || control.Control.PrivacyDeletion.RequestRef != e.Selector.RequestRef || !control.Control.PrivacyDeletion.Since.Equal(e.GuardSince) || control.Control.Generation < e.Generation || (exactGeneration && control.Control.Generation != e.Generation) {
		return SupportRequest{}, control, supportdelete.ErrConflict
	}
	return receipt, control, nil
}

func (s *FirestoreDeletionStore) Refresh(ctx context.Context, expected supportdelete.Execution, now time.Time) (supportdelete.Execution, error) {
	if s.check(expected.Selector) != nil || expected.Validate() != nil || now.Before(expected.UpdatedAt) {
		return supportdelete.Execution{}, supportdelete.ErrInvalid
	}
	var result supportdelete.Execution
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		e := expected
		_, control, err := s.readFence(tx, e, false)
		if err != nil {
			return err
		}
		result = e
		if control.Control.Generation == e.Generation {
			return nil
		}
		if e.Revision == math.MaxInt64 {
			return supportdelete.ErrConflict
		}
		result.Generation = control.Control.Generation
		result.Revision++
		result.UpdatedAt = now.UTC().Truncate(time.Microsecond)
		// 独立したモデレーション状態の変更が起きた場合、それまでの部分的な不存在確認は無効とする。
		// ただし永続化された再開段階（ResumeStart 以降）からは戻らず、再開後の正当な新規利用は保持する。
		if result.Cursor > supportdelete.InspectionStart() && result.Cursor < supportdelete.ResumeStart() {
			result.Cursor = supportdelete.InspectionStart()
		}
		if tx.Set(s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef), result, mergeDeletionExecution(result)) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	return result, deletionStoreError(err)
}

func (s *FirestoreDeletionStore) Commit(ctx context.Context, expected supportdelete.Execution, evidence supportdelete.Evidence, now time.Time) (supportdelete.Execution, error) {
	if s.check(expected.Selector) != nil || expected.Validate() != nil || now.Before(expected.UpdatedAt) || expected.Cursor >= len(supportdelete.Steps()) || expected.Revision == math.MaxInt64 {
		return supportdelete.Execution{}, supportdelete.ErrInvalid
	}
	if evidence.Validate(supportdelete.NewOperation(expected, expected.UpdatedAt), now) != nil {
		return supportdelete.Execution{}, supportdelete.ErrEvidence
	}
	var result supportdelete.Execution
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		e := expected
		_, _, err := s.readFence(tx, e, true)
		if err != nil {
			return err
		}
		result = e
		result.Cursor++
		result.Revision++
		result.EvidenceDigest = supportdelete.EvidenceDigest(e.EvidenceDigest, evidence)
		result.UpdatedAt = now.UTC().Truncate(time.Microsecond)
		if tx.Set(s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef), result, mergeDeletionExecution(result)) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	return result, deletionStoreError(err)
}

// Restart は進捗を最初のステップへ戻し、検出時刻を残す。受付・期限・cutoff・所有者・世代は変えない。
// 次の消去には、検出より後の確認が要る（OwnerDeletionGates.check）。
func (s *FirestoreDeletionStore) Restart(ctx context.Context, expected supportdelete.Execution, now time.Time) (supportdelete.Execution, error) {
	next := expected
	next.Cursor = 0
	// 保存の精度に切り上げ、検出より前の確認が後に見えないようにする。
	next.RemainingSince = now.UTC().Truncate(time.Microsecond)
	if next.RemainingSince.Before(now) {
		next.RemainingSince = next.RemainingSince.Add(time.Microsecond)
	}
	return s.rewind(ctx, expected, next, now, true)
}

// Reinspect は確認の先頭へ戻す。世代の変更は、続く Refresh が照合する。
func (s *FirestoreDeletionStore) Reinspect(ctx context.Context, expected supportdelete.Execution, now time.Time) (supportdelete.Execution, error) {
	next := expected
	next.Cursor = supportdelete.InspectionStart()
	return s.rewind(ctx, expected, next, now, false)
}

// 戻せるのは確認の段階だけとする。再開の段階以降では、正当な新規利用が始まっている。
func (s *FirestoreDeletionStore) rewind(ctx context.Context, expected, next supportdelete.Execution, now time.Time, exactGeneration bool) (supportdelete.Execution, error) {
	if s.check(expected.Selector) != nil || expected.Validate() != nil || now.Before(expected.UpdatedAt) || expected.Revision == math.MaxInt64 ||
		expected.Cursor < supportdelete.InspectionStart() || expected.Cursor >= supportdelete.ResumeStart() {
		return supportdelete.Execution{}, supportdelete.ErrInvalid
	}
	next.Revision++
	next.UpdatedAt = now.UTC().Truncate(time.Microsecond)
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		if _, _, err := s.readFence(tx, expected, exactGeneration); err != nil {
			return err
		}
		if tx.Set(s.Client.Collection(supportDeleteExecutions).Doc(expected.Selector.ExecutionRef), next, mergeDeletionExecution(next)) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return supportdelete.Execution{}, deletionStoreError(err)
	}
	return next, nil
}

func (s *FirestoreDeletionStore) Recover(ctx context.Context, proof supportdelete.Recovery, now time.Time) error {
	// このメソッドは信頼済みランタイムアダプターの証拠だけを受け入れる。
	// CLIに、Stopped/TraceRefの証拠を作り出せる復旧JSONフラグは設けない。
	if s.check(proof.Selector) != nil || !proof.Stopped || !supportdelete.ValidRef(proof.TraceRef) || !supportdelete.ValidRef(proof.PreviousOwnerRef) || !supportdelete.ValidRef(proof.NewOwnerRef) || proof.PreviousOwnerRef == proof.NewOwnerRef || proof.ObservedAt.IsZero() || proof.ObservedAt.After(now) || proof.ObservedAt.Before(now.Add(-time.Minute)) {
		return supportdelete.ErrEvidence
	}
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(s.Client.Collection(supportDeleteExecutions).Doc(proof.Selector.ExecutionRef))
		if err != nil {
			return supportdelete.ErrUnavailable
		}
		e, err := readDeletionExecution(doc)
		if err != nil {
			return err
		}
		if e.Selector != proof.Selector || e.OwnerRef != proof.PreviousOwnerRef || e.Manifest.Ref != proof.ManifestRef || e.Revision != proof.Revision || e.Generation != proof.Generation || e.Revision == math.MaxInt64 || now.Before(e.UpdatedAt) || proof.ObservedAt.Before(e.UpdatedAt) {
			return supportdelete.ErrConflict
		}
		if _, _, err = s.readFence(tx, e.Execution, true); err != nil {
			return err
		}
		e.OwnerRef = proof.NewOwnerRef
		e.Revision++
		e.UpdatedAt = now.UTC().Truncate(time.Microsecond)
		if tx.Set(s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef), e.Execution, mergeDeletionExecution(e.Execution)) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	return deletionStoreError(err)
}

func (s *FirestoreDeletionStore) Finalize(ctx context.Context, expected supportdelete.Execution, now time.Time) error {
	if s.check(expected.Selector) != nil || expected.Validate() != nil || expected.Cursor != len(supportdelete.Steps()) || now.Before(expected.UpdatedAt) {
		return supportdelete.ErrInvalid
	}
	err := s.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		e := expected
		receipt, control, err := s.readFence(tx, e, true)
		if err != nil {
			return err
		}
		// inspect 後に関連が変わった場合も、他受付の証跡を消したり保護を解除したりしない。
		for _, lookup := range append(receiptDeletionLookups(e.Selector),
			deletionLookup{"oauth-transactions", "support.requestRef", e.Selector.RequestRef, ""},
			deletionLookup{"oauth-transactions", "support.requestId", "", ""}) {
			docs, err := s.deletionPage(tx, lookup, receipt, "")
			if err != nil {
				return err
			}
			if len(docs) != 0 {
				return supportdelete.ErrConflict
			}
		}
		receiptRef := s.Client.Collection("support-requests").Doc(e.Selector.RequestRef)
		next, _, err := serviceaccess.Transition(control, serviceaccess.Change{Reason: serviceaccess.PrivacyDeletion, Active: false}, now)
		if err != nil {
			return supportdelete.ErrConflict
		}
		// 最小限の推測不能な完了レコードに置き換え、チャンネル・証拠・申請との関連は残さない。
		// 無効化したアクセス制御チェックポイントは、TTL や削除を設けずそのまま保持する。
		terminal := map[string]interface{}{"schemaVersion": int64(1), "acceptedAt": e.AcceptedAt, "deleteBy": e.DeleteBy, "completedAt": now.UTC().Truncate(time.Microsecond)}
		currentAuthCleanup, err := s.prepareCurrentAuthTarget(tx, e)
		if err != nil {
			return err
		}
		if err := currentAuthCleanup(); err != nil {
			return err
		}
		for _, ref := range []*firestore.DocumentRef{s.Client.Collection("oauth-transactions").Doc(receipt.OAuthTransactionID), s.deletionIndex(receipt), s.Client.Collection(supportDeleteClaims).Doc(e.Selector.ProofRef)} {
			if tx.Delete(ref) != nil {
				return supportdelete.ErrUnavailable
			}
		}
		if tx.Set(receiptRef, terminal) != nil || tx.Set(s.Client.Collection(supportDeleteExecutions).Doc(e.Selector.ExecutionRef), map[string]interface{}{"schemaVersion": int64(1), "acceptedAt": e.AcceptedAt, "deleteBy": e.DeleteBy, "completedAt": now.UTC().Truncate(time.Microsecond), "completionBinding": completionBinding(e.Selector, e.Manifest)}) != nil || tx.Set(s.Client.Collection(serviceaccess.Collection).Doc(e.Selector.Target.ChannelID), next) != nil {
			return supportdelete.ErrUnavailable
		}
		// この完了イベントは既存の削除エンジンだけが扱う。本文を含めず、
		// 元のチャンネル・証拠・受付参照で関連づけられない状態を保つ。
		if tx.Create(s.Client.Collection(supportOperatorAudit).Doc(digest("delete-finalized:"+e.Selector.ExecutionRef)), operatorAuditEvent{
			SchemaVersion: 1, Environment: e.Selector.Target.Environment, Purpose: SupportDelete,
			Action: "delete-finalized", Actor: "deletion-workflow", Binding: digest(e.Selector.RequestRef),
			Fingerprint: completionBinding(e.Selector, e.Manifest), At: now.UTC().Truncate(time.Microsecond),
		}) != nil {
			return supportdelete.ErrUnavailable
		}
		return nil
	})
	return deletionStoreError(err)
}

func completionBinding(selector supportdelete.Selector, manifest supportdelete.Manifest) string {
	return digest(selector.Target.Environment + ":" + selector.Target.ProjectID + ":" + selector.Target.ChannelID + ":" + selector.RequestRef + ":" + selector.ExecutionRef + ":" + selector.ProofRef + ":" + manifest.Ref + ":" + manifest.Mode)
}

// 進捗・所有者の更新では、初回確保した受付の結び付けを保持する。
func mergeDeletionExecution(e supportdelete.Execution) firestore.SetOption {
	var paths []firestore.FieldPath
	for _, key := range []string{"selector", "manifest", "ownerRef", "revision", "generation", "guardSince", "cutoff", "acceptedAt", "deleteBy", "updatedAt", "cursor", "evidenceDigest"} {
		paths = append(paths, firestore.FieldPath{key})
	}
	if !e.RemainingSince.IsZero() {
		paths = append(paths, firestore.FieldPath{"remainingSince"})
	}
	return firestore.Merge(paths...)
}
