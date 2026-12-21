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
		return []deletionLookup{{"web-accounts", "", channel, ""}}, true
	case "firestore-oauth":
		return []deletionLookup{
			{"oauth-transactions", "channel.channelId", channel, ""},
			{"oauth-transactions", "support.requestRef", op.Execution.Selector.RequestRef, ""},
		}, true
	case "firestore-support-relations":
		return append(receiptDeletionLookups(op.Execution.Selector),
			deletionLookup{"support-requests", "targetChannel", channel, op.Execution.Selector.RequestRef},
			deletionLookup{supportDeleteExecutions, "selector.target.channelID", channel, op.Execution.Selector.ExecutionRef},
		), true
	default:
		return nil, false
	}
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
func (s *FirestoreDeletionStore) deletionPage(tx *firestore.Transaction, lookup deletionLookup, receipt SupportRequest) ([]*firestore.DocumentSnapshot, error) {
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
	q := collection.Where(lookup.field, "==", lookup.value).Limit(101)
	switch lookup.collection {
	case "oauth-transactions":
		lookup.except = receipt.OAuthTransactionID
		q = q.Select("purpose", "support", "channel.channelId", "status", "consumedAt")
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

func matchesDeletionOAuth(doc *firestore.DocumentSnapshot, selector supportdelete.Selector, receipt SupportRequest) bool {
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
			!oauth.ConsumedAt.IsZero() || (channel != "" && channel != receipt.TargetChannel) {
			return false
		}
		// 再発行前や未確定の試行も、同じ受付に属する場合に限り消去する。
		switch oauth.Status {
		case "pending", "processing":
			return channel == ""
		case "channel_verified":
			return channel != ""
		case "failed":
			return true
		}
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
			if !matchesDeletionOAuth(doc, selector, receipt) {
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
	for _, lookup := range lookups {
		// 上限付きの先頭ページから順に削除し、部分コミットや ACK 消失による文書の読み飛ばしを防ぐ。
		// 各ページの削除トランザクション内で、同じ所有者の実行保護状態も毎回読み直す。
		for page := 0; page < 10000; page++ {
			found := 0
			err = a.Store.Client.RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
				receipt, _, err := a.Store.readFence(tx, op.Execution, true)
				if err != nil {
					return err
				}
				docs, err := a.Store.deletionPage(tx, lookup, receipt)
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
				for _, doc := range docs {
					if tx.Delete(doc.Ref) != nil {
						return supportdelete.ErrUnavailable
					}
				}
				return nil
			})
			if err != nil {
				return supportdelete.Evidence{}, deletionStoreError(err)
			}
			if found == 0 {
				break
			}
			if op.Step.Action == "inspect" || page == 9999 {
				return supportdelete.Evidence{}, supportdelete.ErrEvidence
			}
		}
	}
	v.ObservedAt = a.Clock()
	return v, nil
}
