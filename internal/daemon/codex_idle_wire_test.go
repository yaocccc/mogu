//go:build linux

package daemon_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexReleaseRequiresNativeBackgroundIdle(t *testing.T) {
	for _, kind := range []string{"command", "child", "child-command", "child-race", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			e := edgeBackendFixture(t)
			m := discoveredCodex(t, e)
			config := func(opts map[string]any) { writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), opts) }
			switch kind {
			case "command":
				config(map[string]any{"backgroundCommand": true})
			case "child":
				config(map[string]any{"childStatus": "active", "pageSize": 1})
			case "child-command":
				config(map[string]any{"childStatus": "idle", "backgroundCommand": true, "childCommand": true})
			case "child-race":
				config(map[string]any{"childStatus": "idle", "activateDuringRead": true})
			case "unknown":
				config(map[string]any{"unavailable": []string{"thread/loaded/list"}})
			}
			e.submitCompleted(t, m.Session, e.cx, "first", "foreground", m.SelectionVersion)
			s := e.w.snapshot(m.Session).Meta
			require.That(t, !s.Busy && !s.Working.Active && s.Phase == proto.PhaseLive, s)
			require.That(t, e.cxCount(t, "thread/loaded/list") == 0, "release probe used for settlement")
			closeRequest := proto.SessionCloseParams{Session: m.Session}
			e.w.fails(proto.CodeBusy, proto.MethodSessionClose, closeRequest)
			switch kind {
			case "command":
				config(map[string]any{"finishCommand": "wrongTurn"})
				e.submitCompleted(t, m.Session, e.cx, "second", "next foreground", s.SelectionVersion)
				e.w.fails(proto.CodeBusy, proto.MethodSessionClose, closeRequest)
				config(map[string]any{"finishCommand": "matching"})
			case "child-command":
				config(map[string]any{"childStatus": "idle", "finishCommand": "matching"})
			case "child", "child-race":
				config(map[string]any{"childStatus": "idle", "pageSize": 1})
			case "unknown":
				closeRequest.Force = true
			}
			e.w.call(proto.MethodSessionClose, closeRequest, nil)
			require.That(t, e.w.snapshot(m.Session).Meta.Phase == proto.PhaseCold)
		})
	}
}

func TestCodexSubscribedIdleRelease(t *testing.T) {
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.IdleTimeout = 500 * time.Millisecond
	})
	m := discoveredCodex(t, e)
	h := m.Session
	e.submitCompleted(t, h, e.cx, "first", "before idle", m.SelectionVersion)
	live := func() bool {
		result := callResult[proto.SessionsLive](e.w, proto.MethodSessionsLive, nil)
		return slices.ContainsFunc(result.Sessions, func(s proto.SessionInfo) bool { return s.Session == h })
	}
	require.That(t, live(), "completed Codex session missing from sessions.live")
	resumes := e.cxCount(t, "thread/resume")

	// Keep the original subscription open without refreshing it during idle.
	from := len(e.w.events)
	waitFor(t, 5*time.Second, "subscribed idle Codex writer to leave sessions.live", func() bool {
		return !live()
	})
	waitFor(t, 5*time.Second, "cold patch on original subscription", func() bool {
		e.w.call(proto.MethodSessionsLive, nil, nil)
		patches := decodedWireEvents[proto.Patch](t, e.w.events[from:], proto.EventSessionPatch)
		return slices.ContainsFunc(patches, func(p proto.Patch) bool {
			return p.Session == h && p.Meta != nil && p.Meta.Phase == proto.PhaseCold
		})
	})

	checkHistory := func(want ...string) proto.SessionMeta {
		t.Helper()
		s := e.w.snapshot(h)
		require.That(t, s.Meta.Session == h && s.Meta.LogicalID == m.LogicalID && s.Meta.NativeID == m.NativeID, s.Meta)
		var users []string
		for _, item := range s.Items {
			if item.Role == "user" {
				users = append(users, item.Text)
			}
		}
		require.That(t, slices.Equal(users, want), users)
		return s.Meta
	}
	cold := checkHistory("CLI input", "before idle")
	require.That(t, cold.Phase == proto.PhaseCold, cold)
	e.submitCompleted(t, h, e.cx, "second", "after idle", cold.SelectionVersion)
	require.That(t, e.cxCount(t, "thread/resume") == resumes+1, "expected one more native resume")
	checkHistory("CLI input", "before idle", "after idle")
}
