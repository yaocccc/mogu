package codex

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAutoNameNotificationOrigin(t *testing.T) {
	for _, order := range []string{"echoFirst", "ackFirst", "renameFirst", "renameThenEcho"} {
		t.Run(order, func(t *testing.T) {
			b := binding{d: &Driver{}, pendingTitle: "Generated", events: make(chan driver.Event, 4)}
			b.src.Key.ID = "thread"
			notify := func(name string) {
				t.Helper()
				body := []byte(`{"threadId":"thread","threadName":"` + name + `"}`)
				require.That(t, b.event(rpc.Event{Method: "thread/name/updated", Params: body}))
			}
			check := func(name string, fallback bool) {
				t.Helper()
				require.That(t, len(b.events) == 1, "expected exactly one name event", len(b.events))
				e := <-b.events
				require.That(t, e.Kind == driver.NameUpdated && e.Text == name && e.FallbackName == fallback, e)
			}
			switch order {
			case "echoFirst":
				notify("Generated")
			case "renameFirst":
				notify("Manual")
			case "renameThenEcho":
				notify("Manual")
				check("Manual", false)
				notify("Generated")
			}
			require.That(t, b.updateName("Generated", true))
			if order == "ackFirst" {
				notify("Generated")
			}
			if order != "renameFirst" {
				check("Generated", true)
				notify("Manual")
			}
			check("Manual", false)
			// A later native rename can reuse the generated text.
			notify("Generated")
			check("Generated", false)
		})
	}
}
