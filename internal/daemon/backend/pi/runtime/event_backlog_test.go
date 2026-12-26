package runtime

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestEventBacklogFIFOAndBudgetRelease(t *testing.T) {
	t.Parallel()
	var q eventBacklog[int]
	next := 0
	for round := 0; round < 30; round++ {
		for i := 0; i < 300; i++ {
			q.append(next, i)
			next++
		}
		// Leave a changing prefix to exercise wraparound and growth.
		for i := 0; i < 200; i++ {
			want := round*200 + i
			got := q.first()
			require.Thatf(t, got == want, "FIFO: got %d, want %d", got, want)
			q.remove()
		}
	}
	for want := 6000; want < next; want++ {
		got := q.first()
		require.Thatf(t, got == want, "tail: got %d, want %d", got, want)
		q.remove()
	}
	require.Thatf(t, q.count == 0 && q.bytes == 0 && q.items == nil, "drained queue retained memory: %+v", q)
}
