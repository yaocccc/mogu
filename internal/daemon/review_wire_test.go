//go:build linux

package daemon_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReviewPreviewRouteOrderWire(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, offline, first string
	}{
		{"both ready", "", "pi"},
		{"first unavailable", "pi", "cx"},
		{"second unavailable", "cx", "pi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := edgeBackendConfig(t)
			for i, b := range cfg.BackendConfigs {
				if b.ID == tc.offline {
					cfg.BackendConfigs[i].Bin = filepath.Join(cfg.Cwd, "missing-bin")
				}
			}
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd})
			require.That(t, len(pv.Routes) > 0 && pv.Routes[0].BackendID == "pi", pv.Routes)
			first := slices.IndexFunc(pv.Routes, func(r proto.ModelRoute) bool { return r.Available })
			require.That(t, first >= 0 && pv.Routes[first].BackendID == tc.first && pv.Routes[first].RouteID != "", pv.Routes)
			hasSecond := slices.ContainsFunc(pv.Routes, func(r proto.ModelRoute) bool {
				return r.BackendID == "cx" && r.Available && r.RouteID != ""
			})
			require.That(t, hasSecond == (tc.offline != "cx"), pv.Routes)
		})
	}
}

func TestReviewHandoffSessionList(t *testing.T) {
	t.Parallel()
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: f.root})
	var cx string
	for _, r := range pv.Routes {
		if r.BackendID == "cx" && r.Model == "codex-fixture" {
			cx = r.RouteID
		}
	}
	list := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 })
	id := list.Sessions[0].LogicalID
	o := callResult[proto.SessionOpened](w, "session.open", proto.SessionOpenParams{LogicalID: id})
	h := o.Session.Session
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: "cx"})
	targetOpen := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "list-cx", Cwd: draft.Cwd, RouteID: cx}).Session
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	e.submit(targetOpen.Session, cx, "list", draft.Text+"native target input", "accepted")
	target := w.until(targetOpen.Session, 4*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
	require.That(t, len(w.snapshot(h).Meta.Dialogs) == 0, "target approval on source")
	rows := discoveryList(w).Sessions
	require.That(t, len(rows) == 2 && rows[0].LogicalID != rows[1].LogicalID, rows)
	for _, row := range rows {
		require.That(t, !strings.Contains(row.FirstMessage, "Historical reference only;"), row)
		if row.LogicalID == id {
			require.That(t, row.Session == "" && row.Status == "" && row.NativeID == o.Session.NativeID && row.Source == "pi" && strings.Contains(row.FirstMessage, "turn 01"), row)
		} else {
			require.That(t, row.LogicalID == target.LogicalID && row.Session == target.Session && row.Status != "" && row.Source == "cx", row)
		}
	}
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: target.LogicalID, DeleteAll: target.DeleteAll, Force: true})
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
	require.NoError(t, os.MkdirAll(filepath.Dir(second), 0700))
	raw, err := os.ReadFile(first)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(second, raw, 0600))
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
	t.Parallel()
	cfg, files := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	row := reviewSecondRow(t, w)
	require.That(t, row.File == "", row)
	before, err := os.ReadFile(files[0])
	require.NoError(t, err)
	o := callResult[proto.SessionOpened](w, "session.open", proto.SessionOpenParams{LogicalID: row.LogicalID})
	// The instances have duplicate native IDs. A declared fork must stay
	// in the selected root and expose only a logical handle for the child.
	child := w.forked(o.Session.Session, "p1")
	require.That(t, child.File == "" && child.ParentFile == "" && child.LogicalID != "" &&
		child.LogicalID != row.LogicalID && child.ParentLogicalID == row.LogicalID && child.Turn == 1, child)
	children := func(source string) []string {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(filepath.Dir(source), "*.jsonl"))
		require.NoError(t, err)
		return slices.DeleteFunc(paths, func(path string) bool { return path == source })
	}
	require.That(t, len(children(files[0])) == 0, "fork wrote to the first instance")
	paths := children(files[1])
	require.That(t, len(paths) == 1, paths)
	head, _ := readFork(t, paths[0])
	require.That(t, head.ID == child.NativeID && head.ParentSession == files[1] &&
		head.Fork.SourceID == o.Session.NativeID && head.Fork.UserEntryID == "p1", head, child)
	original, err := os.ReadFile(files[1])
	require.NoError(t, err)
	p := proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "second root"}
	w.call("sessions.rename", p, nil)
	after, err := os.ReadFile(files[1])
	require.That(t, err == nil && bytes.Equal(after, original) && w.snapshot(o.Session.Session).Meta.Name == p.Name, "alias changed native history", err)
	require.That(t, w.wait(w.send("sessions.delete", map[string]string{"file": files[1]}), nil) != nil, "legacy file whitelist expanded")
	w.call("sessions.delete", map[string]string{"logicalId": row.LogicalID}, nil)
	_, err = os.Lstat(files[1])
	require.That(t, os.IsNotExist(err), err)
	after, err = os.ReadFile(files[0])
	require.That(t, err == nil && bytes.Equal(before, after), "wrong root changed", err)
}
func TestReviewPiScanReplacement(t *testing.T) {
	t.Parallel()
	cfg, files := reviewTwoPi(t)
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	old := reviewSecondRow(t, w)
	raw, err := os.ReadFile(files[1])
	require.NoError(t, err)
	require.NoError(t, os.Rename(files[1], files[1]+".old"))
	require.NoError(t, os.WriteFile(files[1], raw, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(files[1]), "sibling.jsonl"), bytes.Replace(raw, []byte("e2e00000"), []byte("e2e11111"), 1), 0600))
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
			require.That(t, !r.NativeDelete, "unavailable native member advertised delete", r)
		}
		require.That(t, r.Availability == want, r)
	}
	require.That(t, marked == 1, "old logical owner disappeared", marked)
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: old.LogicalID, Name: "old session"}, nil)
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: old.LogicalID, Force: true})
	again, err := os.ReadFile(files[1])
	require.That(t, err == nil && bytes.Equal(raw, again), "replacement was mutated", err)
}
func TestReviewReadOnlyInstanceAlias(t *testing.T) {
	t.Parallel()
	cfg := richJourneyConfig(t, "cx")
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	l := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 })
	id := l.Sessions[0].LogicalID
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd})
	var oldRoute string
	for _, r := range pv.Routes {
		if r.BackendID == "cx" {
			oldRoute = r.RouteID
			break
		}
	}
	opened := callResult[proto.SessionOpened](w, "session.open", proto.SessionOpenParams{LogicalID: id})
	stop()
	cfg.BackendConfigs[1].ID = "renamed"
	f, _ = recoveryDaemon(t, cfg)
	w = recoveryPeer(t, f)
	l = discoveryWait(t, w, func(l proto.SessionsListResult) bool {
		return discoveryStatus(l, "renamed").Complete && len(l.Sessions) == 1
	})
	r := l.Sessions[0]
	require.That(t, r.LogicalID == id && r.Source == "renamed" && r.Availability == "available", r)
	w.call("session.open", proto.SessionOpenParams{LogicalID: id}, &opened)
	snap := w.snapshot(opened.Session.Session)
	require.That(t, len(snap.Items) != 0 && strings.Contains(snap.Items[0].Text, "turn 01"), "old logical ID lost source history")
	w.call("models.preview", proto.ModelsPreviewParams{Cwd: cfg.Cwd}, &pv)
	for _, r := range pv.Routes {
		require.That(t, r.RouteID != oldRoute, "old route remapped")
	}
	var op proto.OperationStatus
	err := w.wait(w.send("session.submit", proto.SubmitParams{Session: opened.Session.Session, RouteID: oldRoute, OperationID: "stale-route", Text: "must not dispatch", Intent: "next"}), &op)
	require.That(t, err != nil || op.State == "failed" || op.State == "rejected", "old route was accepted", op)
}
