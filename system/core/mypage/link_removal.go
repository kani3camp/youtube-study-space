package mypage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"firebase.google.com/go/v4/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/serviceaccess"
)

const (
	// linkRemovals は、連携を消した後にFirebaseの利用者の後始末が残っていることを表す。
	// 文書IDはチャンネルIDで、中身は時刻と処理中の印だけ。後始末が済むか、再ログインしたら消える。
	linkRemovals = "web-account-unlinks"
	// Firebaseの利用者を消す1回の呼び出しの上限。
	linkUserDeleteTimeout = 5 * time.Second
	// 処理中の印の有効期間。この間のログインの確定は待たせ、新しいログインの利用者を消さないようにする。
	linkClaimTTL = time.Minute
	// 印が切れる直前には利用者の消去を始めない。時計のずれと、時間切れ後に届く処理の余裕。
	linkClaimMargin = 30 * time.Second
	// 発行済みのCustom Tokenは1時間有効で、連携を消した後に使われるとFirebaseの利用者だけが作り直される。
	// 期限が切れてからもう一度消す。
	linkSweepDelay = loginTokenLifetime
)

var errLinkRemoval = errors.New("MyPage link removal incomplete")

type linkRemoval struct {
	RemovedAt    time.Time `firestore:"removedAt"`
	Claim        string    `firestore:"claim,omitempty"`
	ClaimedUntil time.Time `firestore:"claimedUntil,omitempty"`
}

func (r linkRemoval) claimed(now time.Time) bool {
	return r.Claim != "" && now.Before(r.ClaimedUntil)
}

type FirebaseUserDeleter interface {
	DeleteUser(context.Context, string) error
}

// FirestoreLinkRemover は、連携の文書とFirebaseの利用者だけを消す。
// users・作業履歴・座席・利用制限・問い合わせの文書は読み書きの対象にしない
// （利用制限は、消してよいかの判断のためだけに読む）。
type FirestoreLinkRemover struct {
	Client *firestore.Client
	Users  FirebaseUserDeleter
	Now    func() time.Time
}

type linkOutcome string

const (
	linkRemoved linkOutcome = "removed"
	linkChanged linkOutcome = "changed"
	linkHeld    linkOutcome = "held"
	linkSwept   linkOutcome = "swept"
)

func (r *FirestoreLinkRemover) accountRef(uid string) *firestore.DocumentRef {
	return r.Client.Collection("web-accounts").Doc(uid)
}

func (r *FirestoreLinkRemover) removalRef(uid string) *firestore.DocumentRef {
	return r.Client.Collection(linkRemovals).Doc(uid)
}

func readLinkRemoval(tx *firestore.Transaction, ref *firestore.DocumentRef) (linkRemoval, bool, error) {
	doc, err := tx.Get(ref)
	if status.Code(err) == codes.NotFound {
		return linkRemoval{}, false, nil
	}
	if err != nil {
		return linkRemoval{}, false, fmt.Errorf("read link removal: %w", err)
	}
	var value linkRemoval
	if err := doc.DataTo(&value); err != nil {
		return linkRemoval{}, false, fmt.Errorf("decode link removal: %w", err)
	}
	return value, true, nil
}

func (r *FirestoreLinkRemover) newClaim(removedAt, now time.Time) (linkRemoval, error) {
	claim, err := opaque()
	if err != nil {
		return linkRemoval{}, fmt.Errorf("generate link removal claim: %w", err)
	}
	return linkRemoval{RemovedAt: removedAt, Claim: claim, ClaimedUntil: now.Add(linkClaimTTL)}, nil
}

// removeAccount は連携の文書を消し、同じトランザクションで後始末の印を残す。
// decideは最新の文書を見て、消すならlinkRemovedを返す。それ以外の結果では、ここでは何も消さない。
func (r *FirestoreLinkRemover) removeAccount(ctx context.Context, uid string, decide func(*firestore.Transaction, *firestore.DocumentSnapshot) (linkOutcome, error)) (linkOutcome, linkRemoval, error) {
	if r.Client == nil || r.Users == nil || r.Now == nil || !youtubeChannelID.MatchString(uid) {
		return "", linkRemoval{}, errLinkRemoval
	}
	var outcome linkOutcome
	var removal linkRemoval
	err := r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(r.accountRef(uid))
		if err != nil && status.Code(err) != codes.NotFound {
			return fmt.Errorf("read removable WebAccount: %w", err)
		}
		outcome, err = decide(tx, doc)
		if err != nil || outcome != linkRemoved {
			return err
		}
		now := r.Now().UTC()
		if removal, err = r.newClaim(now, now); err != nil {
			return err
		}
		if err := tx.Delete(r.accountRef(uid)); err != nil {
			return fmt.Errorf("delete WebAccount: %w", err)
		}
		if err := tx.Set(r.removalRef(uid), removal); err != nil {
			return fmt.Errorf("record link removal: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", linkRemoval{}, fmt.Errorf("commit link removal: %w", err)
	}
	return outcome, removal, nil
}

// deleteUser は印が有効な間だけFirebaseの利用者を消す。すでにいなければ消えたものとして扱う。
// 失敗したときは印を残す。連携の文書は消えているのでログインは止まったままで、後始末はジョブがやり直す。
func (r *FirestoreLinkRemover) deleteUser(ctx context.Context, uid string, removal linkRemoval) error {
	timeout := min(linkUserDeleteTimeout, removal.ClaimedUntil.Sub(r.Now())-linkClaimMargin)
	if timeout <= 0 {
		return errLinkRemoval
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := r.Users.DeleteUser(ctx, uid); err != nil && !auth.IsUserNotFound(err) {
		// 依存先のエラーには識別子が含まれ得るため、固定のエラーに置き換える。
		return errLinkRemoval
	}
	return nil
}

// settle は自分の印だけを片付ける。別の処理や新しいログインが置き換えた印には触れない。
func (r *FirestoreLinkRemover) settle(ctx context.Context, uid string, removal linkRemoval, done bool) error {
	ref := r.removalRef(uid)
	err := r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		current, exists, err := readLinkRemoval(tx, ref)
		if err != nil || !exists || current.Claim != removal.Claim {
			return err
		}
		if done {
			err = tx.Delete(ref)
		} else {
			err = tx.Set(ref, linkRemoval{RemovedAt: current.RemovedAt})
		}
		if err != nil {
			return fmt.Errorf("settle link removal: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("commit link removal settlement: %w", err)
	}
	return nil
}

// admitLogin はログインの確定と同じトランザクションで呼ぶ。
// チャンネルを確かめた後に連携が消えていたら拒む。確かめた時も今も連携の文書がないと、文書の比較だけでは
// 間の連携と解除を見分けられない。印は確認待ちの期限より長く残るので、この比較で足りる。
// 利用者を消している最中なら待ってもらい、そうでなければ後始末の印を消して、新しい利用者が消されないようにする。
// 返す関数は、すべての読み取りの後に呼ぶ。
func admitLogin(tx *firestore.Transaction, client *firestore.Client, uid string, verifiedAt, now time.Time) (func() error, error) {
	ref := client.Collection(linkRemovals).Doc(uid)
	removal, exists, err := readLinkRemoval(tx, ref)
	if err != nil {
		return nil, err
	}
	if exists && removal.RemovedAt.After(verifiedAt) {
		return nil, apiError("OAUTH_TRANSACTION_CHANGED")
	}
	if removal.claimed(now) {
		return nil, apiError("TEMPORARY_UNAVAILABLE")
	}
	return func() error {
		if !exists {
			return nil
		}
		if err := tx.Delete(ref); err != nil {
			return fmt.Errorf("clear link removal: %w", err)
		}
		return nil
	}, nil
}

func (r *FirestoreLinkRemover) deletionInProgress(tx *firestore.Transaction, uid string) (bool, error) {
	access, err := (&serviceaccess.FirestoreStore{Client: r.Client}).ReadTransaction(tx, uid)
	if err != nil {
		return false, fmt.Errorf("read service access before link removal: %w", err)
	}
	if err := access.Validate(); err != nil {
		return false, fmt.Errorf("validate service access before link removal: %w", err)
	}
	return access.Control.PrivacyDeletion.Active, nil
}

// hasZeroMetadataTime は、取得日時の項目がゼロ値で残っている文書を見分ける。
// 公開メタデータを消した後の文書には項目がないので、当てはまらない。
func hasZeroMetadataTime(doc *firestore.DocumentSnapshot) bool {
	fetched, ok := doc.Data()["metadataFetchedAt"].(time.Time)
	return ok && fetched.IsZero()
}

// ExpireUnused は、最新の文書でも期限を過ぎていると確かめてから消す。
// 有効にする記録が消えていたら、その人から後は消さない。全データ削除の途中の人には触れない。
// 公開メタデータの取得日時がゼロ値の文書も消さない。公開メタデータの消去が、人が確かめるまで変えずに
// 失敗と数え続ける文書なので、ここで消すと、確かめる前に文書も警告もなくなる。
// 利用制限中でも消す。制限の記録は別の文書にあり、消しても再ログインは拒否されたままになる。
func (r *FirestoreLinkRemover) ExpireUnused(ctx context.Context, uid string) (linkOutcome, error) {
	outcome, removal, err := r.removeAccount(ctx, uid, func(tx *firestore.Transaction, doc *firestore.DocumentSnapshot) (linkOutcome, error) {
		if doc == nil || !doc.Exists() {
			return linkChanged, nil
		}
		var account WebAccount
		if err := doc.DataTo(&account); err != nil {
			return "", fmt.Errorf("decode unused WebAccount: %w", err)
		}
		recordedSince, err := decodeLinkCleanupStart(tx.Get(linkCleanupRef(r.Client)))
		if err != nil {
			return "", err
		}
		held, err := r.deletionInProgress(tx, uid)
		if err != nil {
			return "", err
		}
		if held || recordedSince.IsZero() || hasZeroMetadataTime(doc) {
			return linkHeld, nil
		}
		if lastUse(account, recordedSince).After(r.Now().UTC().Add(-UnusedLinkAge)) {
			return linkChanged, nil
		}
		return linkRemoved, nil
	})
	if err != nil || outcome != linkRemoved {
		return outcome, err
	}
	if err := r.deleteUser(ctx, uid, removal); err != nil {
		return "", err
	}
	return linkRemoved, r.settle(ctx, uid, removal, false)
}

// Sweep は、連携を消してから時間が経った印について、Firebaseの利用者をもう一度消して印を片付ける。
func (r *FirestoreLinkRemover) Sweep(ctx context.Context, uid string) (linkOutcome, error) {
	if r.Client == nil || r.Users == nil || r.Now == nil || !youtubeChannelID.MatchString(uid) {
		return "", errLinkRemoval
	}
	ref := r.removalRef(uid)
	var outcome linkOutcome
	var removal linkRemoval
	err := r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		current, exists, err := readLinkRemoval(tx, ref)
		if err != nil {
			return err
		}
		now := r.Now().UTC()
		if !exists || current.claimed(now) || current.RemovedAt.After(now.Add(-linkSweepDelay)) {
			outcome = linkChanged
			return nil
		}
		recordedSince, err := decodeLinkCleanupStart(tx.Get(linkCleanupRef(r.Client)))
		if err != nil {
			return err
		}
		held, err := r.deletionInProgress(tx, uid)
		if err != nil {
			return err
		}
		if held || recordedSince.IsZero() {
			outcome = linkHeld
			return nil
		}
		_, err = tx.Get(r.accountRef(uid))
		if err == nil {
			// 連携が戻っている人のFirebaseの利用者は消さない。
			outcome = linkChanged
			if err := tx.Delete(ref); err != nil {
				return fmt.Errorf("clear superseded link removal: %w", err)
			}
			return nil
		}
		if status.Code(err) != codes.NotFound {
			return fmt.Errorf("read relinked WebAccount: %w", err)
		}
		if removal, err = r.newClaim(current.RemovedAt, now); err != nil {
			return err
		}
		if err := tx.Set(ref, removal); err != nil {
			return fmt.Errorf("claim link removal: %w", err)
		}
		outcome = linkSwept
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("commit link removal claim: %w", err)
	}
	if outcome != linkSwept {
		return outcome, nil
	}
	if err := r.deleteUser(ctx, uid, removal); err != nil {
		return "", err
	}
	return linkSwept, r.settle(ctx, uid, removal, true)
}
