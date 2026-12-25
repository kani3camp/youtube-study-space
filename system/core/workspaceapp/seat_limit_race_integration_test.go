//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/internal/integrationtest"
)

// limitsReadBarrier は、着席制限のリストを読み終えた処理を、全員がそろうまで待たせる。
type limitsReadBarrier struct {
	*repository.FirestoreControllerImplements
	allRead *sync.WaitGroup
}

func (r limitsReadBarrier) ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx context.Context, seatID int, userID string, isMemberSeat bool) ([]repository.SeatLimitDoc, error) {
	limits, err := r.FirestoreControllerImplements.ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx, seatID, userID, isMemberSeat)
	r.allRead.Done()
	r.allRead.Wait()
	if err != nil {
		return nil, fmt.Errorf("read black list: %w", err)
	}
	return limits, nil
}

// 居座りチェックと本人のコマンドのように、同じ席の着席制限が同時に判定されて記録が2件できても、
// 次に席を指定したときの判定は1件のときと同じになる。期限が切れたら、2件とも掃除する。
func TestConcurrentlyRegisteredSeatLimitsDoNotBreakSeatCommands(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name         string
		user         chatUser
		prefix       string
		sitTooMuch   bool
		collection   string
		wantSeatID   int // 1番席を指定した後に座っている席。0 は未入室
		wantMinSeat  int // 続けて最小の空席を頼んだ後に座っている席
		isMemberSeat bool
	}{
		{name: "一般席の制限なし", user: chatViewer, prefix: "!", collection: repository.SeatLimitsWhiteList, wantSeatID: 1, wantMinSeat: 2},
		{name: "一般席の制限あり", user: chatViewer, prefix: "!", sitTooMuch: true, collection: repository.SeatLimitsBlackList, wantMinSeat: 2},
		{name: "メンバー席の制限なし", user: chatMember, prefix: "/", collection: repository.MemberSeatLimitsWhiteList, wantSeatID: 1, wantMinSeat: 2, isMemberSeat: true},
		{name: "メンバー席の制限あり", user: chatMember, prefix: "/", sitTooMuch: true, collection: repository.MemberSeatLimitsBlackList, wantMinSeat: 2, isMemberSeat: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newChatRoom(t)
			repo := r.repo.FirestoreControllerImplements
			if tt.sitTooMuch {
				r.mustSay(tt.user, tt.prefix+"1 min 200")
				r.now = r.now.Add(160 * time.Minute)
				r.mustSay(tt.user, "!out")
			}

			const checks = 2
			var allRead, done sync.WaitGroup
			allRead.Add(checks)
			limited, errs := make([]bool, checks), make([]error, checks)
			for i := range checks {
				now := r.now
				app := newRaceApp(limitsReadBarrier{repo, &allRead}, r.app.Configs.Constants, func() time.Time { return now })
				done.Go(func() {
					limited[i], errs[i] = app.CheckIfUserSittingTooMuchForSeat(ctx, tt.user.id, 1, tt.isMemberSeat)
				})
			}
			done.Wait()
			for i := range checks {
				require.NoError(t, errs[i])
				require.Equal(t, tt.sitTooMuch, limited[i])
			}
			require.Equal(t, checks, countDocsOfUser(t, repo, tt.collection, tt.user.id), "同時に登録した記録が重複していない")

			seatID := func() int {
				t.Helper()
				seats := seatsOfUser(t, repo, tt.user.id)
				if len(seats) == 0 {
					return 0
				}
				require.Len(t, seats, 1)
				return seats[0].SeatID
			}
			r.mustSay(tt.user, tt.prefix+"1")
			assert.Equal(t, tt.wantSeatID, seatID())
			r.mustSay(tt.user, tt.prefix+"0")
			assert.Equal(t, tt.wantMinSeat, seatID())

			r.now = r.now.Add(24 * time.Hour)
			require.NoError(t, r.app.OrganizeDBDeleteExpiredSeatLimits(ctx, tt.isMemberSeat))
			assert.Zero(t, countDocsOfUser(t, repo, tt.collection, tt.user.id))
		})
	}
}
