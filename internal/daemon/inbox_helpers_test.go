package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func inboxItems(w *wire) []proto.InboxItem {
	w.t.Helper()
	v := callResult[proto.SessionsLive](w, proto.MethodSessionsLive, nil)
	require.That(w.t, v.Inbox != nil && v.Inbox.Items != nil, "missing inbox")
	return v.Inbox.Items
}

// operations.get can see the committed receipt before the actor publishes
// the new list. Wait only for the transition, then assert exact content.
func awaitInbox(t *testing.T, w *wire, kind string) []proto.InboxItem {
	t.Helper()
	var rows []proto.InboxItem
	waitFor(t, 3*time.Second, "publish inbox "+kind, func() bool {
		rows = inboxItems(w)
		return len(rows) == 1 && rows[0].Kind == kind
	})
	return rows
}
