//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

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
