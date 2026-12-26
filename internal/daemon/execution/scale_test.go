package execution_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

// Reuse the very same native identity. A stale approval and terminal event
// arrive with larger sequence numbers than a genuine event from the new writer.
func TestMultiBackendLateEventsReusedWriter(t *testing.T) {
	t.Parallel()
	f := drivertest.New(drivertest.Config{})
	ch := make(chan driver.Event, 8)
	r := registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return &probeBinding{Binding: b, events: ch, source: b.Source()}
	}})
	var c execution.Controller
	old := open(t, &c, r, 41)
	src := old.Source()
	require.NoError(t, old.Close())
	s, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Resume: &src.Key, Epoch: 42})
	require.NoError(t, err)
	defer s.Close()
	now := s.Source()
	require.That(t, src.Key == now.Key && src.Epoch != now.Epoch, src, now)
	ch <- driver.Event{Source: src, Seq: 80, Kind: driver.ApprovalRequested, ItemID: "reused"}
	ch <- driver.Event{Source: src, Seq: 81, Kind: driver.TurnEnded, TurnID: "run"}
	ch <- driver.Event{Source: now, Seq: 1, Kind: driver.MessageUpdated, ItemID: "valid"}
	select {
	case e := <-s.Events():
		require.That(t, e.Source == now && e.Seq == 1 && e.ItemID == "valid" && e.Kind == driver.MessageUpdated, "stale event escaped", e)
	case <-time.After(time.Second):
		t.Fatal("old sequence suppressed new writer")
	}
}
