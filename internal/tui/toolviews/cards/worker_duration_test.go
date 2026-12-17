// Ported from pi-goui internal/extensions/toolrender/cards/worker_duration_test.go.

package cards

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestWorkerDurationWholeSeconds(t *testing.T) {
	for _, tc := range []struct {
		elapsed float64
		want    string
	}{
		{0, "0s"}, {400, "0s"}, {900, "1s"}, {10400, "10s"}, {11900, "12s"}, {59900, "1m0s"}, {62300, "1m2s"},
	} {
		got := WorkerDuration(WorkerCard{Started: 1000, Finished: 1000 + tc.elapsed}, 0)
		require.Thatf(t, got == tc.want, "duration %v = %q, want %q", tc.elapsed, got, tc.want)
	}
	require.That(t, WorkerDuration(WorkerCard{}, 12000) == "", "missing timestamps fabricated duration")
}
