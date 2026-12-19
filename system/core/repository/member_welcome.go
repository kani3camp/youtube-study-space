package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ClaimMemberWelcome は、同じイベントに対し、投稿を試せる Bot を1つに絞る。
func (c *FirestoreControllerImplements) ClaimMemberWelcome(ctx context.Context, eventID string, expireAt time.Time) (bool, error) {
	digest := sha256.Sum256([]byte(eventID))
	ref := c.firestoreClient.Collection("member-welcome-claims").Doc(hex.EncodeToString(digest[:]))
	err := c.create(ctx, nil, ref, map[string]time.Time{"expireAt": expireAt})
	if status.Code(err) == codes.AlreadyExists {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim membership welcome: %w", err)
	}
	return true, nil
}
