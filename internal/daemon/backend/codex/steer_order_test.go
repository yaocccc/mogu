package codex

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// No client is installed: a stale target must return without emitting RPC.
func TestStopOperationNeverRetargets(t *testing.T) {
	for _, tc := range []struct {
		id, turn string
		b        *binding
	}{
		{"old", "one", &binding{active: "two"}},
		{"old", "", &binding{operation: "new", sending: true, active: "two"}},
		{"old", "", &binding{operation: "old", sending: true, ended: "one", endedBeforeSend: "zero"}},
	} {
		if err := tc.b.StopOperation(t.Context(), tc.id, tc.turn); !errors.Is(err, driver.ErrBusy) {
			t.Fatal(err)
		}
	}
}
