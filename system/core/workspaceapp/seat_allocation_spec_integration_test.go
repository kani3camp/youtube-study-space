//go:build integration

package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
)

// REQ-ALLOC-001: 入室先の座席は空席でなければならない。
// 席番号なしの入室は、空席の一覧をトランザクションの外で読む。一覧が古く、選んだ席に先に人が座っていても、その人の席を上書きしない。
func TestSeatAllocationSpec_001_EnterRoomDoesNotOverwriteOccupiedSeat(t *testing.T) {
	r := newChatRoom(t)
	r.mustSay(chatViewer, "!info")
	for _, tc := range []struct {
		command      string
		isMemberSeat bool
		occupant     chatUser
	}{{"!1", false, chatGeneral}, {"/1", true, chatMember}} {
		r.mustSay(tc.occupant, tc.command)
		before := r.seatOf(tc.occupant)
		require.NotEmpty(t, before)
		seat, err := r.app.Repository.ReadSeat(context.Background(), nil, 1, tc.isMemberSeat)
		require.NoError(t, err)
		require.Equal(t, tc.occupant.id, seat.UserID)

		err = r.app.RunTransaction(context.Background(), func(ctx context.Context, tx *firestore.Transaction) error {
			_, err := r.app.enterRoom(ctx, tx, chatViewer.id, chatViewer.name, "", 1, tc.isMemberSeat, "", 60,
				repository.SeatAppearance{}, "", repository.WorkState, true, r.now, time.Time{}, time.Time{}, r.now, "synthetic-late-session")
			return err
		})

		require.Equal(t, codes.AlreadyExists, status.Code(err), err)
		require.Equal(t, before, r.seatOf(tc.occupant))
		require.Empty(t, r.seatOf(chatViewer))
	}
}
