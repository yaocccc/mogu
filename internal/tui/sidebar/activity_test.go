package sidebar

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestVisibleStatus(t *testing.T) {
	for _, tt := range []struct {
		info         proto.SessionInfo
		own, visible string
	}{
		{proto.SessionInfo{Status: proto.StatusIdle}, "", ""},
		{proto.SessionInfo{Phase: proto.PhaseStarting}, "working", "working"},
		{proto.SessionInfo{Phase: proto.PhaseStarting, Status: proto.StatusWaiting}, "input", "input"},
		{proto.SessionInfo{Hidden: true, Status: proto.StatusWaiting}, "input", ""},
		{proto.SessionInfo{Hidden: true, DelegatedBy: "p", Status: proto.StatusWorking}, "working", ""},
		{proto.SessionInfo{Hidden: true, DelegatedBy: "p", Status: proto.StatusWaiting}, "input", "input"},
	} {
		if own, visible := RunningStatus(tt.info), VisibleStatus(tt.info); own != tt.own || visible != tt.visible {
			t.Errorf("%+v: own/visible = %q/%q, want %q/%q", tt.info, own, visible, tt.own, tt.visible)
		}
	}
}

func TestChildActivity(t *testing.T) {
	a := Activity{Status: "done"}
	a.AddChild("archived", "")
	if a.Active() || a.Status != "done" {
		t.Fatal("hidden child displaced completion", a)
	}
	a.AddChild("worker", "working")
	if !a.Active() || a.Status != "working" {
		t.Fatal("missing child activity", a)
	}
	a.AddChild("first", "input")
	a.AddChild("worker", "working")
	a.AddChild("second", "input")
	if !a.Active() || a.Status != "input" || a.WaitingChild != "first" {
		t.Fatal("lost the first waiting target", a)
	}
	a = Activity{Status: "input"}
	a.AddChild("worker", "working")
	if a.Status != "input" || a.WaitingChild != "" {
		t.Fatal("child displaced the parent's own question", a)
	}
}

func TestReplyModified(t *testing.T) {
	var s proto.Snapshot
	s.Meta.Modified = 3
	s.Meta.Working.Ended = time.UnixMilli(42)
	reply := view.Item{Role: "assistant", Text: "answer"}
	blank := view.Item{Role: "assistant", Text: " "}
	for _, stop := range []view.Item{{Role: "user"}, {Role: "assistant", Error: true}} {
		s.Items = []view.Item{reply, stop, blank}
		if got := ReplyModified(&s); got != 3 {
			t.Errorf("looked past %s: %d", stop.Role, got)
		}
	}
	s.Items = []view.Item{reply, blank}
	if got := ReplyModified(&s); got != 42 {
		t.Errorf("completed reply: %d", got)
	}
	s.Meta.Modified = 55
	if got := ReplyModified(&s); got != 55 {
		t.Errorf("lost later modification: %d", got)
	}
}
