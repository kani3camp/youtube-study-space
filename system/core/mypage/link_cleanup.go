package mypage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	linkCleanupPageSize = 300
	// 1回の実行で見る文書の上限。超えたら成功扱いにせず、監視で気づけるようにする。
	linkCleanupMaxPages = 300
)

// LinkCleanupCounts は匿名の件数と、走査を最後まで進められたかだけを持つ。識別子と元のエラーは含めない。
type LinkCleanupCounts struct {
	Scanned int `json:"scanned" firestore:"scanned"`
	Removed int `json:"removed" firestore:"removed"`
	Changed int `json:"changed" firestore:"changed"`
	Held    int `json:"held" firestore:"held"`
	Swept   int `json:"swept" firestore:"swept"`
	Failed  int `json:"failed" firestore:"failed"`
	// Incomplete は、有効にする記録や対象の一覧を最後まで読めなかったことを表す。1人分の失敗（Failed）とは分ける。
	// 公開メタデータの失敗が続いている間も、連携の消去が止まっていることを見分けられるようにする。
	Incomplete bool `json:"incomplete" firestore:"incomplete"`
}

func (c LinkCleanupCounts) valid() bool {
	for _, n := range []int{c.Scanned, c.Removed, c.Changed, c.Held, c.Swept, c.Failed} {
		if n < 0 {
			return false
		}
	}
	return true
}

func (c *LinkCleanupCounts) add(outcome linkOutcome, err error) {
	switch {
	case err != nil:
		c.Failed++
	case outcome == linkRemoved:
		c.Removed++
	case outcome == linkHeld:
		c.Held++
	case outcome == linkSwept:
		c.Swept++
	default:
		c.Changed++
	}
}

func linkCleanupRef(client *firestore.Client) *firestore.DocumentRef {
	return client.Collection("mypage-maintenance").Doc("link-cleanup")
}

// decodeLinkCleanupStart は、定期の消去を有効にする運営の記録を読み、使った時刻を数え始める時刻を返す。
// 文書がなければゼロを返し、消去は動かない。
//
// NOTE: useRecordedSince は「この時刻から後は、動いているすべてのAPIが使った時刻を記録し、
// 後始末の印を確かめてからログインを確定している」と運営が確かめた時刻。
// 印を確かめない版と同時に動かすと、ログインし直した直後の利用者を消し得る。
// 使った時刻を記録しない版が動いていた期間があると、使っている人を未使用と誤る。
// 手で書く値なので、古い時刻が入り得る。サーバーが付ける文書の更新時刻より前からは数えず、
// 古い値で有効にした直後に、使っている人の連携まで消えないようにする。
// 形の違う文書はエラーにし、止まっていることに気づけるようにする。
func decodeLinkCleanupStart(doc *firestore.DocumentSnapshot, err error) (time.Time, error) {
	if status.Code(err) == codes.NotFound {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read link cleanup approval: %w", err)
	}
	since, ok := doc.Data()["useRecordedSince"].(time.Time)
	if !ok || since.IsZero() {
		return time.Time{}, errLinkRemoval
	}
	if doc.UpdateTime.After(since) {
		return doc.UpdateTime, nil
	}
	return since, nil
}

// LinkCleanup は、使われなくなった連携と、連携を消した後の後始末をまとめて処理する。
// 1件の失敗でほかの人の処理を止めず、失敗が1件でもあれば最後にエラーを返す。
// 有効にされていなければ何もせず、件数の代わりにnilを返す。有効かどうかを確かめられないときは、nilとエラーを返す。
type LinkCleanup interface {
	Run(context.Context) (*LinkCleanupCounts, error)
}

func (r *FirestoreLinkRemover) Run(ctx context.Context) (*LinkCleanupCounts, error) {
	if r.Client == nil || r.Users == nil || r.Now == nil {
		return nil, errLinkRemoval
	}
	recordedSince, err := decodeLinkCleanupStart(linkCleanupRef(r.Client).Get(ctx))
	if err != nil || recordedSince.IsZero() {
		return nil, err
	}
	counts, now := &LinkCleanupCounts{}, r.Now().UTC()
	// 時刻のない文書は範囲の検索に出ないため、全件を文書ID順に見る。使った時刻だけを読む。
	accounts := r.Client.Collection("web-accounts").Select("lastUsedAt")
	err = r.eachPage(ctx, accounts, func(doc *firestore.DocumentSnapshot) error {
		counts.Scanned++
		var account WebAccount
		if err := doc.DataTo(&account); err != nil {
			counts.Failed++
			return nil
		}
		if lastUse(account, recordedSince).After(now.Add(-UnusedLinkAge)) {
			return nil
		}
		counts.add(r.ExpireUnused(ctx, doc.Ref.ID))
		return ctx.Err()
	})
	// 走査に失敗しても、残っている後始末は進める。
	removals := r.Client.Collection(linkRemovals).Select("removedAt")
	sweepErr := r.eachPage(ctx, removals, func(doc *firestore.DocumentSnapshot) error {
		var removal linkRemoval
		if err := doc.DataTo(&removal); err != nil {
			counts.Failed++
			return nil
		}
		if removal.RemovedAt.After(now.Add(-linkSweepDelay)) {
			return nil
		}
		counts.add(r.Sweep(ctx, doc.Ref.ID))
		return ctx.Err()
	})
	err = errors.Join(err, sweepErr)
	counts.Incomplete = err != nil
	if counts.Failed > 0 {
		err = errors.Join(err, errLinkRemoval)
	}
	return counts, err
}

func (r *FirestoreLinkRemover) eachPage(ctx context.Context, query firestore.Query, visit func(*firestore.DocumentSnapshot) error) error {
	query = query.OrderBy(firestore.DocumentID, firestore.Asc).Limit(linkCleanupPageSize)
	page := query
	for range linkCleanupMaxPages {
		docs, err := page.Documents(ctx).GetAll()
		if err != nil {
			return fmt.Errorf("read link cleanup page: %w", err)
		}
		for _, doc := range docs {
			if err := visit(doc); err != nil {
				return err
			}
		}
		if len(docs) < linkCleanupPageSize {
			return nil
		}
		page = query.StartAfter(docs[len(docs)-1].Ref)
	}
	return errLinkRemoval
}
