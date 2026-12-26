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

type scopedTrustDialogBackend struct {
	*dialogBackend
	scope string
}

func (f *scopedTrustDialogBackend) DirectoryTrustScope(owner driver.Driver) string {
	if owner == f {
		return f.scope
	}
	return ""
}

func newDialogBackendKind(id, kind string) *trustDialogBackend {
	return &trustDialogBackend{newDialogBackend(id, kind)}
}

func TestDirectoryTrustRequiresDriverOptIn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fb := newDialogBackend("test", "codex")
	cfg := routeWireConfig(t, root, driver.Instance{
		ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready,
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

func TestScopedDirectoryTrustIsolatedWithinSingleDaemon(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	legacy := newDialogBackendKind("legacy", "codex")
	scoped := &scopedTrustDialogBackend{dialogBackend: newDialogBackend("scoped", "agy"), scope: "agy"}
	cfg := routeWireConfig(t, root,
		driver.Instance{ID: "legacy", Kind: "codex", Driver: legacy, Health: driver.Ready},
		driver.Instance{ID: "scoped", Kind: "agy", Driver: scoped, Health: driver.Ready},
	)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)

	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	var legacyRoute, scopedRoute string
	for _, r := range preview.Routes {
		switch r.BackendID {
		case "legacy":
			legacyRoute = r.RouteID
		case "scoped":
			scopedRoute = r.RouteID
		}
	}
	require.That(t, legacyRoute != "" && scopedRoute != "", preview.Routes)

	openSess := func(routeID, id string, fb *dialogBackend) (string, *dialogWriter) {
		o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: root, CreationID: id, RouteID: routeID})
		w.snapshot(o.Session.Session)
		return o.Session.Session, <-fb.opened
	}
	hLegacy, wLegacy := openSess(legacyRoute, "leg-1", legacy.dialogBackend)
	hScoped1, wScoped1 := openSess(scopedRoute, "scp-1", scoped.dialogBackend)
	hScoped2, wScoped2 := openSess(scopedRoute, "scp-2", scoped.dialogBackend)

	emit := func(fb *dialogBackend, wr *dialogWriter, id string) {
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
		require.NoError(t, fb.Emit(wr.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: id, Dialog: &d}))
	}
	emit(legacy.dialogBackend, wLegacy, "d-leg")
	emit(scoped.dialogBackend, wScoped1, "d-scp-1")
	emit(scoped.dialogBackend, wScoped2, "d-scp-2")

	dLeg := w.singleRouteDialog(hLegacy, 2*time.Second)
	dScp1 := w.singleRouteDialog(hScoped1, 2*time.Second)
	dScp2 := w.singleRouteDialog(hScoped2, 2*time.Second)
	require.That(t, dLeg.TrustDirectory == root && dScp1.TrustDirectory == root && dScp2.TrustDirectory == root, dLeg, dScp1, dScp2)

	// Granting trust on scoped session #1 must auto-approve pending scoped session #2
	// in the same cwd, and MUST NOT auto-approve the pending legacy session in the same cwd!
	reqID := w.send("session.dialog", proto.DialogResponse{
		Session: hScoped1, Dialog: dScp1.ID, BindingEpoch: &dScp1.BindingEpoch, TrustDirectory: true,
	})
	a1 := scoped.takeAnswer(t, "scoped #1 grant", "d-scp-1")
	require.That(t, a1.ID == "d-scp-1" && a1.ApproveOnce, a1)
	scoped.results <- nil
	require.That(t, w.wait(reqID, nil) == nil, "scoped trust grant failed")

	a2 := scoped.takeAnswer(t, "scoped #2 pending auto-approved", "d-scp-2")
	require.That(t, a2.ID == "d-scp-2" && a2.ApproveOnce, a2)
	scoped.results <- nil

	// Legacy session must NOT have received any automatic answer!
	select {
	case a := <-legacy.answers:
		t.Fatalf("legacy backend received unexpected cross-scope approval: %+v", a)
	case <-time.After(150 * time.Millisecond):
	}
	no := false
	legacy.results <- nil
	w.call("session.dialog", proto.DialogResponse{
		Session: hLegacy, Dialog: dLeg.ID, BindingEpoch: &dLeg.BindingEpoch, Confirmed: &no,
	}, nil)
	aLeg := legacy.takeAnswer(t, "legacy manual decline", "d-leg")
	require.That(t, aLeg.ID == "d-leg" && !aLeg.ApproveOnce && aLeg.Confirmed != nil && !*aLeg.Confirmed, aLeg)
}
