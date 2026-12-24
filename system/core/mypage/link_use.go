package mypage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// 使った時刻の記録と消去の期限は、次の2つを同時に満たすように選ぶ。
//
//	下限: UnusedLinkAge - linkUseInterval - linkTimingMargin >= 28日
//	上限: UnusedLinkAge + 2*linkCleanupInterval + linkTimingMargin <= 30日
//
// 下限は、記録してから次の記録までの間に使って、そのまま使わなくなった人の分。
// 上限の2回は、期限の直前に走査が終わっていて1回待ち、その次の実行が失敗してもう1回待つ分。
// 実行が丸ごと失敗しても、Firebaseの利用者の消去だけが失敗しても、次の実行がやり直すので同じ2回に収まる。
const (
	// 個人のAPIを使ったときに、使った時刻を書き込む間隔。ログインの確定では、この間隔によらず毎回書く。
	linkUseInterval = 12 * time.Hour
	// UnusedLinkAge は、記録された最後の使用からログイン情報を消すまでの期間。
	UnusedLinkAge = 28*24*time.Hour + 18*time.Hour
	// 消去のジョブの間隔（infra/mypage-platform の Cloud Scheduler の宣言と合わせる）。
	linkCleanupInterval = 12 * time.Hour
	// 起動の遅れ・走査にかかる時間（MetadataCleanupBudgetまで）・時計のずれを合わせた余裕。
	linkTimingMargin = 6 * time.Hour
	// 記録がこれより古い人には、使ったことを記録できなければ成功を返さない。
	// 新しい人の記録の失敗では画面を止めない。次に使えば記録し直し、使わなくても消えるまで3週間以上ある。
	linkUseRequiredAge = 7 * 24 * time.Hour
)

// lastUse は「マイページを最後に使った時刻」をこの関数だけで決める。
// 使ったとみなすのは、ログインを確定したときと、有効なログインで本人のAPIを呼んだときで、LastUsedAtに残す。
// recordedSinceより前は、使っても記録されていない期間があり得るため、その時刻に使ったものとして数える。
// 公開メタデータの取得時刻は使わない。30日の消去で先に消えるので、数え方が実行の順番で変わってしまう。
func lastUse(account WebAccount, recordedSince time.Time) time.Time {
	if account.LastUsedAt.After(recordedSince) {
		return account.LastUsedAt
	}
	return recordedSince
}

func linkUseIsDue(account WebAccount, now time.Time) bool {
	return now.Sub(account.LastUsedAt) >= linkUseInterval
}

// recordUse は、個人データを返す前に使った時刻を記録する。
// 記録の一時的な失敗を見逃すのは、消える期限が遠い人だけ。期限が近い人に成功を返すと、使った直後に消え得る。
func (h *HTTPHandler) recordUse(ctx context.Context, binding LoginBinding, checkpoint string, account WebAccount, now time.Time) (WebAccount, error) {
	if !linkUseIsDue(account, now) {
		return account, nil
	}
	used, err := h.Auth.Store.RecordUse(ctx, binding, checkpoint, h.Auth.Policy, now)
	if err == nil {
		return used, nil
	}
	if code := errorCode(err); code == "INTERNAL_ERROR" || code == "TEMPORARY_UNAVAILABLE" {
		if now.Sub(account.LastUsedAt) < linkUseRequiredAge {
			return account, nil
		}
		return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE")
	}
	// 確認の直後に連携が消えた・替わった・制限されたときは、古い確認結果で続けない。
	if h.BFF != nil {
		h.BFF.Invalidate(binding.UID)
	}
	return WebAccount{}, fmt.Errorf("record account use: %w", err)
}

// RecordUse は使った時刻だけを進め、最新のアカウントを返す。文書は作らない。
// 使わない人の消去と同時に動いても、どちらか一方だけが成立する。
func (s *FirestoreAuthStore) RecordUse(ctx context.Context, binding LoginBinding, checkpoint string, policy Policy, now time.Time) (WebAccount, error) {
	uid := binding.UID
	if uid == "" || strings.Contains(uid, "/") || !validOpaque(binding.LinkGeneration) {
		return WebAccount{}, apiError("AUTH_REQUIRED")
	}
	if checkpoint == "" {
		return WebAccount{}, &accessGateError{cause: apiError("TEMPORARY_UNAVAILABLE")}
	}
	ref := s.Client.Collection("web-accounts").Doc(uid)
	err := s.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if s.MaintenanceEnabled {
			if err := transactionMaintenance(tx, s.Client); err != nil {
				return err
			}
		}
		if err := s.transactionAccess(tx, uid, checkpoint); err != nil {
			return err
		}
		doc, err := tx.Get(ref)
		if status.Code(err) == codes.NotFound {
			return apiError("WEB_ACCOUNT_REQUIRED")
		}
		if err != nil {
			return fmt.Errorf("read used WebAccount: %w", err)
		}
		var account WebAccount
		if err := doc.DataTo(&account); err != nil {
			return fmt.Errorf("decode used WebAccount: %w", err)
		}
		if err := checkLinkGeneration(account, binding.LinkGeneration); err != nil {
			return err
		}
		if err := checkPolicy(account, policy); err != nil {
			return err
		}
		if !linkUseIsDue(account, now) {
			return nil
		}
		if err := tx.Update(ref, []firestore.Update{{Path: "lastUsedAt", Value: now}}); err != nil {
			return fmt.Errorf("record WebAccount use: %w", err)
		}
		return nil
	})
	if err != nil {
		return WebAccount{}, fmt.Errorf("record use transaction: %w", err)
	}
	account, err := s.ReadAccount(ctx, uid)
	if err != nil {
		return WebAccount{}, err
	}
	if err := checkLinkGeneration(account, binding.LinkGeneration); err != nil {
		return WebAccount{}, err
	}
	return account, nil
}
