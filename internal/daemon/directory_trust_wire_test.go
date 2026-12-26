//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Only the trust fixtures simulate a driver that opts into Mogu approval trust.
type trustDialogBackend struct {
	*dialogBackend
	scope string
}

func (f *trustDialogBackend) DirectoryTrustScope(owner driver.Driver) string {
	if owner == f {
		return f.scope
	}
	return ""
}

func newDialogBackendKind(id, kind string) *trustDialogBackend {
	return &trustDialogBackend{dialogBackend: newDialogBackend(id, kind), scope: kind}
}

func TestApprovalTrustRequiresDriverOptIn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fb := newDialogBackend("test", "codex")
	cfg := routeWireConfig(t, root, driver.Instance{
		ID: "test", Kind: "codex", Driver: fb, Health: driver.Ready,
	})
	f := fixture{}.serve(t, cfg)
	w := f.connect(t)
	h, writer := fb.openTrustSession(w, root, "manual")
	for _, id := range []string{"offer", "global", "scoped"} {
		switch id {
		case "global":
			writeJSON(t, filepath.Join(cfg.StateDir, proto.DaemonConfigFile), map[string]any{"trustAll": true})
		case "scoped":
			writeJSON(t, filepath.Join(cfg.StateDir, proto.DaemonConfigFile), map[string]any{
				"backendTrust": map[string]any{"codex": map[string]any{"trustAll": true}},
			})
		}
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
		require.NoError(t, fb.Emit(writer.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "turn", ItemID: id, Dialog: &d}))
		shown := w.singleRouteDialog(h, 2*time.Second)
		require.That(t, shown.Title == id && !shown.TrustSession, shown)
		v := proto.DialogResponse{Session: h, Dialog: shown.ID, BindingEpoch: &shown.BindingEpoch, TrustSession: true}
		w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, v)
		no := false
		v.TrustSession, v.Confirmed = false, &no
		fb.results <- nil
		w.call(proto.MethodSessionDialog, v, nil)
		a := fb.takeAnswer(t, id)
		require.That(t, a.ID == id && !a.ApproveOnce && a.Confirmed != nil && !*a.Confirmed, a)
	}
}

func TestTieredTrustAndSessionIsolationWithinSingleDaemon(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	child := filepath.Join(root, "child")
	require.NoError(t, os.Mkdir(child, 0o700))
	codexFB := newDialogBackendKind("cx", "codex")
	agyFB := newDialogBackendKind("ag", "agy")
	cfg := routeWireConfig(t, root,
		driver.Instance{ID: "cx", Kind: "codex", Driver: codexFB, Health: driver.Ready},
		driver.Instance{ID: "ag", Kind: "agy", Driver: agyFB, Health: driver.Ready},
	)
	cfgPath := filepath.Join(cfg.StateDir, proto.DaemonConfigFile)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)

	preview := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	var cxRoute, agRoute string
	for _, r := range preview.Routes {
		switch r.BackendID {
		case "cx":
			cxRoute = r.RouteID
		case "ag":
			agRoute = r.RouteID
		}
	}
	require.That(t, cxRoute != "" && agRoute != "", preview.Routes)

	openSess := func(routeID, cwd, id string, fb *dialogBackend) (string, *dialogWriter) {
		o := callResult[proto.SessionOpened](w, "session.new", proto.SessionNewParams{Cwd: cwd, RouteID: routeID})
		w.snapshot(o.Session.Session)
		return o.Session.Session, <-fb.opened
	}
	hCx, wCx := openSess(cxRoute, root, "cx-1", codexFB.dialogBackend)
	hAg1, wAg1 := openSess(agRoute, root, "ag-1", agyFB.dialogBackend)
	hAg2, wAg2 := openSess(agRoute, root, "ag-2", agyFB.dialogBackend)
	hAgChild, wAgChild := openSess(agRoute, child, "ag-child", agyFB.dialogBackend)

	emit := func(fb *dialogBackend, wr *dialogWriter, id string) {
		d := driver.Dialog{ID: id, Title: id, Method: "confirm", ApprovalType: "commandExecution", CanApproveOnce: true}
		require.NoError(t, fb.Emit(wr.Binding, driver.Event{Kind: driver.ApprovalRequested, TurnID: "t1", ItemID: id, Dialog: &d}))
	}
	approveManual := func(fb *dialogBackend, h, id string, ok bool) {
		t.Helper()
		d := w.singleRouteDialog(h, 2*time.Second)
		require.That(t, d.Title == id && d.TrustSession, d)
		fb.results <- nil
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &ok,
		}, nil)
		a := fb.takeAnswer(t, id, id)
		require.That(t, a.ID == id && !a.ApproveOnce && a.Confirmed != nil && *a.Confirmed == ok, a)
	}
	expectAuto := func(fb *dialogBackend, id string) {
		t.Helper()
		a := fb.takeAnswer(t, "expected auto-approval", id)
		require.That(t, a.ID == id && a.ApproveOnce, a)
		fb.results <- nil
	}

	// 1. Session trust on ag-1 auto-approves ag-1's pending + future requests ONLY,
	//    never ag-2 (same backend & cwd) and never cx-1 (same cwd), and does not write mogud.json.
	emit(codexFB.dialogBackend, wCx, "s1-cx")
	emit(agyFB.dialogBackend, wAg1, "s1-ag1-a")
	emit(agyFB.dialogBackend, wAg1, "s1-ag1-b")
	emit(agyFB.dialogBackend, wAg2, "s1-ag2")
	ag1Pair := w.until(hAg1, 2*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 }).Meta.Dialogs
	require.That(t, ag1Pair[0].TrustSession && ag1Pair[1].TrustSession, ag1Pair)
	dCx := w.singleRouteDialog(hCx, 2*time.Second)
	dAg2 := w.singleRouteDialog(hAg2, 2*time.Second)
	require.That(t, dCx.TrustSession && dAg2.TrustSession, dCx, dAg2)

	reqID := w.send("session.dialog", proto.DialogResponse{
		Session: hAg1, Dialog: ag1Pair[0].ID, BindingEpoch: &ag1Pair[0].BindingEpoch, TrustSession: true,
	})
	expectAuto(agyFB.dialogBackend, "s1-ag1-a")
	require.That(t, w.wait(reqID, nil) == nil, "session trust grant failed")
	expectAuto(agyFB.dialogBackend, "s1-ag1-b")
	// Future request on ag-1 also auto-approves.
	emit(agyFB.dialogBackend, wAg1, "s1-ag1-c")
	expectAuto(agyFB.dialogBackend, "s1-ag1-c")
	// Neither ag-2 nor cx-1 received an automatic answer.
	select {
	case a := <-agyFB.answers:
		t.Fatalf("ag-2 received unexpected session-trust approval: %+v", a)
	case a := <-codexFB.answers:
		t.Fatalf("cx-1 received unexpected session-trust approval: %+v", a)
	case <-time.After(150 * time.Millisecond):
	}
	_, statErr := os.Stat(cfgPath)
	require.That(t, os.IsNotExist(statErr), "session trust must not write mogud.json", statErr)
	approveManual(agyFB.dialogBackend, hAg2, "s1-ag2", false)
	approveManual(codexFB.dialogBackend, hCx, "s1-cx", false)

	// 2. Global trustAll: true has highest precedence: overrides backendTrust.*.trustAll: false
	//    across ALL opted-in backends and ALL directories (including child).
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           true,
		"trustedDirectories": []string{},
		"backendTrust": map[string]any{
			"codex": map[string]any{"trustAll": false, "trustedDirectories": []string{}},
			"agy":   map[string]any{"trustAll": false, "trustedDirectories": []string{}},
		},
	})
	emit(codexFB.dialogBackend, wCx, "g-cx")
	expectAuto(codexFB.dialogBackend, "g-cx")
	emit(agyFB.dialogBackend, wAg2, "g-ag2")
	expectAuto(agyFB.dialogBackend, "g-ag2")
	emit(agyFB.dialogBackend, wAgChild, "g-ag-child")
	expectAuto(agyFB.dialogBackend, "g-ag-child")

	// 3. Global trustedDirectories covers ALL opted-in backends on exact cwd, never child.
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           false,
		"trustedDirectories": []string{root},
		"backendTrust": map[string]any{
			"codex": map[string]any{"trustAll": false},
			"agy":   map[string]any{"trustAll": false},
		},
	})
	emit(codexFB.dialogBackend, wCx, "gdir-cx")
	expectAuto(codexFB.dialogBackend, "gdir-cx")
	emit(agyFB.dialogBackend, wAg2, "gdir-ag2")
	expectAuto(agyFB.dialogBackend, "gdir-ag2")
	emit(agyFB.dialogBackend, wAgChild, "gdir-ag-child")
	approveManual(agyFB.dialogBackend, hAgChild, "gdir-ag-child", false)

	// 4. Backend-level backendTrust.agy.trustAll covers agy (including child), NOT codex.
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           false,
		"trustedDirectories": []string{},
		"backendTrust": map[string]any{
			"codex": map[string]any{"trustAll": false, "trustedDirectories": []string{}},
			"agy":   map[string]any{"trustAll": true, "trustedDirectories": []string{}},
		},
	})
	emit(agyFB.dialogBackend, wAgChild, "b-ag-child")
	expectAuto(agyFB.dialogBackend, "b-ag-child")
	emit(codexFB.dialogBackend, wCx, "b-cx-manual")
	approveManual(codexFB.dialogBackend, hCx, "b-cx-manual", false)

	// 5. Backend-level backendTrust.codex.trustAll covers codex, NOT agy (ag-2 stays manual,
	//    while ag-1 still keeps its in-memory session trust!).
	writeJSON(t, cfgPath, map[string]any{
		"trustAll":           false,
		"trustedDirectories": []string{},
		"backendTrust": map[string]any{
			"codex": map[string]any{"trustAll": true, "trustedDirectories": []string{}},
			"agy":   map[string]any{"trustAll": false, "trustedDirectories": []string{}},
		},
	})
	emit(codexFB.dialogBackend, wCx, "b-cx-auto")
	expectAuto(codexFB.dialogBackend, "b-cx-auto")
	emit(agyFB.dialogBackend, wAg2, "b-ag2-manual")
	approveManual(agyFB.dialogBackend, hAg2, "b-ag2-manual", false)
	emit(agyFB.dialogBackend, wAg1, "b-ag1-session")
	expectAuto(agyFB.dialogBackend, "b-ag1-session")
}
