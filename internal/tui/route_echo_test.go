package tui

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// A routed next input into an existing transcript keeps its echo from the
// ACK until its native user item arrives, without counting older equal text.
func TestRoutedEchoBridgesAcceptedToNativeUser(t *testing.T) {
	setup := func(t *testing.T, state string) (*Model, *fakeDaemon, *tab) {
		m, d, x := boundFixture(t)
		x.snapshot.Meta.Intents = []string{"next", "steer"}
		x.snapshot.ItemBase = 10
		x.snapshot.Items = []view.Item{{ID: "u0", Role: "user", Text: "hello"}, {ID: "a0", Role: "assistant", Text: "hi"}}
		d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
			var p proto.SubmitParams
			_ = json.Unmarshal(f.Params, &p)
			return proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, RouteID: p.RouteID, Intent: p.Intent, State: state}, nil
		})
		x.editor.SetValue("hello")
		return m, d, x
	}
	users := func(x *tab) (n int) {
		for _, it := range x.items() {
			if it.Role == "user" && it.Text == "hello" {
				n++
			}
		}
		return
	}
	native := func(m *Model, x *tab) {
		x.snapshot.Items = append(x.snapshot.Items, view.Item{ID: "u1", Role: "user", Text: "hello"})
		m.snapshotChanged(x, false)
	}

	t.Run("native after ACK, older equal text paged in between", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		require.That(t, x.echo != nil && x.echo.acceptedOp != "" && users(x) == 2, "echo dropped at acceptance")
		x.snapshot.ItemBase = 9
		x.snapshot.Items = append([]view.Item{{ID: "u-old", Role: "user", Text: "hello"}}, x.snapshot.Items...)
		m.snapshotChanged(x, false)
		require.That(t, x.echo != nil && users(x) == 3, "older history settled the echo")
		native(m, x)
		require.That(t, x.echo == nil && users(x) == 3, "duplicated or missing user item")
	})

	t.Run("native before ACK", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		_ = m.send(false)() // the reply waits in the event queue
		native(m, x)
		require.That(t, x.echo == nil && users(x) == 2, "native-first send duplicated")
		select {
		case msg := <-m.conn.Events():
			drain(t, m, m.receive(msg))
		case <-time.After(2 * time.Second):
			t.Fatal("no submit reply")
		}
		require.That(t, x.echo == nil && users(x) == 2, "late ACK revived the echo")
	})

	t.Run("operation leaves pending without a native item", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		require.That(t, x.echo != nil, "no echo")
		m.reconcileOperations(x)
		require.That(t, x.echo == nil, "echo outlived its operation")
	})

	t.Run("window moved past the send point", func(t *testing.T) {
		m, _, x := setup(t, "accepted")
		drain(t, m, m.send(false))
		x.snapshot.ItemBase, x.snapshot.Items = 13, []view.Item{{ID: "a1", Role: "assistant", Text: "x"}}
		m.snapshotChanged(x, false)
		require.That(t, x.echo == nil, "echo kept past its window")
	})

	for _, state := range []string{"queued", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			m, _, x := setup(t, state)
			drain(t, m, m.send(false))
			require.That(t, x.echo == nil && users(x) == 1, "echo remained")
		})
	}

	t.Run("accepted steer", func(t *testing.T) {
		m, d, x := setup(t, "accepted")
		x.snapshot.Meta.Busy = true
		drain(t, m, m.send(false))
		var p proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &p)
		require.That(t, p.Intent == "steer" && x.echo == nil, "steer extended the echo")
	})
}
