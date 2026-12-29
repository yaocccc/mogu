//go:build linux

package daemon_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexSessionNames(t *testing.T) {
	// Close the writer before checking the journal so late requests count too.
	checkCalls := func(t *testing.T, e edgeFixture) {
		t.Helper()
		e.stop()
		for action, want := range map[string]int{
			"experimentalInitialize": 0, "ephemeralStart": 0, "thread/name/set": 0,
			"create": 1, "turn/start": 2,
		} {
			if got := e.cxCount(t, action); got != want {
				t.Errorf("%s = %d, want %d", action, got, want)
			}
		}
	}

	const first = "Investigate the cache bug"
	for _, tc := range []struct{ name, native, title string }{
		{"first_prompt", "", first},
		{"native_and_manual", "Existing name", "Existing name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := queueEdgeFixture(t)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"nativeName": tc.native})
			s := e.newEdgeSession(e.cx, "create-cx")
			live := e.w.snapshot(s.Session)
			e.submitCompleted(t, s.Session, e.cx, "first", first)
			waitFor(t, 5*time.Second, "live title patch", func() bool {
				e.op("first")
				follow(t, e.w, &live)
				return live.Meta.NativeName == tc.native && live.Meta.Title == tc.title
			})
			rows := callResult[proto.SessionsListResult](e.w, "sessions.list", proto.SessionsListParams{LogicalIDs: []string{s.LogicalID}}).Sessions
			require.That(t, len(rows) == 1 && rows[0].NativeName == tc.native && rows[0].Title == tc.title, rows)
			e.submitCompleted(t, s.Session, e.cx, "second", "next request")
			meta := e.w.snapshot(s.Session).Meta
			checkCalls(t, e)
			require.That(t, meta.NativeName == tc.native && meta.Title == tc.title, meta)
			if tc.native != "" {
				restartEdge(t, &e)
				cold := coldEdge(t, e, s.LogicalID)
				require.That(t, cold.NativeName == tc.native, cold)
				e.w.call("sessions.rename", proto.SessionsRenameParams{LogicalID: s.LogicalID, Name: "Manual"}, nil)
				e.w.until(cold.Session, 3*time.Second, func(s proto.Snapshot) bool {
					return s.Meta.IndexName == "Manual" && s.Meta.NativeName == tc.native && s.Meta.Title == "Manual"
				})
				checkCalls(t, e)
			}
		})
	}

	t.Run("edited_handoff", func(t *testing.T) {
		e := queueEdgeFixture(t)
		src := e.warmPi(t, "pi-src", "private source context")
		e.awaitPublished(t, src.Session)
		draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
			Session: src.Session, TargetBackend: "cx",
		})
		s := e.newEdgeSession(e.cx, "create-cx-handoff")
		edited := strings.Replace(draft.Text, "# Conversation Handoff", "Context summary", 1) + "Continue on Codex"
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: s.Session, RouteID: e.cx, OperationID: "first-handoff", Text: edited, Handoff: true,
		})
		require.That(t, op.State == "accepted", op)
		e.await(t, "first-handoff", "completed")
		e.submitCompleted(t, s.Session, e.cx, "second-normal", "next request")
		meta := e.w.snapshot(s.Session).Meta
		checkCalls(t, e)
		require.That(t, meta.NativeName == "", meta)
	})
}
