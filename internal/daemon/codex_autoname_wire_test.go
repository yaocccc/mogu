//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexAutoName(t *testing.T) {
	const first, generated = "Investigate the cache bug", "Cache investigation"
	for _, tc := range []struct {
		name, native, want string
		fail               bool
		attempts, writes   int
	}{
		{"generated", "", generated, false, 1, 1},
		{"ackOnly", "", generated, false, 1, 1},
		{"manual", "", "Manual", false, 1, 0},
		{"native", "Existing name", "Existing name", false, 0, 0},
		{"failed", "", first, true, 1, 0},
		{"wrongProvider", "", first, false, 0, 0},
		{"wrongModel", "", first, false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := queueEdgeFixture(t)
			gate := filepath.Join(e.cxHome, "hold-title")
			if tc.name == "manual" {
				require.NoError(t, os.WriteFile(gate, nil, 0600))
			}
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
				"autoTitle": generated, "titleInput": first, "failTitle": tc.fail, "nativeName": tc.native,
				"noNameEcho": tc.name == "ackOnly", "writerProvider": "custom",
				"wrongTitleProvider": tc.name == "wrongProvider", "wrongTitleModel": tc.name == "wrongModel",
			})
			s := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx", RouteID: e.cx}).Session
			live := e.w.snapshot(s.Session)
			e.submit(s.Session, e.cx, "first", first, s.SelectionVersion, "accepted")
			e.await(t, "first", "completed")
			if tc.name == "manual" {
				waitFor(t, 5*time.Second, "title request", func() bool { return e.cxCount(t, "titleTurn") == 1 })
				e.w.call("sessions.rename", proto.SessionsRenameParams{LogicalID: s.LogicalID, Name: tc.want}, nil)
				require.NoError(t, os.Remove(gate))
				// The writer rechecks the original thread after the temporary turn exits.
				waitFor(t, 5*time.Second, "title recheck", func() bool {
					unsubscribed := false
					for _, row := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
						if row["action"] == "titleUnsubscribe" {
							unsubscribed = true
						} else if unsubscribed && row["action"] == "thread/read" {
							return true
						}
					}
					return false
				})
			}
			starts := tc.attempts
			if tc.name == "wrongProvider" || tc.name == "wrongModel" {
				starts = 1
				waitFor(t, 5*time.Second, "discard temporary thread", func() bool { return e.cxCount(t, "titleUnsubscribe") == 1 })
			}
			waitFor(t, 5*time.Second, "live title patch", func() bool {
				e.op("first")
				follow(t, e.w, &live)
				return live.Meta.Title == tc.want && e.cxCount(t, "titleTurn") == tc.attempts
			})
			rows := callResult[proto.SessionsListResult](e.w, "sessions.list", proto.SessionsListParams{LogicalIDs: []string{s.LogicalID}}).Sessions
			require.That(t, len(rows) == 1 && rows[0].Name == live.Meta.Name, rows, live.Meta.Name)
			e.submit(s.Session, e.cx, "second", "next request", s.SelectionVersion, "accepted")
			e.await(t, "second", "completed")
			snap := e.w.snapshot(s.Session)
			require.That(t, snap.Meta.Title == tc.want && !strings.Contains(stringify(snap.Items), generated), snap)
			require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 2)
			e.stop()
			require.That(t, e.cxCount(t, "title") == starts && e.cxCount(t, "titleTurn") == tc.attempts && e.cxCount(t, "thread/name/set") == tc.writes)
			if tc.writes == 1 {
				restartEdge(t, &e)
				meta := coldEdge(t, e, s.LogicalID)
				require.That(t, meta.Name == generated, meta)
				e.w.call("sessions.rename", proto.SessionsRenameParams{LogicalID: s.LogicalID, Name: "Manual"}, nil)
				e.w.until(meta.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Title == "Manual" })
			}
		})
	}
}

func TestCodexAutoNameSkipsHandoffDraft(t *testing.T) {
	const generated = "Generated title"
	t.Run("handoff_flag_suppresses_autoname_even_if_edited", func(t *testing.T) {
		e := queueEdgeFixture(t)
		src := e.warmPi(t, "pi-src", "private source context")
		e.await(t, "pi-create", "bound")
		draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session: src.Session, TargetBackend: "cx",
		})
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
			"autoTitle": generated, "writerProvider": "custom",
		})
		s := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx-handoff", RouteID: e.cx}).Session
		edited := strings.Replace(draft.Text, "# Conversation Handoff", "Context summary", 1) + "Continue on Codex"
		v := s.SelectionVersion
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: s.Session, RouteID: e.cx, ExpectedSelectionVersion: &v,
			OperationID: "first-handoff", Text: edited, Intent: "next", Handoff: true,
		})
		require.That(t, op.State == "accepted", op)
		e.await(t, "first-handoff", "completed")
		// Neither the handoff turn nor a subsequent ordinary turn may trigger auto-naming.
		e.submit(s.Session, e.cx, "second-normal", "next request", s.SelectionVersion, "accepted")
		e.await(t, "second-normal", "completed")
		snap := e.w.snapshot(s.Session)
		require.That(t, snap.Meta.Name == "" && !strings.Contains(stringify(snap.Items), generated), snap)
		require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 2)
		e.stop()
		require.That(t, e.cxCount(t, "title") == 0 && e.cxCount(t, "titleTurn") == 0 && e.cxCount(t, "thread/name/set") == 0,
			"handoff draft triggered unexpected auto-title inference",
			e.cxCount(t, "title"), e.cxCount(t, "titleTurn"), e.cxCount(t, "thread/name/set"))
	})

	t.Run("ordinary_message_with_handoff_heading_still_autonames", func(t *testing.T) {
		e := queueEdgeFixture(t)
		text := "# Conversation Handoff\n\n## Current Request\n\nInvestigate the cache bug"
		quoted, err := json.Marshal(text)
		require.NoError(t, err)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
			"autoTitle": generated, "titleInput": string(quoted), "writerProvider": "custom",
		})
		s := callResult[proto.SessionOpened](e.w, "session.new", proto.SessionNewParams{Cwd: e.root, CreationID: "create-cx-ordinary", RouteID: e.cx}).Session
		e.submit(s.Session, e.cx, "ordinary-heading", text, s.SelectionVersion, "accepted")
		e.await(t, "ordinary-heading", "completed")
		waitFor(t, 5*time.Second, "ordinary message auto-title completes", func() bool {
			return e.cxCount(t, "thread/name/set") == 1
		})
		e.stop()
		require.That(t, e.cxCount(t, "title") == 1 && e.cxCount(t, "titleTurn") == 1 && e.cxCount(t, "thread/name/set") == 1)
	})
}
