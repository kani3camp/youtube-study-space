package mypage

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SaveMetadataは、リビジョンが完全一致する既存文書だけを更新する。
// 再試行可能なトランザクション内で外部APIを呼ばず、アカウントも再作成しない。
func (s *FirestoreAuthStore) SaveMetadata(ctx context.Context, uid string, expected WebAccount, channel Channel, policy Policy, now time.Time) (WebAccount, error) {
	if !youtubeChannelID.MatchString(uid) || channel.ID != uid || channel.DisplayName == "" || expected.Revision.IsZero() || expected.AccessCheckpoint == "" {
		return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE")
	}
	ref := s.Client.Collection("web-accounts").Doc(uid)
	err := s.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if s.MaintenanceEnabled {
			if err := transactionMaintenance(tx, s.Client); err != nil {
				return err
			}
		}
		if err := s.transactionAccess(tx, uid, expected.AccessCheckpoint); err != nil {
			return err
		}
		doc, err := tx.Get(ref)
		if status.Code(err) == codes.NotFound {
			return apiError("WEB_ACCOUNT_REQUIRED")
		}
		if err != nil {
			return fmt.Errorf("read metadata account: %w", err)
		}
		var current WebAccount
		if err := doc.DataTo(&current); err != nil {
			return fmt.Errorf("decode metadata account: %w", err)
		}
		if current.LinkGeneration != expected.LinkGeneration {
			return apiError("AUTH_REQUIRED")
		}
		if err := checkMetadataAccount(current, policy); err != nil {
			return err
		}
		if !doc.UpdateTime.Equal(expected.Revision) {
			return apiError("TEMPORARY_UNAVAILABLE")
		}
		if err := tx.Update(ref, []firestore.Update{{Path: "displayName", Value: channel.DisplayName}, {Path: "handle", Value: channel.Handle}, {Path: "avatarUrl", Value: channel.AvatarURL}, {Path: "metadataFetchedAt", Value: now}, {Path: "updatedAt", Value: now}}); err != nil {
			return fmt.Errorf("update public metadata: %w", err)
		}
		return nil
	})
	if err != nil {
		return WebAccount{}, fmt.Errorf("save public metadata: %w", err)
	}
	return s.readMetadataAccount(ctx, uid, expected, policy)
}

// ExpireMetadataは期限切れ公開メタデータと取得時刻を消去し、同意と本人情報を維持する。
// アカウント削除や、運用担当者によるプライバシー申請の実行には使わない。
func (s *FirestoreAuthStore) ExpireMetadata(ctx context.Context, uid string, expected WebAccount, policy Policy, now time.Time) (WebAccount, error) {
	cutoff := now.Add(-30 * 24 * time.Hour)
	return s.clearAccountMetadata(ctx, uid, expected, policy, &cutoff, now)
}

// ClearMissingMetadataは、正常なAPI応答を検証してチャンネル不在が確認できた場合だけ呼ぶ。
// 通信失敗・不正な形式・曖昧な結果では呼ばない。消す項目がなければ書き込まない。
func (s *FirestoreAuthStore) ClearMissingMetadata(ctx context.Context, uid string, expected WebAccount, policy Policy, now time.Time) (WebAccount, error) {
	return s.clearAccountMetadata(ctx, uid, expected, policy, nil, now)
}

func (s *FirestoreAuthStore) clearAccountMetadata(ctx context.Context, uid string, expected WebAccount, policy Policy, cutoff *time.Time, now time.Time) (WebAccount, error) {
	if !youtubeChannelID.MatchString(uid) || expected.Revision.IsZero() || expected.AccessCheckpoint == "" {
		return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE")
	}
	ref := s.Client.Collection("web-accounts").Doc(uid)
	err := s.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if s.MaintenanceEnabled {
			if err := transactionMaintenance(tx, s.Client); err != nil {
				return err
			}
		}
		if err := s.transactionAccess(tx, uid, expected.AccessCheckpoint); err != nil {
			return err
		}
		doc, err := tx.Get(ref)
		if status.Code(err) == codes.NotFound {
			return apiError("WEB_ACCOUNT_REQUIRED")
		}
		if err != nil {
			return fmt.Errorf("read expired metadata: %w", err)
		}
		var current WebAccount
		if err := doc.DataTo(&current); err != nil {
			return fmt.Errorf("decode expired metadata: %w", err)
		}
		if current.LinkGeneration != expected.LinkGeneration {
			return apiError("AUTH_REQUIRED")
		}
		if err := checkMetadataAccount(current, policy); err != nil {
			return err
		}
		if cutoff == nil && !metadataStored(doc) {
			// 不在を確かめるたびに空の文書を書き直さない。ほかの処理が先に消していた場合も消去済みとして扱う。
			return nil
		}
		if !doc.UpdateTime.Equal(expected.Revision) || (cutoff != nil && (current.MetadataFetchedAt.IsZero() || current.MetadataFetchedAt.After(*cutoff))) {
			return apiError("TEMPORARY_UNAVAILABLE")
		}
		if err := tx.Update(ref, metadataClearUpdates(now)); err != nil {
			return fmt.Errorf("expire public metadata: %w", err)
		}
		return nil
	})
	if err != nil {
		return WebAccount{}, fmt.Errorf("expire metadata: %w", err)
	}
	return s.readMetadataAccount(ctx, uid, expected, policy)
}

func (s *FirestoreAuthStore) readMetadataAccount(ctx context.Context, uid string, expected WebAccount, policy Policy) (WebAccount, error) {
	account, err := s.ReadAccount(ctx, uid)
	if err != nil {
		return WebAccount{}, err
	}
	if account.LinkGeneration != expected.LinkGeneration {
		return WebAccount{}, apiError("AUTH_REQUIRED")
	}
	if err := checkMetadataAccount(account, policy); err != nil {
		return WebAccount{}, err
	}
	if err := s.recheckMetadataAccess(ctx, uid, &account, expected.AccessCheckpoint); err != nil {
		return WebAccount{}, err
	}
	return account, nil
}

// metadataStoredは、公開メタデータの項目が1つでも残っていればtrueを返す。
// 保持期限の消去は値ではなく項目の有無で対象を選ぶため、値がゼロやnullの項目も残っているとみなす。
func metadataStored(doc *firestore.DocumentSnapshot) bool {
	data := doc.Data()
	for _, field := range metadataFields {
		if _, ok := data[field]; ok {
			return true
		}
	}
	return false
}

var metadataFields = [...]string{"displayName", "handle", "avatarUrl", "metadataFetchedAt"}

func metadataClearUpdates(now time.Time) []firestore.Update {
	updates := make([]firestore.Update, 0, len(metadataFields)+1)
	for _, field := range metadataFields {
		updates = append(updates, firestore.Update{Path: field, Value: firestore.Delete})
	}
	return append(updates, firestore.Update{Path: "updatedAt", Value: now.UTC()})
}
