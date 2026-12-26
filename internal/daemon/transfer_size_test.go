package daemon

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestHandoffReasonOnlyKnownCodes(t *testing.T) {
	t.Parallel()
	for _, r := range []handoff.Reason{handoff.UnsafeCredentials, handoff.UnsafeText} {
		got := handoffReason(errors.Join(errors.New("private"), r))
		require.That(t, got == string(r), got)
	}
	require.That(t, handoffReason(handoff.ErrBudget) == proto.HandoffBudget &&
		handoffReason(errors.New("private")) == proto.HandoffUnverified, "incorrect fallback")
}
