//go:build linux

package daemon_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Only the trust fixtures simulate a driver that opts into directory trust.
type trustDialogBackend struct{ *dialogBackend }

func (f *trustDialogBackend) SupportsDirectoryTrust(owner driver.Driver) bool { return owner == f }

func newDialogBackendKind(id, kind string) *trustDialogBackend {
	return &trustDialogBackend{newDialogBackend(id, kind)}
}

func TestDirectoryTrustRequiresDriverOptIn(t *testing.T) {
	root := t.TempDir()
	fb := newDialogBackend("test", "codex")
	cfg := routeWireConfig(t, root, driver.Instance{
		ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready,
		Capabilities: driver.Capabilities{Approval: true},
	})
	f := fixture{}.serve(t, cfg)
	w := f.connect(t)
	h, writer := fb.openTrustSession(w, root, "manual")
	for _, id := range []string{"offer", "global"} {
		if id == "global" {
			writeJSON(t, filepath.Join(cfg.StateDir, proto.DaemonConfigFile), map[string]any{"trustAll": true})
		}
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: id, Dialog: &d}))
		shown := w.singleRouteDialog(h, 2*time.Second)
		require.That(t, shown.Title == id && shown.TrustDirectory == "", shown)
		v := proto.DialogResponse{Session: h, Dialog: shown.ID, BindingEpoch: &shown.BindingEpoch, TrustDirectory: true}
		w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
		no := false
		v.TrustDirectory, v.Confirmed = false, &no
		fb.results <- nil
		w.call(proto.MethodSessionDialog, v, nil)
		a := fb.takeAnswer(t, id)
		require.That(t, a.ID == id && !a.ApproveOnce && a.Confirmed != nil && !*a.Confirmed, a)
	}
}
