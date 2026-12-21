package mypage

import (
	"context"
	"crypto/subtle"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *FirestoreAuthStore) CreateSupport(ctx context.Context, id, previous string, value OAuthTransaction, environment string, now time.Time) error {
	if value.Purpose != "support" || value.Support == nil || !validSupportEnvironment(environment) || !validOpaque(value.Support.RequestRef) {
		return apiError("SUPPORT_CHALLENGE_INVALID")
	}
	ref, err := s.transactionRef(id)
	if err != nil {
		return err
	}
	err = s.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		request, err := readSupportRecord(tx, s.Client.Collection("support-requests").Doc(value.Support.RequestRef))
		if err != nil {
			return err
		}
		if err := checkSupportBinding(request, *value.Support, environment, now); err != nil {
			return err
		}
		var previousRef *firestore.DocumentRef
		if validOpaque(previous) {
			previousRef, err = s.transactionRef(previous)
			if err != nil {
				return err
			}
			old, err := s.readTransaction(tx, previousRef)
			if err != nil && errorCode(err) != "OAUTH_TRANSACTION_REQUIRED" {
				return err
			}
			if err != nil || !now.Before(old.ExpiresAt) || (old.Status != "pending" && old.Status != "channel_verified") {
				previousRef = nil
			}
		}
		if previousRef != nil {
			if err := tx.Update(previousRef, []firestore.Update{{Path: "status", Value: "failed"}}); err != nil {
				return fmt.Errorf("supersede support OAuth: %w", err)
			}
		}
		if err := tx.Create(ref, value); err != nil {
			return fmt.Errorf("create bound support OAuth: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("start bound support OAuth: %w", err)
	}
	return nil
}

func (s *FirestoreAuthStore) ConsumeSupport(ctx context.Context, id, confirmation string, policy Policy, environment, proofRef string, now time.Time) error {
	ref, err := s.transactionRef(id)
	if err != nil {
		return err
	}
	err = s.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		value, err := s.readTransaction(tx, ref)
		if err != nil {
			return err
		}
		if err := checkTransaction(value, now, "channel_verified"); err != nil {
			return err
		}
		if value.Purpose != "support" || value.Support == nil || !validOpaque(value.Support.RequestRef) || value.Support.Environment != environment {
			return apiError("SUPPORT_CHALLENGE_INVALID")
		}
		if subtle.ConstantTimeCompare([]byte(value.ConfirmationRef), []byte(confirmation)) != 1 {
			return apiError("OAUTH_TRANSACTION_CHANGED")
		}
		if value.PrivacyPolicyVersion != policy.Privacy || value.TermsVersion != policy.Terms {
			return apiError("POLICY_VERSION_OUTDATED")
		}
		requestRef := s.Client.Collection("support-requests").Doc(value.Support.RequestRef)
		request, err := readSupportRecord(tx, requestRef)
		if err != nil {
			return err
		}
		next, err := verifySupportRecord(request, *value.Support, value.Channel.ID, id, proofRef, now)
		if err != nil {
			return err
		}
		challenge := s.Client.Collection("support-challenges").Doc(request.ChallengeHash)
		indexes := []*firestore.DocumentRef{challenge}
		if next.Purpose == SupportDelete {
			if !supportOAuthWindowValid(next.AcceptedAt, value.CreatedAt, value.VerifiedAt, now, value.ExpiresAt) {
				return apiError("SUPPORT_CHALLENGE_INVALID")
			}
			indexes = append(indexes, s.Client.Collection("support-request-ids").Doc(digest(environment+":"+next.RequestID)))
		}
		for _, index := range indexes {
			if err := checkSupportIndex(tx, index, environment, requestRef.ID); err != nil {
				if status.Code(err) == codes.NotFound {
					return apiError("SUPPORT_CHALLENGE_INVALID")
				}
				return fmt.Errorf("check support verification index: %w", err)
			}
		}
		if next.Purpose == SupportDelete {
			verification := &supportDeleteVerification{
				Version: 1, OAuthStartedAt: value.CreatedAt, OAuthVerifiedAt: value.VerifiedAt, OAuthExpiresAt: value.ExpiresAt,
			}
			verification.Binding = verification.bindingFor(requestRef.ID, next)
			next.DeleteVerification = verification
			// 新形式の確認記録が欠落しても、旧形式の証跡として扱われないようにする。
			value.Support.ChallengeHash = ""
		}
		if err := tx.Delete(challenge); err != nil {
			return fmt.Errorf("consume support challenge: %w", err)
		}
		if err := tx.Set(requestRef, next); err != nil {
			return fmt.Errorf("record fresh support proof: %w", err)
		}
		value.Status = "consumed"
		value.ConsumedAt = now
		// 運用担当者が申請を閉じるまで、サポート記録は確認済み対象を保持する。
		// 本人確認後のOAuthチャンネルメタデータは不要になる。
		value.Channel = Channel{}
		value.ConfirmationRef = ""
		value.StateHash = ""
		if err := tx.Set(ref, value); err != nil {
			return fmt.Errorf("consume support OAuth: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("consume bound support proof: %w", err)
	}
	return nil
}
