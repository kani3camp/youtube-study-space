package workspaceapp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessMessage_SeatNumberWithoutSpaceEntersThatSeat(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	posts := h.sendOK(t, "!5数学 m=60")

	require.Len(t, posts, 1)
	assert.Contains(t, posts[0], entryMessagePrefix)
	require.Len(t, h.createdSeats, 1)
	seat := h.createdSeats[0]
	assert.Equal(t, 5, seat.SeatID)
	assert.Equal(t, "数学", seat.WorkName)
	assert.Equal(t, 60.0, seat.Until.Sub(seat.EnteredAt).Minutes())
}

func TestProcessMessage_NumberWithTimeUnitDoesNotEnterOrReply(t *testing.T) {
	for _, message := range []string{"!5分", "!5min", "!5時間 数学", "!5番"} {
		t.Run(message, func(t *testing.T) {
			h := newSeatNumberHintHarness(t)

			assert.Empty(t, h.sendOK(t, message))
			assert.Empty(t, h.createdSeats)
		})
	}
}
