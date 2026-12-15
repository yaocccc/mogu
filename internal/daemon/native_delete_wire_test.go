//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeDeleteByOwningPiRoot(t *testing.T) {
	e, m := controllerPi(t) // primary Pi (file), secondary Pi (logical ID), and Codex
	models := callResult[proto.ModelsPreviewResult](e.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root})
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
			require.That(t, route != "", "missing route", source)
			opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-" + source, RouteID: route})
			info = opened.Session
			if source == "pi" {
				e.submit(info.Session, route, "save-primary", "hello", info.SelectionVersion, "accepted")
				e.await(t, "save-primary", "completed")
			}
		}
		check := func(file string, flag bool) {
			t.Helper()
			require.Thatf(t, (file != "") == (source == "pi") && flag == (source == "secondary"), "%s: file=%q nativeDelete=%v", source, file, flag)
		}
		check(info.File, info.NativeDelete)
		found := false
		for _, row := range liveList(e.w) {
			if row.LogicalID == info.LogicalID {
				check(row.File, row.NativeDelete)
				found = true
			}
		}
		require.That(t, found, "no live SessionInfo for", source)
		waitFor(t, 5*time.Second, "listed logical session: "+source, func() bool {
			ls := callResult[proto.SessionsListResult](e.w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: e.root})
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

func TestPiDeletionNotRestorable(t *testing.T) {
	for _, tc := range []string{"active", "archived"} {
		t.Run(tc, func(t *testing.T) {
			f, _ := recoveryDaemon(t, richJourneyConfig(t, "pi"))
			w := recoveryPeer(t, f)
			row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
			require.That(t, row.LogicalID != "" && row.File != "", row)
			ref := proto.LogicalRef{LogicalID: row.LogicalID}
			archived := func() []proto.SessionSummary {
				return callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true}).Sessions
			}
			if tc == "archived" {
				w.call(proto.MethodSessionsHide, ref, nil)
				w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "archived title"}, nil)
				rows := archived()
				require.That(t, len(rows) == 1 && rows[0].LogicalID == row.LogicalID && rows[0].Name == "archived title" && rows[0].File == row.File, rows)
				require.That(t, len(discoveryList(w).Sessions) == 0, "rename restored archived session")
			}
			w.call(proto.MethodSessionsDelete, ref, nil)
			_, err := os.Stat(row.File)
			require.That(t, os.IsNotExist(err), err)
			require.That(t, len(discoveryList(w).Sessions) == 0, "deleted session still visible")
			rows := archived()
			require.That(t, len(rows) == 0, rows)
			w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, ref)
		})
	}
}

func TestArchivedDeleteRequiresStillHidden(t *testing.T) {
	for _, backend := range []string{"pi", "cx"} {
		t.Run(backend, func(t *testing.T) {
			cfg := richJourneyConfig(t, backend)
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
			file := row.File
			if backend == "cx" {
				require.That(t, row.DeleteAll != "", row)
				file = filepath.Join(cfg.BackendConfigs[1].Root, "fixture-threads", row.NativeID+".json")
			}
			ref := proto.LogicalRef{LogicalID: row.LogicalID}
			del := proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll}
			refused := func() {
				t.Helper()
				err := w.wait(w.send(proto.MethodSessionsDelete, del), nil)
				require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "delete_changed", err)
				_, statErr := os.Stat(file)
				require.NoError(t, statErr)
			}
			refused()
			w.call(proto.MethodSessionsHide, ref, nil)
			f.connect(t).fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
			for _, invalid := range []proto.SessionsDeleteParams{
				{ArchivedID: row.LogicalID, File: file},
				{ArchivedID: row.LogicalID, LogicalID: row.LogicalID},
				{ArchivedID: row.LogicalID, Force: true},
			} {
				w.fails(proto.CodeBadRequest, proto.MethodSessionsDelete, invalid)
			}
			if backend == "cx" {
				w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{ArchivedID: row.LogicalID})
				w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: "stale"})
			}
			recoveryPeer(t, f).call(proto.MethodSessionsRestore, ref, nil)
			refused()
			w.call(proto.MethodSessionsHide, ref, nil)
			w.call(proto.MethodSessionsDelete, del, nil)
			_, err := os.Stat(file)
			require.That(t, os.IsNotExist(err), err)
			w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, ref)
		})
	}
}

func TestDeleteAllCodexCold(t *testing.T) {
	cfg := richJourneyConfig(t, "cx")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
	require.That(t, row.DeleteAll != "" && !row.NativeDelete && row.File == "", row)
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
	require.That(t, e.cxCount(t, "thread/delete") == 1 && e.cxCount(t, "thread/resume")+e.cxCount(t, "create") == 0, "unexpected Codex calls")
	for _, hidden := range []bool{false, true} {
		ls := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden})
		require.That(t, len(ls.Sessions) == 0, ls)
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
			require.That(t, err != nil && err.Reason == tc.reason && !strings.Contains(err.Message, "private"), err)
			require.That(t, tc.reason != "" || (err.Code == proto.CodeBackend && strings.Contains(err.Message, "thread/delete")), "missing failed RPC name", err)
			require.That(t, e.cxCount(t, "thread/delete") == 1 && len(discoveryList(w).Sessions) == 1, "retried deletion or hid the conversation")
		})
	}
}

// Codex 0.177 answers thread/read for an absent thread with -32600
// "thread not loaded: <id>". Only that exact refusal, plus a complete native
// catalog (active and archived) without the ID, may clear an archived member.
func TestArchivedCodexDeleteNotLoaded(t *testing.T) {
	const other = "01903465-128c-7b45-ae75-d6d82ef159bd"
	for _, tc := range []struct {
		name, message string
		keep, archive bool
		unavailable   []string
		deleted       bool
	}{
		{name: "missing", message: "thread not loaded: {id}", deleted: true},
		{name: "other message", message: "private thread not loaded: {id}"},
		{name: "other id", message: "thread not loaded: " + other},
		{name: "listed", message: "thread not loaded: {id}", keep: true},
		{name: "archived listed", message: "thread not loaded: {id}", keep: true, archive: true},
		{name: "list fails", message: "thread not loaded: {id}", unavailable: []string{"thread/list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := richJourneyConfig(t, "cx")
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
			row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
			require.That(t, row.DeleteAll != "", row)
			w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
			file := filepath.Join(e.cxHome, "fixture-threads", row.NativeID+".json")
			switch {
			case tc.archive:
				var th map[string]any
				raw, err := os.ReadFile(file)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(raw, &th))
				th["_archived"] = true
				writeJSON(t, file, th)
			case !tc.keep:
				require.NoError(t, os.Remove(file))
			}
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
				"readError":   map[string]any{"code": -32600, "message": tc.message},
				"unavailable": append([]string{}, tc.unavailable...),
			})
			err := w.wait(w.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{ArchivedID: row.LogicalID, DeleteAll: row.DeleteAll}), nil)
			require.That(t, (err == nil) == tc.deleted, err)
			require.That(t, err == nil || !strings.Contains(err.Message, "private") && !strings.Contains(err.Message, row.NativeID), err)
			require.That(t, e.cxCount(t, "thread/delete")+e.cxCount(t, "thread/resume")+e.cxCount(t, "create") == 0, "unexpected Codex writes")
			hidden := false
			for _, s := range callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: true}).Sessions {
				hidden = hidden || s.LogicalID == row.LogicalID
			}
			require.That(t, hidden != tc.deleted, "archived row kept:", hidden)
			if tc.keep {
				_, statErr := os.Stat(file)
				require.NoError(t, statErr)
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
	e := legacyQueueEdgeFixture(t)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx", RouteID: e.cx})
	h := o.Session.Session
	e.submit(h, e.cx, "first", "hello", o.Session.SelectionVersion, "accepted")
	e.await(t, "first", "completed")
	m := e.w.snapshot(h).Meta
	require.That(t, m.DeleteAll != "", "no Codex confirmation")
	v := e.pick(h, e.pi, m.SelectionVersion)
	e.submit(h, e.pi, "second", "world", v, "accepted")
	e.await(t, "second", "completed")
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll}
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	m = e.w.snapshot(h).Meta
	require.That(t, m.DeleteAll != "" && m.DeleteAll != del.DeleteAll && m.File == "", "mixed confirmation", m.SessionInfo)
	del.DeleteAll = m.DeleteAll
	rows := discoveryList(e.w).Sessions
	require.That(t, len(rows) == 1 && rows[0].DeleteAll == del.DeleteAll, rows)
	files := edgeFileSet(t, filepath.Join(e.agent, "sessions"))
	require.That(t, len(files) == 1, files)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"unavailable": []string{"thread/delete"}})
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "hide_only" {
		t.Fatal(err)
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	release := daemon.HoldWriterCleanup(t, e.s, "pi")
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	require.That(t, e.cxCount(t, "thread/delete") == 0, "partial deletion before preflight")
	release()
	if partial {
		gate := filepath.Join(e.cxHome, "hold-delete")
		writeJSON(t, gate, true)
		request := e.w.send(proto.MethodSessionsDelete, del)
		waitFor(t, 3*time.Second, "Codex delete in flight", func() bool { return e.cxCount(t, "thread/delete") == 1 })
		// Simulate an independent Pi writing after preflight. The digest
		// check must preserve this file even after the Codex reply.
		f, err := os.OpenFile(files[0], os.O_WRONLY|os.O_APPEND, 0)
		require.NoError(t, err)
		if _, err = f.WriteString(`{"type":"custom","id":"late"}` + "\n"); err != nil {
			t.Fatal(err)
		}
		require.NoError(t, f.Close())
		require.NoError(t, os.Remove(gate))
		if err := e.w.wait(request, nil); err == nil || err.Reason != "delete_partial" {
			t.Fatal(err)
		}
		rows = discoveryList(e.w).Sessions
		require.That(t, len(rows) == 1 && rows[0].DeleteAll != "" && rows[0].DeleteAll != del.DeleteAll, rows)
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
			e := legacyQueueEdgeFixture(t)
			arm := daemon.InstallCheckpointFailure(e.s)
			o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx", RouteID: e.cx})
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
			require.That(t, len(files) == 1 && e.cxCount(t, "thread/delete") == 0, "unconfirmed deletion")
			del.DeleteAll = m.DeleteAll
			if mode == "checkpoint_failure" {
				err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil)
				require.That(t, err != nil && err.Reason == "writer_busy" && e.cxCount(t, "thread/delete") == 0, "unrelated checkpoint failure must still block deletion", err)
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
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, CreationID: "create-busy", RouteID: e.cx})
	h := o.Session.Session
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{"requests": []string{"command"}})
	e.submit(h, e.cx, "busy", "hello", o.Session.SelectionVersion, "accepted")
	m := e.w.until(h, 4*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll, Force: true}
	require.That(t, del.DeleteAll != "", "no confirmation")
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "writer_busy" {
		t.Fatal(err)
	}
	require.That(t, e.cxCount(t, "thread/delete") == 0, "force bypassed active turn")
	edgeAnswer(e.w, h, m.Dialogs[0])
	e.await(t, "busy", "completed")
	writeJSON(t, config, map[string]any{"dropDeleteReply": true})
	if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, del), nil); err == nil || err.Reason != "delete_unknown" {
		t.Fatal(err)
	}
	require.That(t, e.cxCount(t, "thread/delete") == 1 && len(discoveryList(e.w).Sessions) == 1, "retried or hid unconfirmed deletion")
}

func TestDeleteAllMixedReusedMember(t *testing.T) {
	cfg := richJourneyConfig(t, "pi")
	f, _ := legacyRecoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	models := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	for _, r := range models.Routes {
		switch r.Model {
		case "fixture-model":
			e.pi = r.RouteID
		case "codex-fixture":
			e.cx = r.RouteID
		}
	}
	row := discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
	o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	h := o.Session.Session
	v := o.Session.SelectionVersion
	for _, step := range []struct{ id, route string }{{"to-codex", e.cx}, {"back-to-pi", e.pi}, {"reuse-codex", e.cx}} {
		v = e.pick(h, step.route, v)
		e.submit(h, step.route, step.id, "new user message", v, "accepted")
		e.await(t, step.id, "completed")
	}
	meta := w.snapshot(h).Meta
	require.That(t, meta.File == "" && meta.DeleteAll != "", meta.SessionInfo)
	w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID, DeleteAll: meta.DeleteAll}, nil)
	if _, err := os.Stat(row.File); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	require.That(t, e.cxCount(t, "thread/delete") == 1 && len(discoveryList(w).Sessions) == 0, "expected one delete per member")
	w.fails(proto.CodeNotFound, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: row.LogicalID})
}
