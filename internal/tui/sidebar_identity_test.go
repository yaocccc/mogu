package tui

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestSidebarIdentityPrecedence(t *testing.T) {
	scope := &daemonScope{key: "one"}
	row := func(id, file, handle string) sideItem {
		return sideItem{scope: scope, entry: sideEntry{sum: proto.SessionSummary{LogicalID: id, File: file}, session: handle}}
	}
	items := []sideItem{
		row("", "/a/../file", ""),
		row("", "", "handle"),
		row("other", "/file", "handle"),
		row("owner", "/moved", "new-handle"),
	}
	for _, tt := range []struct {
		id, file, handle string
		want             int
	}{
		{"owner", "/file", "handle", 3},   // exact identity beats earlier aliases
		{"missing", "/file", "handle", 1}, // last alias, not the conflicting ID
		{"", "/file", "", 2},
		{"missing", "/file", "", 0},
		{"", "", "", -1},
	} {
		if got := sideMatch(items, tt.id, tt.file, tt.handle); got != tt.want {
			t.Errorf("lookup %+v: got %d", tt, got)
		}
	}

	x := &tab{logicalID: "owner", file: "/file", session: "handle"}
	if x.matchesLive(proto.SessionInfo{LogicalID: "other", File: x.file, Session: x.session}) ||
		!x.matchesLive(proto.SessionInfo{LogicalID: "owner", File: "/moved"}) ||
		!x.matchesLive(proto.SessionInfo{File: "/a/../file"}) || !x.matchesLive(proto.SessionInfo{Session: x.session}) {
		t.Fatal("tab metadata must prefer logical ID over file and handle")
	}
}

func TestSidebarDiscoveryAliases(t *testing.T) {
	// A live card awaiting a durable ID may bind by handle, never by file.
	x := &tab{file: "/file", session: "reused", summary: &proto.SessionInfo{}}
	m := &Model{summaries: []*tab{x}}
	if m.takeSummary(recentTarget{file: x.file, session: "different"}) != nil {
		t.Fatal("file alone took a discovery card")
	}
	x.logicalID = "old"
	if m.takeSummary(recentTarget{logicalID: "other", session: x.session}) != nil {
		t.Fatal("reused handle took a different logical session")
	}
	if m.takeSummary(recentTarget{logicalID: x.logicalID, session: "new"}) != x || len(m.summaries) != 0 {
		t.Fatal("durable session did not absorb its own card")
	}

	// The same process may reuse a handle. Neither that handle nor the
	// shared filename can rebind the old tab.
	m.tabs = []*tab{x}
	x.summary = nil
	live := proto.SessionInfo{LogicalID: "other", Session: x.session, File: x.file, Status: proto.StatusWorking}
	m.mergeLive(&m.daemonScope, []proto.SessionInfo{live}, true, true)
	if len(m.tabs) != 2 || m.tabs[0] != x || x.logicalID != "old" || m.tabs[1].logicalID != "other" || m.tabs[1].summary == nil {
		t.Fatal("conflicting logical sessions merged", m.tabs)
	}
}

func TestSidebarSourceHistory(t *testing.T) {
	// The workspace was parked. The watch can enrich its card by ID but
	// cannot bind a new handle, override its status or claim it by path.
	now := time.UnixMilli(1_000_000)
	row := proto.SessionSummary{LogicalID: "owner", File: "/file", Title: "Saved", Modified: 1}
	update := proto.SessionInfo{LogicalID: "owner", Session: "new", Modified: now.Add(-time.Minute).UnixMilli(), Status: proto.StatusWorking}
	s := &daemonScope{
		openedLive: true,
		running: []proto.SessionInfo{
			{File: row.File, Session: "unrelated", Title: "Not ours", Modified: now.UnixMilli()},
			update,
		},
		recent: []proto.SessionSummary{row, {File: row.File}, row},
	}
	src := sideSource{scope: s, now: now, host: "Workspace", live: []sideItem{{scope: s, entry: sideEntry{sum: row}}}}
	src.live[0].activity.Status = "done"
	src.mergeRunning(false, true)
	rows := src.history(s.recent)
	if len(rows) != 1 || len(src.extras()) != 0 || rows[0].entry.session != "" || rows[0].scope != s {
		t.Fatal("duplicate or misbound card", rows)
	}
	if r := rows[0].row; r.Name != "Saved" || r.Host != src.host || r.Status != "done" || r.Age != "1m" {
		t.Fatal("untrusted watch metadata", r)
	}
	if s.recent[0] != row || s.running[1].Session != update.Session {
		t.Fatal("projection changed the daemon's history or handle")
	}
}

func TestSidebarFocusIdentity(t *testing.T) {
	a := sideItem{scope: &daemonScope{key: "one"}, tab: &tab{}, entry: sideEntry{session: "handle"}}
	b := a
	b.tab = &tab{}
	if a.same(b) {
		t.Fatal("different local tabs share a temporary handle")
	}
	b.tab = a.tab
	b.entry.sum.LogicalID = "bound"
	if !a.same(b) {
		t.Fatal("binding the same tab lost focus")
	}
	a.entry.sum.LogicalID = "old"
	if a.same(b) {
		t.Fatal("a rebound tab retained the old identity")
	}
	a.entry.sum.LogicalID = "bound"
	b.scope = &daemonScope{key: "two"}
	if a.same(b) {
		t.Fatal("identical IDs matched across daemons")
	}
}
