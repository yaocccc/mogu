//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestTerminalCheckpointFailurePausesNext(t *testing.T) {
	e := legacyQueueEdgeFixture(t)
	arm := daemon.InstallCheckpointFailure(e.s)
	m := openEdgePi(e)
	h := m.Session
	e.submit(h, e.pi, "first", "first", m.SelectionVersion, "accepted")
	e.await(t, "first", "completed")
	v := e.pick(h, e.cx, m.SelectionVersion)
	e.submit(h, e.cx, "transfer", "transfer", v, "accepted")
	e.await(t, "transfer", "completed")
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	e.submit(h, e.cx, "sent", "sent", v, "accepted")
	snap := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	e.submit(h, e.cx, "depends", "depends", v, "queued")
	arm()
	edgeAnswer(e.w, h, snap.Meta.Dialogs[0])
	e.await(t, "sent", "completed")
	meta := e.w.snapshot(h).Meta
	if !meta.QueuePaused || meta.Error != "history_checkpoint_unverified" || meta.SwitchState != "blocked" || e.op("depends").State != "queued" || e.cxCount(t, "turn/start") != 2 {
		t.Fatal(meta)
	}
}
