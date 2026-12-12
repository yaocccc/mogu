//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestReviewDefaultRouteWire(t *testing.T) {
	for _, tc := range []string{"second", "unavailable"} {
		t.Run(tc, func(t *testing.T) {
			cfg := richJourneyConfig(t, "pi")
			cfg.DefaultBackend = "cx"
			if tc == "unavailable" {
				cfg.BackendConfigs[1].Bin = filepath.Join(cfg.Cwd, "missing-bin")
			}
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			var pv proto.ModelsPreviewResult
			w.call("models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd}, &pv)
			if tc == "unavailable" {
				if pv.DefaultRoute != "" {
					t.Fatal("unavailable default silently replaced")
				}
				return
			}
			for _, r := range pv.Routes {
				if r.BackendID == "cx" && r.Available && pv.DefaultRoute == r.RouteID {
					return
				}
			}
			t.Fatal("models.preview did not return a route from the configured second instance")
		})
	}
}

func TestReviewMixedSessionList(t *testing.T) {
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: os.Getenv("CODEX_HOME")}
	var pv proto.ModelsPreviewResult
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: f.root}, &pv)
	var cx string
	for _, r := range pv.Routes {
		if r.BackendID == "cx" && r.Model == "codex-fixture" {
			cx = r.RouteID
		}
	}
	list := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 })
	id := list.Sessions[0].LogicalID
	var o proto.SessionOpened
	w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &o)
	h := o.Session.Session
	v := e.pick(h, cx, w.snapshot(h).Meta.SelectionVersion)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	e.submit(h, cx, "mixed-list", "native target input", v, "accepted")
	w.until(h, 4*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
	rows := discoveryList(w).Sessions
	if len(rows) != 1 || rows[0].LogicalID != id || rows[0].Session != h || rows[0].Status == "" || rows[0].Source != "mixed" || !strings.Contains(rows[0].FirstMessage, "turn 01") || strings.Contains(rows[0].FirstMessage, "Historical reference only;") {
		t.Fatal(rows)
	}
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, map[string]any{"logicalId": id, "force": true})
}

func reviewTwoPi(t *testing.T) (daemon.Config, [2]string) {
	t.Helper()
	cfg := richJourneyConfig(t, "pi")
	a := cfg.BackendConfigs[0]
	b := a
	b.ID = "other"
	b.Root = filepath.Join(cfg.Cwd, "other")
	cfg.BackendConfigs = []daemon.BackendConfig{a, b}
	first := filepath.Join(a.Root, "sessions", "project", "original.jsonl")
	second := filepath.Join(b.Root, "sessions", "project", "original.jsonl")
	if err := os.MkdirAll(filepath.Dir(second), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(second, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return cfg, [2]string{first, second}
}
func reviewSecondRow(t *testing.T, w *wire) proto.SessionSummary {
	t.Helper()
	l := discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		return len(l.Sessions) == 2 && discoveryStatus(l, "other").Complete
	})
	for _, s := range l.Sessions {
		if s.Source == "other" {
			return s
		}
	}
	t.Fatal(l)
	return proto.SessionSummary{}
}
func TestReviewSecondPiMutation(t *testing.T) {
	cfg, files := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	row := reviewSecondRow(t, w)
	if row.File != "" {
		t.Fatal(row)
	}
	before, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var o proto.SessionOpened
	w.call("session.open", proto.SessionOpenParams{LogicalID: row.LogicalID}, &o)
	w.forkFails(proto.CodeUnavailable, "unsupported_fork", o.Session.Session, "p1")
	p := proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "second root"}
	lease, err := rpc.AcquireSession(cfg.BackendConfigs[1].Root, files[1])
	if err != nil {
		t.Fatal(err)
	}
	if e := w.wait(w.send("sessions.rename", p), nil); e == nil {
		t.Fatal("lease bypass")
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	w.call("sessions.rename", p, nil)
	after, err := os.ReadFile(files[1])
	if err != nil || !bytes.Contains(after, []byte(`"name":"second root"`)) {
		t.Fatalf("missing native rename: %v", err)
	}
	if e := w.wait(w.send("sessions.delete", map[string]string{"file": files[1]}), nil); e == nil {
		t.Fatal("legacy file whitelist expanded")
	}
	w.call("sessions.delete", map[string]string{"logicalId": row.LogicalID}, nil)
	if _, err = os.Lstat(files[1]); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	after, err = os.ReadFile(files[0])
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("wrong root changed", err)
	}
}
func TestReviewPiScanReplacement(t *testing.T) {
	cfg, files := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	old := reviewSecondRow(t, w)
	raw, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(files[1], files[1]+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(files[1], raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(files[1]), "sibling.jsonl"), bytes.Replace(raw, []byte("e2e00000"), []byte("e2e11111"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	w.call("sessions.list", proto.SessionsListParams{Refresh: true}, nil)
	l := discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		return len(l.Sessions) == 4 && discoveryStatus(l, "other").Complete
	})
	marked := 0
	for _, r := range l.Sessions {
		want := "available"
		if r.LogicalID == old.LogicalID {
			marked++
			want = "storage_changed"
			if r.NativeDelete {
				t.Fatal("unavailable native member advertised delete", r)
			}
		}
		if r.Availability != want {
			t.Fatal(r)
		}
	}
	if marked != 1 {
		t.Fatal("old logical owner disappeared", marked)
	}
	for _, method := range []string{proto.MethodSessionsRename, proto.MethodSessionsDelete} {
		w.fails(proto.CodeUnavailable, method, map[string]any{"logicalId": old.LogicalID, "name": "wrong inode", "force": true})
	}
	again, err := os.ReadFile(files[1])
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatal("replacement was mutated", err)
	}
}
func TestReviewReadOnlyInstanceAlias(t *testing.T) {
	cfg := richJourneyConfig(t, "cx")
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	l := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 })
	id := l.Sessions[0].LogicalID
	var pv proto.ModelsPreviewResult
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd}, &pv)
	var oldRoute string
	for _, r := range pv.Routes {
		if r.BackendID == "cx" {
			oldRoute = r.RouteID
			break
		}
	}
	var opened proto.SessionOpened
	w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &opened)
	e := edgeFixture{fixture: f, w: w}
	v := e.pick(opened.Session.Session, oldRoute, opened.Session.SelectionVersion)
	stop()
	cfg.BackendConfigs[1].ID = "renamed"
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	l = discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		return discoveryStatus(l, "renamed").Complete && len(l.Sessions) == 1
	})
	r := l.Sessions[0]
	if r.LogicalID != id || r.Source != "renamed" || r.Availability != "available" || r.SelectedRoute != oldRoute || r.SelectionVersion != v {
		t.Fatal(r)
	}
	w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &opened)
	snap := w.snapshot(opened.Session.Session)
	if len(snap.Items) == 0 || !strings.Contains(snap.Items[0].Text, "turn 01") {
		t.Fatal("old logical ID lost source history")
	}
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd}, &pv)
	for _, r := range pv.Routes {
		if r.RouteID == oldRoute {
			t.Fatal("old selection remapped")
		}
	}
	var op proto.OperationStatus
	err := w.wait(w.send("session.submit", proto.SubmitParams{Session: opened.Session.Session, RouteID: oldRoute, ExpectedSelectionVersion: &v, OperationID: "stale-route", Text: "must not dispatch", Intent: "next"}), &op)
	if err == nil && op.State != "failed" && op.State != "rejected" {
		t.Fatal("old selection was accepted", op)
	}
}
