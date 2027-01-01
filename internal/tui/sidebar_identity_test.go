package tui

import (
	"testing"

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
