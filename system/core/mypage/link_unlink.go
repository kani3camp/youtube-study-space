package mypage

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
)

// 連携の文書を消した後に、印を片付ける書き込みの上限。
const linkSettleTimeout = 2 * time.Second

type AccountLinkRemover interface {
	Unlink(ctx context.Context, binding LoginBinding, checkpoint string) error
}

func (h *HTTPHandler) unlink(ctx context.Context, binding LoginBinding, checkpoint string) error {
	if h.Links == nil {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	err := h.Links.Unlink(ctx, binding, checkpoint)
	if h.BFF != nil {
		h.BFF.Invalidate(binding.UID)
	}
	if err != nil && errorCode(err) == "INTERNAL_ERROR" {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	if err != nil {
		return fmt.Errorf("unlink account: %w", err)
	}
	return nil
}

// AccountUnlinker は、ログイン中の本人の操作で連携を消す。
type AccountUnlinker struct {
	Store *FirestoreAuthStore
	Links *FirestoreLinkRemover
}

// Unlink は、いま使っているログインと同じ世代の連携だけを消す。
// 同意の版は確かめない。古い版に同意したままの人も、同意し直さずに解除できるようにするため。
// 連携の文書が消えた時点でログインは止まるので、その後の後始末に失敗しても成功を返す。残りはジョブがやり直す。
func (u *AccountUnlinker) Unlink(ctx context.Context, binding LoginBinding, checkpoint string) error {
	if u.Store == nil || u.Links == nil || checkpoint == "" {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	_, removal, err := u.Links.removeAccount(ctx, binding.UID, func(tx *firestore.Transaction, doc *firestore.DocumentSnapshot) (linkOutcome, error) {
		if u.Store.MaintenanceEnabled {
			if err := transactionMaintenance(tx, u.Store.Client); err != nil {
				return "", err
			}
		}
		if err := u.Store.transactionAccess(tx, binding.UID, checkpoint); err != nil {
			return "", err
		}
		if doc == nil || !doc.Exists() {
			return "", apiError("WEB_ACCOUNT_REQUIRED")
		}
		var account WebAccount
		if err := doc.DataTo(&account); err != nil {
			return "", fmt.Errorf("decode unlinked WebAccount: %w", err)
		}
		if err := checkLinkGeneration(account, binding.LinkGeneration); err != nil {
			return "", err
		}
		return linkRemoved, nil
	})
	if err != nil {
		return err
	}
	// ここからは、ブラウザーが待つのをやめても続ける。
	ctx = context.WithoutCancel(ctx)
	if u.Links.deleteUser(ctx, binding.UID, removal) != nil {
		// 印は処理中のまま残す。時間切れの後に届いた消去が、直後の再ログインの利用者を消さないようにする。
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, linkSettleTimeout)
	defer cancel()
	// 片付けられなくても、印は1分で切れて再ログインを妨げなくなる。
	u.Links.settle(ctx, binding.UID, removal, false) //nolint:errcheck // 連携は消えており、残りはジョブがやり直す。
	return nil
}
