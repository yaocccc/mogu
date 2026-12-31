//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Send one actual child result, as a new prompt or a steer of the held turn.
func reportParent(t *testing.T, steer bool) delegateControl {
	t.Helper()
	e := newDelegateControl(t, false)
	op, child, dialog := e.start(t, "review")
	if !steer {
		e.settle(t)
		e.await(t, "initial", "completed")
	}
	edgeAnswer(e.w, child, dialog)
	e.await(t, op.OperationID, "completed")
	waitFor(t, 5*time.Second, "report delivered", func() bool { return commands(t, e.root, "prompt") == 2 })
	return e
}

func TestQuietReplay(t *testing.T) {
	for _, mode := range []string{"missing echo", "retry"} {
		t.Run(mode, func(t *testing.T) {
			steer := mode == "missing echo"
			if steer {
				t.Setenv("MOGU_TEST_SILENT_CONTROLLER_HOLD", "1")
				t.Setenv("MOGU_TEST_STEER", "echo")
			} else {
				t.Setenv("MOGU_TEST_RETRY", "1")
			}
			e := reportParent(t, steer)
			if steer {
				e.settle(t)
				e.await(t, "initial", "completed")
			}
			s := e.w.until(e.parent, 5*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && len(s.Items) > 0 && s.Items[len(s.Items)-1].Role == "assistant"
			})
			check := func(stage string, s proto.Snapshot) {
				if users := journeyUsers(s); !slices.Equal(users, []string{"/fixture-hold"}) {
					t.Errorf("%s users: %q", stage, users)
				}
			}
			check("settled", s)
			e.stop()
			restartEdge(t, &e.edgeFixture)
			check("reopened", e.w.snapshot(coldEdge(t, e.edgeFixture, s.Meta.LogicalID).Session))
		})
	}
}

func TestQuietStopReplay(t *testing.T) {
	t.Setenv("MOGU_TEST_STEER", "echo")
	e := reportParent(t, true)
	_, inputs := e.piCalls(t)
	e.submit(e.parent, e.pi, "real-steer", inputs[1], "completed")
	check := func(stage string, s proto.Snapshot) {
		if users := journeyUsers(s); !slices.Equal(users, []string{"/fixture-hold", inputs[1]}) {
			t.Errorf("%s users: %q", stage, users)
		}
	}
	check("working", e.w.until(e.parent, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(journeyUsers(s)) >= 2
	}))
	// Stop can finish before the terminal history probe returns.
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "hold-entries"), nil, 0600))
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: e.parent}, nil)
	s := e.w.until(e.parent, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy
	})
	check("stopped", s)
	e.requirePiDelivery(t, []string{"/fixture-hold", inputs[1], inputs[1]}, 1, 2)
	e.stop()
	restartEdge(t, &e.edgeFixture)
	reopened := e.w.snapshot(coldEdge(t, e.edgeFixture, s.Meta.LogicalID).Session)
	check("reopened", reopened)
	// e1 was the internal steer; the identical public steer owns e2.
	require.That(t, slices.Equal(userIDs(reopened.Items), []string{"e0/0", "e2/0"}), userIDs(reopened.Items))
}

func TestQuietStopDraft(t *testing.T) {
	t.Setenv("MOGU_TEST_STEER", "pending")
	e := reportParent(t, true)
	_, inputs := e.piCalls(t)
	// Identical text, but only the public steer belongs in the draft.
	e.submit(e.parent, e.pi, "real-steer", inputs[1], "completed")
	got := callResult[proto.SessionAbortResult](e.w, proto.MethodSessionAbort, proto.SessionRef{Session: e.parent})
	require.That(t, got.Draft == inputs[1], got.Draft)
	e.requirePiDelivery(t, []string{"/fixture-hold", inputs[1], inputs[1]}, 1, 2)
}

func TestQuietCopy(t *testing.T) {
	e := reportParent(t, false)
	awaitQuietReplies(t, e.w, e.parent, 1)
	e.submitCompleted(t, e.parent, e.pi, "later", "visible follow-up")
	s := e.w.until(e.parent, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(journeyUsers(s)) == 2
	})
	t.Run("handoff", func(t *testing.T) {
		draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: e.parent, TargetBackend: "cx"})
		require.That(t, !strings.Contains(draft.Text, "fixture answer") && strings.Contains(draft.Text, "visible follow-up"), draft.Text)
	})
	t.Run("hidden cursor", func(t *testing.T) {
		// e2 is the native report between two public prompts. Guessing
		// its display ID must not make it a selectable user turn.
		id := e.w.send(proto.MethodSessionFork, proto.SessionForkParams{Session: e.parent, Entry: "e2/0"})
		err := e.w.wait(id, nil)
		require.That(t, err != nil && err.Reason == proto.ForkNoTurn, err)
	})
	t.Run("fork", func(t *testing.T) {
		fork := callResult[proto.SessionForked](e.w, proto.MethodSessionFork, proto.SessionForkParams{Session: e.parent, Entry: userIDs(s.Items)[1]})
		h := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{File: fork.File})
		users := journeyUsers(e.w.snapshot(h.Session.Session))
		require.That(t, slices.Equal(users, journeyUsers(s)), users)
	})
	t.Run("identical public input", func(t *testing.T) {
		_, inputs := e.piCalls(t)
		e.submitCompleted(t, e.parent, e.pi, "public", inputs[1])
		e.stop()
		restartEdge(t, &e.edgeFixture)
		parent := coldEdge(t, e.edgeFixture, s.Meta.LogicalID).Session
		users := journeyUsers(e.w.snapshot(parent))
		require.That(t, slices.Equal(users, append(journeyUsers(s), inputs[1])), users)
		draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: parent, TargetBackend: "cx"})
		require.That(t, strings.Count(draft.Text, "fixture answer") == 1, draft.Text)
	})
}
