//go:build linux

package daemon_test

import (
	"encoding/json"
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

func TestNativeDeleteByOwningPiRoot(t *testing.T) {
	t.Parallel()
	e, m := controllerPiWithCodex(t) // primary Pi (file), secondary Pi (logical ID), and Codex
	models := callResult[proto.ModelsPreviewResult](e.w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: e.root})
	for _, source := range []string{"secondary", "pi", "cx"} {
		var info proto.SessionInfo
		if source == "secondary" {
			e.submitCompleted(t, m.Session, e.pi, "wake-secondary", "hello")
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
			info = e.newEdgeSession(route, "create-"+source)
			if source == "pi" {
				e.submitCompleted(t, info.Session, route, "save-primary", "hello")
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

func singleDiscoveredRow(t *testing.T, w *wire) proto.SessionSummary {
	t.Helper()
	return discoveryWait(t, w, func(l proto.SessionsListResult) bool { return len(l.Sessions) == 1 }).Sessions[0]
}

func requireMemberDeleted(t *testing.T, path string) {
	t.Helper()
	_, err := os.Stat(path)
	require.That(t, os.IsNotExist(err), err)
}

func TestPiDeletionNotRestorable(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"active", "archived"} {
		t.Run(tc, func(t *testing.T) {
			f, _ := recoveryDaemon(t, richJourneyConfig(t, "pi"))
			w := recoveryPeer(t, f)
			row := singleDiscoveredRow(t, w)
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
			requireMemberDeleted(t, row.File)
			require.That(t, len(discoveryList(w).Sessions) == 0, "deleted session still visible")
			rows := archived()
			require.That(t, len(rows) == 0, rows)
			w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, ref)
		})
	}
}

func TestArchivedDeleteRequiresStillHidden(t *testing.T) {
	t.Parallel()
	for _, backend := range []string{"pi", "cx"} {
		t.Run(backend, func(t *testing.T) {
			cfg := richJourneyConfig(t, backend)
			f, _ := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			row := singleDiscoveredRow(t, w)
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
			f.connect(t).call(proto.MethodSessionsDelete, del, nil)
			requireMemberDeleted(t, file)
			w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, ref)
		})
	}
}

func coldCodexDeleteFixture(t *testing.T) (edgeFixture, proto.SessionSummary) {
	t.Helper()
	cfg := richJourneyConfig(t, "cx")
	cfg.BackendConfigs = cfg.BackendConfigs[1:2]
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	return edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[0].Root}, singleDiscoveredRow(t, w)
}

func requireDeleteReason(t *testing.T, w *wire, del proto.SessionsDeleteParams, reason string) {
	t.Helper()
	err := w.wait(w.send(proto.MethodSessionsDelete, del), nil)
	require.That(t, err != nil && err.Reason == reason, err)
}

func TestDeleteAllCodexCold(t *testing.T) {
	t.Parallel()
	e, row := coldCodexDeleteFixture(t)
	w := e.w
	require.That(t, row.DeleteAll != "" && !row.NativeDelete && row.File == "", row)
	search := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Query: row.LogicalID})
	require.That(t, len(search.Sessions) == 1 && search.Sessions[0].DeleteAll == row.DeleteAll, search)
	del := proto.SessionsDeleteParams{LogicalID: row.LogicalID}
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	del.DeleteAll = "stale"
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	del.DeleteAll = row.DeleteAll
	file := filepath.Join(e.cxHome, "fixture-threads", row.NativeID+".json")
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{"unavailable": []string{"thread/delete"}})
	requireDeleteReason(t, w, del, "hide_only")
	_, err := os.Stat(file)
	require.That(t, err == nil && len(discoveryList(w).Sessions) == 1, err)
	writeJSON(t, config, map[string]any{})
	w.call(proto.MethodSessionsDelete, del, nil)
	requireMemberDeleted(t, file)
	require.That(t, e.cxCount(t, "thread/delete") == 1 && e.cxCount(t, "thread/resume")+e.cxCount(t, "create") == 0, "unexpected Codex calls")
	for _, hidden := range []bool{false, true} {
		ls := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden})
		require.That(t, len(ls.Sessions) == 0, ls)
	}
}

func TestCodexDeleteRefusal(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			e, row := coldCodexDeleteFixture(t)
			w := e.w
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
	t.Parallel()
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
			t.Parallel()
			e, row := coldCodexDeleteFixture(t)
			w := e.w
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

func TestDeleteHandoffSource(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"live", "restart", "concurrent_target_append"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			deleteHandoffSource(t, mode)
		})
	}
}

func deleteHandoffSource(t *testing.T, mode string) {
	e := queueEdgeFixture(t)
	info := e.newEdgeSession(e.cx, "create-cx")
	h := info.Session
	e.submitCompleted(t, h, e.cx, "first", "hello")
	m := e.w.snapshot(h).Meta
	require.That(t, m.DeleteAll != "", "no Codex confirmation")
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: "pi"})
	next := e.newEdgeSession(e.pi, "create-pi")
	e.submitCompleted(t, next.Session, e.pi, "second", draft.Text+"world")
	e.await(t, "create-pi", "bound")
	target := coldEdge(t, e, next.LogicalID)
	require.That(t, target.File != "" && target.DeleteAll == "", target)
	if mode == "restart" {
		e.stop()
		restartEdge(t, &e)
	}
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID}
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	del.DeleteAll = m.DeleteAll
	rows := discoveryList(e.w).Sessions
	require.That(t, len(rows) == 2 && slices.ContainsFunc(rows, func(r proto.SessionSummary) bool { return r.LogicalID == del.LogicalID && r.DeleteAll == del.DeleteAll }), rows)
	files := edgeFileSet(t, filepath.Join(e.agent, "sessions"))
	require.That(t, len(files) == 1, files)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"unavailable": []string{"thread/delete"}})
	requireDeleteReason(t, e.w, del, "hide_only")
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	release := daemon.HoldWriterCleanup(t, e.s, "cx")
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
	require.That(t, e.cxCount(t, "thread/delete") == 0, "partial deletion before preflight")
	release()
	if mode == "concurrent_target_append" {
		gate := filepath.Join(e.cxHome, "hold-delete")
		writeJSON(t, gate, true)
		request := e.w.send(proto.MethodSessionsDelete, del)
		waitFor(t, 3*time.Second, "Codex delete in flight", func() bool { return e.cxCount(t, "thread/delete") == 1 })
		appendNativeFixture(t, files[0], `{"type":"custom","id":"late"}`+"\n")
		require.NoError(t, os.Remove(gate))
		e.w.mustWait(request, nil)
	} else {
		e.w.call(proto.MethodSessionsDelete, del, nil)
	}
	rows = discoveryList(e.w).Sessions
	require.That(t, len(rows) == 1 && rows[0].LogicalID == target.LogicalID && e.cxCount(t, "thread/delete") == 1 && len(edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))) == 0, rows)
	data, err := os.ReadFile(files[0])
	require.That(t, err == nil && (mode != "concurrent_target_append" || strings.Contains(string(data), `"late"`)), "target changed by source deletion", err)
	e.w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: target.LogicalID}, nil)
	requireMemberDeleted(t, files[0])
	require.That(t, len(discoveryList(e.w).Sessions) == 0 && e.cxCount(t, "thread/delete") == 1)
}

func TestDeleteAllCodexBusyAndLostReply(t *testing.T) {
	t.Parallel()
	e := queueEdgeFixture(t)
	info := e.newEdgeSession(e.cx, "create-busy")
	h := info.Session
	config := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, config, map[string]any{"requests": []string{"command"}})
	e.submit(h, e.cx, "busy", "hello", "accepted")
	m := e.w.until(h, 4*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 }).Meta
	del := proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll, Force: true}
	require.That(t, del.DeleteAll != "", "no confirmation")
	requireDeleteReason(t, e.w, del, "writer_busy")
	require.That(t, e.cxCount(t, "thread/delete") == 0, "force bypassed active turn")
	edgeAnswer(e.w, h, m.Dialogs[0])
	e.await(t, "busy", "completed")
	writeJSON(t, config, map[string]any{"dropDeleteReply": true})
	requireDeleteReason(t, e.w, del, "delete_unknown")
	require.That(t, e.cxCount(t, "thread/delete") == 1 && len(discoveryList(e.w).Sessions) == 1, "retried or hid unconfirmed deletion")
}

func TestDeleteHandoffConfirmationBoundToOwner(t *testing.T) {
	t.Parallel()
	cfg := richJourneyConfig(t, "pi")
	f, _ := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	e := edgeFixture{fixture: f, w: w, cxHome: cfg.BackendConfigs[1].Root}
	models := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	e.bindEdgeRoutes(models.Routes)
	row := singleDiscoveredRow(t, w)
	o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	h := o.Session.Session
	var targets []proto.SessionMeta
	for _, step := range []struct{ id, backend, route string }{{"to-codex", "cx", e.cx}, {"back-to-pi", "pi", e.pi}, {"another-codex", "cx", e.cx}} {
		draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: step.backend})
		next := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "create-" + step.id, Cwd: draft.Cwd, RouteID: step.route}).Session
		e.submitCompleted(t, next.Session, step.route, step.id, draft.Text+"new user message")
		e.await(t, "create-"+step.id, "bound")
		target := coldEdge(t, e, next.LogicalID)
		targets = append(targets, target)
		h = target.Session
	}
	meta := w.snapshot(h).Meta
	require.That(t, meta.File == "" && meta.DeleteAll != "", meta.SessionInfo)
	require.That(t, targets[0].DeleteAll != "" && targets[0].DeleteAll != meta.DeleteAll && len(discoveryList(w).Sessions) == 4)
	w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: targets[0].LogicalID, DeleteAll: meta.DeleteAll})
	require.That(t, e.cxCount(t, "thread/delete") == 0)
	w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID}, nil)
	requireMemberDeleted(t, row.File)
	for i, target := range targets {
		w.call(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: target.LogicalID, DeleteAll: target.DeleteAll}, nil)
		require.That(t, len(discoveryList(w).Sessions) == len(targets)-1-i)
	}
	require.That(t, e.cxCount(t, "thread/delete") == 2 && len(discoveryList(w).Sessions) == 0, "expected one delete per session")
	w.fails(proto.CodeNotFound, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID})
	w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: row.LogicalID})
}
