package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTUISessionVisualIdentityScopingAndOwnership(t *testing.T) {
	m, _ := wideFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})

	// Local daemon defines backend "shared" as Pi (π) and "codex-work" as C1.
	m.info.Backends = map[string]view.BackendIdentity{
		"shared":     {Name: "Local Pi", Short: "π", Logo: "block-monogram"},
		"codex-work": {Name: "Codex Work", Short: "C1", Logo: "hex-knot"},
	}

	// 1. Session owned by Pi ("shared") currently running an Anthropic/Claude model
	// must display Pi's Short ("π"), never Claude's.
	piTab := m.addTab(m.opts.Cwd)
	piTab.logicalID = "log-pi"
	piTab.session = "s-pi"
	piTab.explicit = true
	piTab.ready = true
	piTab.snapshot = proto.Snapshot{
		Meta: proto.SessionMeta{
			SessionInfo: proto.SessionInfo{
				Session: "s-pi", LogicalID: "log-pi", Source: "shared",
				Title: "Pi using Claude model", Cwd: m.opts.Cwd, Phase: proto.PhaseLive, Status: proto.StatusIdle,
			},
			Model: view.ModelInfo{Provider: "anthropic", ID: "claude-sonnet-4", Name: "Claude Sonnet 4"},
		},
	}

	// 2. Running unpublished session exposes BackendID before Source is published.
	unpubTab := m.addTab(m.opts.Cwd)
	unpubTab.session = "s-unpub"
	unpubTab.explicit = true
	unpubTab.ready = true
	unpubTab.snapshot = proto.Snapshot{
		Meta: proto.SessionMeta{
			SessionInfo: proto.SessionInfo{
				Session: "s-unpub", BackendID: "codex-work",
				Title: "Unpublished codex run", Cwd: m.opts.Cwd, Phase: proto.PhaseStarting, Status: proto.StatusWorking,
			},
		},
	}

	// 3. Session whose historical backend is missing from daemon.info.Backends renders safely with empty Short.
	missingTab := m.addTab(m.opts.Cwd)
	missingTab.logicalID = "log-old"
	missingTab.session = "s-old"
	missingTab.explicit = true
	missingTab.ready = true
	missingTab.snapshot = proto.Snapshot{
		Meta: proto.SessionMeta{
			SessionInfo: proto.SessionInfo{
				Session: "s-old", LogicalID: "log-old", Source: "removed-backend",
				Title: "Archived engine task", Cwd: m.opts.Cwd, Phase: proto.PhaseCold, Status: proto.StatusIdle,
			},
		},
	}

	// 4. Remote/parked daemon uses the SAME backend ID "shared", configured with Short "R9" (Antigravity).
	// It must resolve against the remote daemon's own info.Backends, never the local daemon's.
	remoteTab := newTab()
	remoteTab.id = 999
	remoteTab.logicalID = "remote-1"
	remoteTab.snapshot.Meta.Title = "Remote shared-id task"
	remoteTab.cwd = "/remote/app"
	remoteScope := &daemonScope{
		key: "remote-box",
		url: "ws://10.0.0.9:8765/ws",
		info: proto.DaemonInfo{
			Hostname: "remote-box",
			Backends: map[string]view.BackendIdentity{
				"shared": {Name: "Remote Agy", Short: "R9", Logo: "rising-arch"},
			},
		},
		tabs: []*tab{remoteTab},
		cards: map[*tab]parkedCard{
			remoteTab: {status: "working", backend: "shared", backendLabel: "Remote Agy"},
		},
	}
	m.parked = map[string]*daemonScope{"remote-box": remoteScope}

	// 5. Recent sessions on the current daemon also resolve Short by Source.
	m.recent = []proto.SessionSummary{
		{LogicalID: "log-pi", Title: "Pi using Claude model"}, {LogicalID: "log-old", Title: "Archived engine task"},
		{LogicalID: "rec-1", Source: "shared", Title: "Recent Pi item", Cwd: m.opts.Cwd, Modified: 2000},
		{LogicalID: "rec-2", Source: "codex-work", Title: "Recent Codex item", Cwd: m.opts.Cwd, Modified: 1000},
	}

	rows := sessionLines(m)
	byTitle := map[string]render.SessionRow{}
	for _, r := range rows {
		byTitle[r.Name] = r
	}
	require.That(t, byTitle["Pi using Claude model"].Short == "π", byTitle["Pi using Claude model"])
	require.That(t, byTitle["Unpublished codex run"].Short == "C1", byTitle["Unpublished codex run"])
	require.That(t, byTitle["Archived engine task"].Short == "", byTitle["Archived engine task"])
	require.That(t, byTitle["Remote shared-id task"].Short == "R9", byTitle["Remote shared-id task"])

	require.That(t, byTitle["Recent Pi item"].Short == "π" && byTitle["Recent Codex item"].Short == "C1", rows)

	// 6. Resume picker row renders Short without modifying label text.
	resRow := ansi.Strip(m.resumeRow(option{label: "Recent Codex item", short: "C1", detail: "mogu", meta: "2m"}, 50, false, 2))
	require.Thatf(t, strings.Contains(resRow, "C1 Recent Codex item"), "resumeRow=%q", resRow)
	require.Thatf(t, ansi.StringWidth(resRow) <= 50, "resumeRow overflow: %q", resRow)
}

func TestTUIVisitedRemoteWatchClearsStaleBackendIdentityOnReconnect(t *testing.T) {
	m, _ := activeFixture(t)
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})

	b, url := newFakeDaemon(t)
	b.on(proto.MethodSessionsLive, liveRows(proto.SessionInfo{
		Session: "s-rem", LogicalID: "log-rem", Source: "codex-work",
		Title: "Remote task", Cwd: "/remote/app", Phase: proto.PhaseLive, Status: proto.StatusWorking,
	}))
	require.NoError(t, config.AddVerifiedDaemon(url, "Remote", harnessCredential, true))

	infos := map[string]proto.DaemonInfo{}
	var targets []DaemonTarget
	switchConnect(m, infos, nil, &targets)

	// Previously visited remote daemon parked with initial backend presentation metadata.
	remoteTab := newTab()
	remoteTab.id = 999
	remoteTab.logicalID = "log-rem"
	remoteTab.snapshot.Meta.Title = "Remote task"
	remoteTab.cwd = "/remote/app"
	remoteTab.source = "codex-work"
	s := &daemonScope{
		key:     url,
		url:     url,
		visited: true,
		info: proto.DaemonInfo{
			PID:       101,
			StartedAt: 1000,
			Hostname:  "remote-box",
			Backends: map[string]view.BackendIdentity{
				"codex-work": {Name: "Codex Work", Short: "C1", Logo: "hex-knot"},
			},
		},
		tabs: []*tab{remoteTab},
		cards: map[*tab]parkedCard{
			remoteTab: {status: "working", backend: "codex-work", backendLabel: "Codex Work"},
		},
	}
	m.parked[url] = s

	rowShort := func(title string) string {
		for _, r := range sessionLines(m) {
			if r.Name == title {
				return r.Short
			}
		}
		t.Fatalf("sidebar row %q not found", title)
		return ""
	}

	require.That(t, s.backendIdentity("codex-work") == (view.BackendIdentity{Name: "Codex Work", Short: "C1", Logo: "hex-knot"}), s.info.Backends)
	require.That(t, rowShort("Remote task") == "C1", rowShort("Remote task"))

	// 1. Reconnect to a restarted remote daemon that omits Backends (nil):
	// stale Short and Logo must be cleared while preserving prior process identity.
	infos[url] = proto.DaemonInfo{PID: 202, StartedAt: 2000, Hostname: "remote-box"}
	v := watchStep(t, m.startWatch(s.item(), 0))
	m.receiveWatch(v)
	require.Thatf(t, s.backendIdentity("codex-work") == (view.BackendIdentity{}), "stale metadata retained after omitted Backends: %+v", s.info.Backends)
	require.Thatf(t, rowShort("Remote task") == "", "stale Short displayed after omitted Backends: %q", rowShort("Remote task"))
	require.That(t, s.info.PID == 101 && s.info.StartedAt == 1000, s.info)

	// 2. Reconnect with valid new metadata: adopted cleanly.
	infos[url] = proto.DaemonInfo{
		PID:       203,
		StartedAt: 3000,
		Hostname:  "remote-box",
		Backends: map[string]view.BackendIdentity{
			"codex-work": {Name: "Codex New", Short: "C9", Logo: "hex-knot"},
		},
	}
	v = watchStep(t, m.startWatch(s.item(), 0))
	m.receiveWatch(v)
	require.That(t, s.backendIdentity("codex-work") == (view.BackendIdentity{Name: "Codex New", Short: "C9", Logo: "hex-knot"}), s.info.Backends)
	require.That(t, rowShort("Remote task") == "C9", rowShort("Remote task"))
	require.That(t, s.info.PID == 101 && s.info.StartedAt == 1000, s.info)

	// 3. Reconnect to a restarted remote daemon returning an explicit empty Backends map:
	// stale Short and Logo must again be cleared.
	infos[url] = proto.DaemonInfo{
		PID:       204,
		StartedAt: 4000,
		Hostname:  "remote-box",
		Backends:  map[string]view.BackendIdentity{},
	}
	v = watchStep(t, m.startWatch(s.item(), 0))
	m.receiveWatch(v)
	require.Thatf(t, s.backendIdentity("codex-work") == (view.BackendIdentity{}), "stale metadata retained after empty Backends: %+v", s.info.Backends)
	require.Thatf(t, rowShort("Remote task") == "", "stale Short displayed after empty Backends: %q", rowShort("Remote task"))
	require.That(t, s.info.PID == 101 && s.info.StartedAt == 1000, s.info)

	// 4. Subsequent reconnect with valid metadata adopts the new Short and Logo.
	infos[url] = proto.DaemonInfo{
		PID:       205,
		StartedAt: 5000,
		Hostname:  "remote-box",
		Backends: map[string]view.BackendIdentity{
			"codex-work": {Name: "Codex Final", Short: "CX", Logo: "hex-knot"},
		},
	}
	v = watchStep(t, m.startWatch(s.item(), 0))
	m.receiveWatch(v)
	require.That(t, s.backendIdentity("codex-work") == (view.BackendIdentity{Name: "Codex Final", Short: "CX", Logo: "hex-knot"}), s.info.Backends)
	require.That(t, rowShort("Remote task") == "CX", rowShort("Remote task"))
	require.That(t, s.info.PID == 101 && s.info.StartedAt == 1000, s.info)

	m.stopWatch(url)
}
