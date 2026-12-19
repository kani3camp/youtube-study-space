//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// 期限切れの着席制限は、1回にリストごとに500件まで消し、残りは次の回に消す。
// 期限前の着席制限と、もう片方のルームの着席制限は消さない。
func TestOrganizeDBDeleteExpiredSeatLimitsCarriesBacklogOver(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	const backlog = 501
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	ctx := context.Background()

	type createFunc func(ctx context.Context, seatID int, userID string, createdAt, until time.Time, isMemberSeat bool) error
	for _, isMemberRoom := range []bool{false, true} {
		t.Run(fmt.Sprintf("メンバー席=%v", isMemberRoom), func(t *testing.T) {
			integrationtest.ResetFirestore(t)
			repo := integrationtest.NewFirestoreController(t)
			lists := []struct {
				create createFunc
				names  map[bool]string
			}{
				{repo.CreateSeatLimitInWHITEList, map[bool]string{false: repository.SeatLimitsWhiteList, true: repository.MemberSeatLimitsWhiteList}},
				{repo.CreateSeatLimitInBLACKList, map[bool]string{false: repository.SeatLimitsBlackList, true: repository.MemberSeatLimitsBlackList}},
			}
			for _, list := range lists {
				for i := range backlog {
					require.NoError(t, list.create(ctx, i+1, "expired", now.Add(-time.Hour), now.Add(-time.Second), isMemberRoom))
				}
				require.NoError(t, list.create(ctx, 1, "active", now.Add(-time.Hour), now.Add(time.Second), isMemberRoom))
				require.NoError(t, list.create(ctx, 1, "other-room", now.Add(-time.Hour), now.Add(-time.Second), !isMemberRoom))
			}
			// userIDs は collection に残っている着席制限の UserID を、期限切れの "expired" から順に返す。
			userIDs := func(collection string) []string {
				t.Helper()
				docs, err := repo.FirestoreClient().Collection(collection).OrderBy(repository.UntilDocProperty, firestore.Asc).Documents(ctx).GetAll()
				require.NoError(t, err)
				ids := make([]string, 0, len(docs))
				for _, doc := range docs {
					var limit repository.SeatLimitDoc
					require.NoError(t, doc.DataTo(&limit))
					ids = append(ids, limit.UserID)
				}
				return ids
			}
			requireRemaining := func(want ...string) {
				t.Helper()
				for _, list := range lists {
					require.Equal(t, want, userIDs(list.names[isMemberRoom]), list.names[isMemberRoom])
					require.Equal(t, []string{"other-room"}, userIDs(list.names[!isMemberRoom]), list.names[!isMemberRoom])
				}
			}
			app := newRaceApp(repo, raceConstants, func() time.Time { return now })

			require.NoError(t, app.OrganizeDBDeleteExpiredSeatLimits(ctx, isMemberRoom))
			requireRemaining("expired", "active")
			require.NoError(t, app.OrganizeDBDeleteExpiredSeatLimits(ctx, isMemberRoom))
			requireRemaining("active")
			assert.Empty(t, app.alerts.Alerts())
		})
	}
}
