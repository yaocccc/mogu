package sidebar

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestChildActivity(t *testing.T) {
	child := proto.SessionInfo{LogicalID: "a", DelegatedBy: "p", Hidden: true, Status: proto.StatusWorking}
	a := Activity{Status: "done"}
	a.AddChild(child.LogicalID, VisibleStatus(child))
	if a.Status != "done" || a.Active() || RunningStatus(child) != "working" {
		t.Fatal("archived work leaked or changed its own activity", a)
	}
	child.Status = proto.StatusWaiting
	a.AddChild(child.LogicalID, VisibleStatus(child))
	a.AddChild("b", "working")
	a.AddChild("c", "input")
	if !a.Active() || a.Status != "input" || a.WaitingChild != "a" {
		t.Fatal("lost first pending request", a)
	}
	child.DelegatedBy = ""
	if VisibleStatus(child) != "" {
		t.Fatal("a hidden parent is not a waiting child")
	}
	a = Activity{Status: "input"}
	a.AddChild("b", "working")
	if a.Status != "input" || a.WaitingChild != "" {
		t.Fatal("child replaced the parent's own question", a)
	}
}

func TestReplyModified(t *testing.T) {
	var s proto.Snapshot
	s.Meta.Modified = 3
	s.Meta.Working.Ended = time.UnixMilli(42)
	reply := view.Item{Role: "assistant", Text: "answer"}
	for _, item := range []view.Item{{Role: "user"}, {Role: "assistant", Error: true}} {
		s.Items = []view.Item{reply, item, {Role: "assistant", Text: " "}}
		if got := ReplyModified(&s); got != 3 {
			t.Errorf("looked past %s: %d", item.Role, got)
		}
	}
	s.Items = []view.Item{reply}
	if got := ReplyModified(&s); got != 42 {
		t.Errorf("completed reply: %d", got)
	}
	s.Meta.Modified = 55
	if got := ReplyModified(&s); got != 55 {
		t.Errorf("lost later modification: %d", got)
	}
}
