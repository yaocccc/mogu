//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestNativeDeleteByOwningPiRoot(t *testing.T) {
	e, m := controllerPi(t) // primary Pi (file), secondary Pi (logical ID), and Codex
	var models proto.ModelsPreviewResult
	e.w.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root}, &models)
	for _, source := range []string{"secondary", "pi", "cx"} {
		var info proto.SessionInfo
		if source == "secondary" {
			e.submit(m.Session, e.pi, "wake-secondary", "hello", m.SelectionVersion, "accepted")
			e.await(t, "wake-secondary", "completed")
			info = e.w.snapshot(m.Session).Meta.SessionInfo
		} else {
			var route string
			for _, r := range models.Routes {
				if r.BackendID == source {
					route = r.RouteID
					break
				}
			}
			if route == "" {
				t.Fatal("missing route", source)
			}
			var opened proto.SessionOpened
			e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-" + source, RouteID: route}, &opened)
			info = opened.Session
			if source == "pi" {
				e.submit(info.Session, route, "save-primary", "hello", info.SelectionVersion, "accepted")
				e.await(t, "save-primary", "completed")
			}
		}
		check := func(file string, flag bool) {
			t.Helper()
			if (file != "") != (source == "pi") || flag != (source == "secondary") {
				t.Fatalf("%s: file=%q nativeDelete=%v", source, file, flag)
			}
		}
		check(info.File, info.NativeDelete)
		found := false
		for _, row := range liveList(e.w) {
			if row.LogicalID == info.LogicalID {
				check(row.File, row.NativeDelete)
				found = true
			}
		}
		if !found {
			t.Fatal("no live SessionInfo for", source)
		}
		waitFor(t, 5*time.Second, "listed logical session: "+source, func() bool {
			var ls proto.SessionsListResult
			e.w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: e.root}, &ls)
			for _, row := range ls.Sessions {
				if row.LogicalID == info.LogicalID {
					check(row.File, row.NativeDelete)
					return true
				}
			}
			return false
		})
		e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: info.Session, Force: true}, nil)
	}
}

func TestDeleteAllCodexCold(t *testing.T) {
	cfg := richJourneyConfig(t, "cx")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
	if row.DeleteAll == "" || row.NativeDelete || row.File != "" {
		t.Fatal(row)
	}
	del := proto.SessionsDeleteParams{LogicalID: row.LogicalID}
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	del.DeleteAll = "stale"
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	del.DeleteAll = row.DeleteAll
	file := filepath.Join(e.cxHome, "fixture-threads", row.NativeID+".json")
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{"unavailable": []string{"thread/delete"}})
	if err := w.wait(w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "hide_only" {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil || len(discoveryList(w).Sessions) != 1 {
		t.Fatal(err)
	}
	writeJSON(t, config, map[string]any{})
	w.call(proto.MethodSessionsDelete, del, nil)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if e.cxCount(t, "thread/delete") != 1 || e.cxCount(t, "thread/resume")+e.cxCount(t, "create") != 0 {
		t.Fatal("unexpected Codex calls")
	}
	for _, hidden := range []bool{false, true} {
		var ls proto.SessionsListResult
		w.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden}, &ls)
		if len(ls.Sessions) != 0 {
			t.Fatal(ls)
		}
	}
}

func TestCodexDeleteRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, message, reason string
		code                  int
	}{
		{"fork", "cannot delete thread private: forked history still references it", "delete_referenced", -32602},
		{"attached", "cannot delete thread while attached thread private exists; delete the attached thread first", "delete_referenced", -32602},
		{"other", "private", "", -32602},
		{"internal", "failed to delete thread state: private", "delete_unknown", -32603},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := richJourneyConfig(t, "cx")
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
			row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"deleteError": map[string]any{"code": tc.code, "message": tc.message}})
			del := proto.SessionsDeleteParams{LogicalID: row.LogicalID, DeleteAll: row.DeleteAll}
			err := w.wait(w.send(proto.MethodSessionsDelete, del), nil)
			if err == nil || err.Reason != tc.reason || strings.Contains(err.Message, "private") {
				t.Fatal(err)
			}
			if tc.reason == "" && (err.Code != proto.CodeBackend || !strings.Contains(err.Message, "thread/delete")) {
				t.Fatal("missing failed RPC name", err)
			}
			if e.cxCount(t, "thread/delete") != 1 || len(discoveryList(w).Sessions) != 1 {
				t.Fatal("retried deletion or hid the conversation")
			}
		})
	}
}

func TestDeleteAllMixed(t *testing.T) {
	for _, partial := range []bool{false, true} {
		name := "complete"
		if partial {
			name = "interrupted"
		}
		t.Run(name, func(t *testing.T) { deleteMixed(t, partial) })
	}
}

func deleteMixed(t *testing.T, partial bool) {
	e := queueEdgeFixture(t)
	var o proto.SessionOpened
	e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx", RouteID: e.cx}, &o)
	h := o.Session.Session
	e.submit(h, e.cx, "first", "hello", o.Session.SelectionVersion, "accepted")
	e.await(t, "first", "completed")
	m := e.w.snapshot(h).Meta
	if m.DeleteAll == "" {
		t.Fatal("no Codex confirmation")
	}
	v := e.pick(h, e.pi, m.SelectionVersion)
	e.submit(h, e.pi, "second", "world", v, "accepted")
	e.await(t, "second", "completed")
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll}
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	m = e.w.snapshot(h).Meta
	if m.DeleteAll == "" || m.DeleteAll == del.DeleteAll || m.File != "" {
		t.Fatal("mixed confirmation", m.SessionInfo)
	}
	del.DeleteAll = m.DeleteAll
	rows := discoveryList(e.w).Sessions
	if len(rows) != 1 || rows[0].DeleteAll != del.DeleteAll {
		t.Fatal(rows)
	}
	files := edgeFileSet(t, filepath.Join(e.agent, "sessions"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"unavailable": []string{"thread/delete"}})
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "hide_only" {
		t.Fatal(err)
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	lease, err := rpc.AcquireSession(e.agent, files[0])
	if err != nil {
		t.Fatal(err)
	}
	e.w.fails(proto.CodeReadOnly, proto.MethodSessionsDelete, del)
	if e.cxCount(t, "thread/delete") != 0 {
		t.Fatal("Codex deleted before all locks were held")
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if partial {
		gate := filepath.Join(e.cxHome, "hold-delete")
		writeJSON(t, gate, true)
		request := e.w.send(proto.MethodSessionsDelete, del)
		waitFor(t, 3*time.Second, "Codex delete in flight", func() bool { return e.cxCount(t, "thread/delete") == 1 })
		// Simulate an independent Pi writing after preflight. The digest
		// check must preserve this file even after the Codex reply.
		f, err := os.OpenFile(files[0], os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(`{"type":"custom","id":"late"}` + "\n"); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if err = os.Remove(gate); err != nil {
			t.Fatal(err)
		}
		if err := e.w.wait(request, nil); err == nil || err.Reason != "delete_partial" {
			t.Fatal(err)
		}
		rows = discoveryList(e.w).Sessions
		if len(rows) != 1 || rows[0].DeleteAll == "" || rows[0].DeleteAll == del.DeleteAll {
			t.Fatal(rows)
		}
		e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
		del.DeleteAll = rows[0].DeleteAll
	}
	e.w.call(proto.MethodSessionsDelete, del, nil)
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if e.cxCount(t, "thread/delete") != 1 || len(edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))) != 0 || len(discoveryList(e.w).Sessions) != 0 {
		t.Fatal("incomplete mixed deletion")
	}
}

func TestDeleteAllUnverifiedHandoff(t *testing.T) {
	for _, mode := range []string{"live", "restart", "checkpoint_failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_PI_SYSTEM", "unverified")
			e := queueEdgeFixture(t)
			arm := daemon.InstallCheckpointFailure(e.s)
			var o proto.SessionOpened
			e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx", RouteID: e.cx}, &o)
			h := o.Session.Session
			e.submit(h, e.cx, "first", "hello", o.Session.SelectionVersion, "accepted")
			e.await(t, "first", "completed")
			v := e.pick(h, e.pi, o.Session.SelectionVersion)
			if mode == "checkpoint_failure" {
				arm()
			}
			e.submit(h, e.pi, "second", "world", v, "accepted")
			e.await(t, "second", "completed")
			m := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
				for _, item := range s.Items {
					if item.HistoryGap == "handoff_unverified" {
						return s.Meta.ReadOnly && s.Meta.DeleteAll != ""
					}
				}
				return false
			}).Meta
			if mode == "restart" {
				e.stop()
				restartEdge(t, &e)
			}
			del := proto.SessionsDeleteParams{LogicalID: m.LogicalID}
			e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
			files := edgeFileSet(t, filepath.Join(e.agent, "sessions"))
			if len(files) != 1 || e.cxCount(t, "thread/delete") != 0 {
				t.Fatal("unconfirmed deletion")
			}
			del.DeleteAll = m.DeleteAll
			if mode == "checkpoint_failure" {
				err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
				if err == nil || err.Reason != "writer_busy" || e.cxCount(t, "thread/delete") != 0 {
					t.Fatal("unrelated checkpoint failure must still block deletion", err)
				}
				return
			}
			e.w.call(proto.MethodSessionsDelete, del, nil)
			if _, err := os.Stat(files[0]); !os.IsNotExist(err) || e.cxCount(t, "thread/delete") != 1 || len(discoveryList(e.w).Sessions) != 0 {
				t.Fatal("incomplete deletion", err)
			}
		})
	}
}

func TestDeleteAllCodexBusyAndLostReply(t *testing.T) {
	e := queueEdgeFixture(t)
	var o proto.SessionOpened
	e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-busy", RouteID: e.cx}, &o)
	h := o.Session.Session
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{"requests": []string{"command"}})
	e.submit(h, e.cx, "busy", "hello", o.Session.SelectionVersion, "accepted")
	m := e.w.until(h, 4*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll, Force: true}
	if del.DeleteAll == "" {
		t.Fatal("no confirmation")
	}
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "writer_busy" {
		t.Fatal(err)
	}
	if e.cxCount(t, "thread/delete") != 0 {
		t.Fatal("force bypassed active turn")
	}
	edgeAnswer(e.w, h, m.Dialogs[0])
	e.await(t, "busy", "completed")
	writeJSON(t, config, map[string]any{"dropDeleteReply": true})
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "delete_unknown" {
		t.Fatal(err)
	}
	if e.cxCount(t, "thread/delete") != 1 || len(discoveryList(e.w).Sessions) != 1 {
		t.Fatal("retried or hid unconfirmed deletion")
	}
}

func TestDeleteAllMixedReusedMember(t *testing.T) {
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	var models proto.ModelsPreviewResult
	w.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root}, &models)
	for _, r := range models.Routes {
		switch r.Model {
		case "fixture-model":
			e.pi = r.RouteID
		case "codex-fixture":
			e.cx = r.RouteID
		}
	}
	row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
	var o proto.SessionOpened
	w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID}, &o)
	h := o.Session.Session
	v := o.Session.SelectionVersion
	for _, step := range []struct{ id, route string }{{"to-codex", e.cx}, {"back-to-pi", e.pi}, {"reuse-codex", e.cx}} {
		v = e.pick(h, step.route, v)
		e.submit(h, step.route, step.id, "new user message", v, "accepted")
		e.await(t, step.id, "completed")
	}
	meta := w.snapshot(h).Meta
	if meta.File != "" || meta.DeleteAll == "" {
		t.Fatal(meta.SessionInfo)
	}
	w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID, DeleteAll: meta.DeleteAll}, nil)
	if _, err := os.Stat(row.File); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if e.cxCount(t, "thread/delete") != 1 || len(discoveryList(w).Sessions) != 0 {
		t.Fatal("expected one delete per member")
	}
	w.fails(proto.CodeNotFound, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: row.LogicalID})
}
