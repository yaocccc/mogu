package tui

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestInitialLiveTabs(t *testing.T) {
	m, _ := wideFixture(t)
	cur, cwd := m.cur, m.opts.Cwd
	m.sideFocus = true
	cur.editor.SetValue("draft") // a draft in progress keeps the view
	existing := m.addTab(cwd)
	existing.file = "/saved"
	list := proto.SessionsLive{Sessions: []proto.SessionInfo{
		{Session: "one", Cwd: "/work/other", Status: proto.StatusIdle},
		{Session: "existing", File: "/saved"},
		{Session: "two", File: "/other/file", Cwd: "/work/second", Status: proto.StatusWorking},
		{Session: "one", Cwd: "/work/other"},
	}}
	event(m, proto.EventSessionsLive, list)
	if len(m.tabs) != 4 || m.tabs[2].session != "one" || m.tabs[3].session != "two" || m.tabs[2].cwd != "/work/other" || !m.tabs[2].subscribing || !m.tabs[3].subscribing {
		t.Fatal("live handles not subscribed in order or already-open file duplicated")
	}
	require.That(t, m.cur == cur && m.opts.Cwd == cwd && m.sideFocus && cur.draftOnly(), "background open changed the current project, tab, draft or focus")
	m.closeTab(m.tabs[2])
	list.Sessions = append(list.Sessions, proto.SessionInfo{Session: "later"})
	event(m, proto.EventSessionsLive, list)
	m.disconnected()
	m.liveReady(list)
	require.That(t, len(m.tabs) == 3 && m.byHandle("one") == nil && m.byHandle("later") == nil, "later event or reconnect opened tabs again")
	// An untouched draft gives way to the first live session.
	m.switchDaemon("other", false, "ws://other", m.dial, false)
	m.liveReady(list)
	if m.byHandle("later") == nil || m.cur.session != "one" {
		t.Fatalf("new daemon did not open its live tabs and view the first: %q", m.cur.session)
	}
	// Unless startup names its own session.
	m.switchDaemon("third", false, "ws://third", m.dial, false)
	m.startup, m.opts.Continue = true, true
	m.liveReady(list)
	require.That(t, m.byHandle("one") != nil && m.cur.session == "", "--continue lost to the first live session")
}
