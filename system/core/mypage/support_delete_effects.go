package mypage

import (
	"context"
	"slices"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/supportdelete"
)

// FirestoreDeletionEffects はソースコード上で定義された Firestore の削除対象コレクションを実装する。
// RestoreGuard は、同一プロジェクト・世代・cutoff に対して全実行系の停止と完了待ち（drain）、
// 棚卸し完了、古いキュー・import・restore からの再生成排除を独立して保証する必要がある（nil や不明な証拠では変更しない）。
type FirestoreDeletionEffects struct {
	Store        *FirestoreDeletionStore
	RestoreGuard supportdelete.Effects
	Clock        func() time.Time
}
type deletionLookup struct{ collection, field, value, except string }

const historyBudgets = "mypage-history-budgets" // 廃止済み明細機能の残存データも削除対象。

func sourceDeletionLookups(op supportdelete.Operation) ([]deletionLookup, bool) {
	channel := op.Execution.Selector.Target.ChannelID
	switch op.Step.Scope {
	case "seat-state":
		return []deletionLookup{{repository.SEATS, repository.UserIDDocProperty, channel, ""}, {repository.MemberSeats, repository.UserIDDocProperty, channel, ""}}, true
	case "firestore-primary":
		lookups := []deletionLookup{{repository.USERS, "", channel, ""}}
		for _, c := range []string{repository.WorkSegments, repository.WorkMonths, historyBudgets, repository.UserActivities, repository.OrderHistory, repository.SeatLimitsBlackList, repository.SeatLimitsWhiteList, repository.MemberSeatLimitsBlackList, repository.MemberSeatLimitsWhiteList} {
			lookups = append(lookups, deletionLookup{c, repository.UserIDDocProperty, channel, ""})
		}
		return append(lookups, deletionLookup{repository.LiveChatHistory, "author-channel-id", channel, ""}), true
	case "firestore-web":
		return []deletionLookup{{"web-accounts", "", channel, ""}, {linkRemovals, "", channel, ""}}, true
	case "firestore-oauth":
		return oauthDeletionLookups(op.Execution.Selector), true
	case "firestore-support-relations":
		return supportRelationDeletionLookups(op.Execution.Selector), true
	default:
		return nil, false
	}
}

func oauthDeletionLookups(selector supportdelete.Selector) []deletionLookup {
	return []deletionLookup{
		{"oauth-transactions", "channel.channelId", selector.Target.ChannelID, ""},
		{"oauth-transactions", "support.requestRef", selector.RequestRef, ""},
		// 誤チャンネルの試行で受付参照だけが壊れると、上の二つの検索から漏れる。
		{"oauth-transactions", "support.requestId", "", ""},
	}
}

// 事前照合・消去・残存検査は同じ範囲を調べる。writer 再開後の完了処理は
// 当該受付への参照だけを再確認し、同じチャンネルの新規受付を巻き込まない。
func supportRelationDeletionLookups(selector supportdelete.Selector) []deletionLookup {
	return append(receiptDeletionLookups(selector),
		deletionLookup{"support-requests", "targetChannel", selector.Target.ChannelID, selector.RequestRef},
		deletionLookup{supportDeleteExecutions, "selector.target.channelID", selector.Target.ChannelID, selector.ExecutionRef},
	)
}

func receiptDeletionLookups(selector supportdelete.Selector) []deletionLookup {
	return []deletionLookup{
		{"support-requests", "oauthTransactionId", "", selector.RequestRef},
		{"support-requests", "proofRef", selector.ProofRef, selector.RequestRef},
		{"support-challenges", "requestRef", selector.RequestRef, ""},
		{"support-request-ids", "requestRef", selector.RequestRef, ""},
		{supportDeleteClaims, "requestRef", selector.RequestRef, selector.ProofRef},
	}
}

// 正規の索引と消費済み OAuth は readFence で照合し、完了時だけ消去する。
func (s *FirestoreDeletionStore) deletionPage(tx *firestore.Transaction, lookup deletionLookup, receipt SupportRequest, after string) ([]*firestore.DocumentSnapshot, error) {
	collection := s.Client.Collection(lookup.collection)
	if lookup.field == "" {
		doc, err := tx.Get(collection.Doc(lookup.value))
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		if err != nil {
			return nil, supportdelete.ErrUnavailable
		}
		return []*firestore.DocumentSnapshot{doc}, nil
	}
	if lookup.collection == "support-requests" && lookup.field == "oauthTransactionId" {
		lookup.value = receipt.OAuthTransactionID
	}
	if lookup.collection == "oauth-transactions" && lookup.field == "support.requestId" {
		lookup.value = receipt.RequestID
	}
	q := collection.Where(lookup.field, "==", lookup.value).Limit(101)
	switch lookup.collection {
	case "oauth-transactions":
		lookup.except = receipt.OAuthTransactionID
		q = q.Select("purpose", "support", "channel.channelId", "status", "consumedAt",
			"stateHash", "confirmationRef", "createdAt", "verifiedAt", "expiresAt", "privacyConsentedAt")
		if after != "" {
			q = q.OrderBy(firestore.DocumentID, firestore.Asc).StartAfter(after)
		}
	case repository.WorkMonths:
		q = q.Select("month")
	default:
		if lookup.collection == "support-request-ids" {
			lookup.except = s.deletionIndex(receipt).ID
		}
		q = q.Select()
	}
	docs, err := tx.Documents(q).GetAll()
	if err != nil {
		return nil, supportdelete.ErrUnavailable
	}
	return slices.DeleteFunc(docs, func(doc *firestore.DocumentSnapshot) bool {
		return doc.Ref.ID == lookup.except
	}), nil
}

func matchesDeletionOAuth(doc *firestore.DocumentSnapshot, lookup deletionLookup, selector supportdelete.Selector, receipt SupportRequest) bool {
	var oauth OAuthTransaction
	if !validOpaque(doc.Ref.ID) || doc.DataTo(&oauth) != nil {
		return false
	}
	data := doc.Data()
	if purpose, present := data["purpose"]; present && purpose == nil {
		return false
	}
	channel := oauth.Channel.ID
	switch transactionPurpose(oauth) {
	case "login":
		// purpose 導入前のログインにも受付への参照はない。
		return oauth.Support == nil && channel == receipt.TargetChannel &&
			(oauth.Status == "channel_verified" || oauth.Status == "failed" || oauth.Status == "consumed")
	case "support":
		b := oauth.Support
		fields, ok := data["support"].(map[string]any)
		if !ok || len(fields) != 5 || b == nil || b.RequestRef != selector.RequestRef || b.RequestID != receipt.RequestID ||
			b.Environment != receipt.Environment || b.Purpose != receipt.Purpose || !validOpaque(b.ChallengeHash) ||
			data["consumedAt"] == nil || !oauth.ConsumedAt.IsZero() {
			return false
		}
		// CreateSupport は未確認の受付を読み、ConsumeSupport は同じ受付を確認済みにする。
		// 別タブの開始と確定の順序は Firestore の文書作成と受付更新の時刻で判定する。
		if receipt.createdCommit.IsZero() || !receipt.createdCommit.Before(doc.CreateTime) ||
			!doc.CreateTime.Before(receipt.verifiedCommit) || !validOpaque(oauth.StateHash) ||
			oauth.CreatedAt.Before(receipt.AcceptedAt) || !oauth.CreatedAt.Equal(oauth.PrivacyConsentedAt) ||
			!oauth.ExpiresAt.Equal(oauth.CreatedAt.Add(10*time.Minute)) {
			return false
		}
		if channel == "" {
			return (oauth.Status == "pending" || oauth.Status == "processing" || oauth.Status == "failed") &&
				oauth.ConfirmationRef == "" && oauth.VerifiedAt.IsZero()
		}
		// 別チャンネルを選んだ試行も、元の受付の参照から照合した場合だけ整理する。
		return (channel == receipt.TargetChannel || lookup.field == "support.requestRef" || lookup.field == "support.requestId") &&
			(oauth.Status == "channel_verified" || oauth.Status == "failed") &&
			youtubeChannelID.MatchString(channel) && validOpaque(oauth.ConfirmationRef) &&
			supportOAuthVerificationWindowValid(receipt.AcceptedAt, oauth.CreatedAt, oauth.VerifiedAt, oauth.ExpiresAt)
	}
	return false
}

// 検索に一致しても、受付側から証跡として参照されている文書は削除できない。
// 全候補の読み取りを終えてからページの書き込みを開始する。
func (s *FirestoreDeletionStore) checkDeletionPage(tx *firestore.Transaction, lookup deletionLookup, docs []*firestore.DocumentSnapshot, selector supportdelete.Selector, receipt SupportRequest) error {
	switch lookup.collection {
	case "support-requests", "support-challenges", "support-request-ids", supportDeleteExecutions, supportDeleteClaims:
		// 確認済み受付には未消費チャレンジも追加の正規索引も存在しない。
		return supportdelete.ErrConflict
	case "oauth-transactions":
		ids := make([]string, 0, len(docs))
		for _, doc := range docs {
			if !matchesDeletionOAuth(doc, lookup, selector, receipt) {
				return supportdelete.ErrConflict
			}
			ids = append(ids, doc.Ref.ID)
		}
		for batch := range slices.Chunk(ids, 10) {
			q := s.Client.Collection("support-requests").Where("oauthTransactionId", "in", batch).Select().Limit(1)
			owners, err := tx.Documents(q).GetAll()
			if err != nil {
				return supportdelete.ErrUnavailable
			}
			if len(owners) != 0 {
				return supportdelete.ErrConflict
			}
		}
	case repository.WorkMonths:
		for _, doc := range docs {
			month, ok := doc.Data()["month"].(string)
			if !ok || month == "" || doc.Ref.ID != repository.WorkMonthID(selector.Target.ChannelID, month) {
				return supportdelete.ErrConflict
			}
		}
	}
	return nil
}

func (a *FirestoreDeletionEffects) Apply(ctx context.Context, op supportdelete.Operation) (supportdelete.Evidence, error) {
	if a == nil || a.Store == nil || a.Store.check(op.Execution.Selector) != nil || a.RestoreGuard == nil || a.Clock == nil || op.Execution.Validate() != nil || op.Execution.Cursor >= len(supportdelete.Steps()) || supportdelete.Steps()[op.Execution.Cursor] != op.Step || (op.Step.Action != "delete" && op.Step.Action != "inspect") {
		return supportdelete.Evidence{}, supportdelete.ErrUnavailable
	}
	lookups, known := sourceDeletionLookups(op)
	if !known {
		return supportdelete.Evidence{}, supportdelete.ErrUnavailable
	}
	v, err := a.RestoreGuard.Apply(ctx, op)
	if err != nil || v.Validate(op, a.Clock()) != nil {
		return supportdelete.Evidence{}, supportdelete.ErrEvidence
	}
	// writer の停止・排出後、最初の消去より前に既存の帰属矛盾を検出する。
	// 事前確認後の変更や中断再開に備え、実際の削除時にも同じ照合を行う。
	if op.Step.Action == "delete" && op.Step.Scope == "seat-state" {
		for _, lookup := range append(oauthDeletionLookups(op.Execution.Selector), supportRelationDeletionLookups(op.Execution.Selector)...) {
			if err := a.applyLookup(ctx, op, lookup, true); err != nil {
				return supportdelete.Evidence{}, err
			}
		}
	}
	for _, lookup := range lookups {
		if err := a.applyLookup(ctx, op, lookup, false); err != nil {
			return supportdelete.Evidence{}, err
		}
	}
	v.ObservedAt = a.Clock()
	return v, nil
}

func (a *FirestoreDeletionEffects) applyLookup(ctx context.Context, op supportdelete.Operation, lookup deletionLookup, preflight bool) error {
	after := ""
	// 上限付きの先頭ページから順に削除し、部分コミットや ACK 消失による文書の読み飛ばしを防ぐ。
	// 各ページの削除トランザクション内で、同じ所有者の実行保護状態も毎回読み直す。
	for page := 0; page < 10000; page++ {
		found := 0
		var last string
		err := a.Store.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
			receipt, _, err := a.Store.readFence(tx, op.Execution, true)
			if err != nil {
				return err
			}
			docs, err := a.Store.deletionPage(tx, lookup, receipt, after)
			if err != nil {
				return err
			}
			found = len(docs)
			if found == 0 || op.Step.Action == "inspect" {
				return nil
			}
			if err := a.Store.checkDeletionPage(tx, lookup, docs, op.Execution.Selector, receipt); err != nil {
				return err
			}
			if preflight {
				last = docs[found-1].Ref.ID
				return nil
			}
			for _, doc := range docs {
				if tx.Delete(doc.Ref) != nil {
					return supportdelete.ErrUnavailable
				}
			}
			return nil
		})
		if err != nil {
			return deletionStoreError(err)
		}
		if found == 0 {
			return nil
		}
		if op.Step.Action == "inspect" {
			return supportdelete.ErrRemaining
		}
		// 事前照合だけ次ページへ進む。消去時は毎回先頭から読み直す。
		after = last
	}
	return supportdelete.ErrEvidence
}
