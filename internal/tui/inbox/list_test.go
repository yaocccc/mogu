package inbox

import (
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"slices"
	"testing"
)

func TestListPriority(t *testing.T) {
	rows := []Task{}
	for i, kind := range []string{"working", "unread", "waiting", "error", "waiting", "working", "unread", "error"} {
		title := string(rune('A' + i))
		rows = append(rows, New(proto.InboxItem{LogicalID: title, Title: title, Kind: kind, At: int64(i)}, "a", "dev", "repo", "", "", false, i18n.English))
	}
	before := slices.Clone(rows)
	var l List
	l.Replace(rows, i18n.English)
	var titles string
	for _, v := range l.Tasks {
		titles += v.Title
	}
	if titles != "CEHDGBAF" || !slices.Equal(before, rows) {
		t.Fatalf("priority/order=%q", titles)
	}
	l.Move(1, false)
	if l.Current().Title != "E" {
		t.Fatal(l.Current())
	}
	rows[4].Kind = "working"
	l.Replace(rows, i18n.English)
	if l.Current().Title != "E" {
		t.Fatal("selection jumped")
	}
	l.Move(1, true)
	if l.Current().Title != "C" {
		t.Fatal("next did not wrap over work")
	}
	l.Toggle("waiting")
	l.Replace(rows, i18n.English)
	if l.Current().Title != "H" {
		t.Fatal("folded task selected")
	}
}

func TestListLocalizedAndClean(t *testing.T) {
	item := proto.InboxItem{LogicalID: "id", Kind: "waiting", Title: "\x1b[31mFix\x1b[0m\nlogin", Summary: "Approve?\nYes"}
	a := New(item, "a", "dev\a", "my\tapp", "", "", true, i18n.Chinese)
	item.Kind = "working"
	b := New(item, "b", "remote", "app", "", "", false, i18n.Chinese)
	var l List
	l.Replace([]Task{a, a, b}, i18n.Chinese)
	if len(l.Tasks) != 2 || len(l.Rows) != 5 || l.Rows[0].Group.Title != "待处理" || l.Rows[3].Group.Title != "进行中" || a.Title != "Fix login" || a.Project != "my app" || a.Host != "dev" || b.Summary != "" {
		t.Fatal(l)
	}
	l.Select(2)
	if l.Cursor != 1 || !l.Current().Offline {
		t.Fatal("summary click")
	}
	l.Host = "b"
	l.Replace([]Task{a, b}, i18n.Chinese)
	if len(l.Tasks) != 1 || l.Current().Host != "remote" {
		t.Fatal(l)
	}
	l.Host = ""
	l.Query = "APPROVE"
	l.Replace([]Task{a, b}, i18n.Chinese)
	if len(l.Tasks) != 1 || l.Current().Key != a.Key {
		t.Fatal(l)
	}
}
