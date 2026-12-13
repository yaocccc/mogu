//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Trust granted from any approval type covers every other supported type on
// the same writer: file, managed network (one-time only), command and
// permissions. Ordinary questions are not approvals and stay manual.
func TestCodexDirectoryTrustAcrossTypes(t *testing.T) {
	e, events := notifyFixture(t)
	config := filepath.Join(e.cxHome, "fixture.json")
	for i, requests := range [][]string{
		{"file", "network", "command", "permissions"},
		{"network", "file", "permissions", "command"},
		{"permissions", "command", "network", "file"},
	} {
		writeJSON(t, filepath.Join(e.root, "state", proto.DaemonConfigFile), map[string]any{})
		start := requests[0]
		writeJSON(t, config, map[string]any{"requests": requests, "pathPermissions": true})
		o := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "types-" + start, RouteID: e.cx})
		h := o.Session.Session
		m := e.w.snapshot(h).Meta
		e.submit(h, e.cx, "op-"+start, "trust from "+start, m.SelectionVersion, "accepted")
		events.next(t, "approval.required")
		d := e.w.until(h, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta.Dialogs[0]
		// Without native acceptForSession the host approval is a one-time confirm.
		require.That(t, d.TrustDirectory == e.root && d.Method == "confirm" && len(d.Options) == 0, start, d)
		e.w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, TrustDirectory: true}, nil)
		events.next(t, "turn.completed")
		e.await(t, "op-"+start, "completed")
		for _, kind := range requests {
			got := e.cxCount(t, kind+"-accepted")
			require.That(t, got == i+1, start, kind, got)
		}
		require.That(t, e.cxCount(t, "invalid-answer") == 0 && e.cxCount(t, "unexpected-answer") == 0 && e.cxCount(t, "command-session") == 0, "wrong native payload")
	}
}
