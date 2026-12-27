package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestInboxPreviewDialogDraft(t *testing.T) {
	for _, change := range []string{"same", "binding", "occurrence", "new-id", "resolved"} {
		t.Run(change, func(t *testing.T) {
			s := snapshot("one")
			s.Meta.LogicalID, s.Meta.BindingEpoch = "one", 1
			s.Meta.Dialogs = []proto.Dialog{{ID: "d", Method: "input", Created: 100, BindingEpoch: 1, Options: []string{"suggestion"}}}
			m, d, v := deliveryPreview(t, func(d *fakeDaemon) {
				d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
			})
			item := v.item
			v.input(m, key('a'))
			v.selectTask(m, nil, proto.InboxItem{}, false)
			switch change {
			case "binding":
				s.Meta.BindingEpoch++
				s.Meta.Dialogs[0].BindingEpoch++
			case "occurrence":
				s.Meta.Dialogs[0].Created++
			case "new-id":
				s.Meta.Dialogs[0].ID = "replacement"
			case "resolved":
				s.Meta.Dialogs = nil
			}
			previewDrain(t, m, v, v.selectTask(m, &m.daemonScope, item, true))
			v.view(m, 65, 20, true)
			p := v.child.cur.ask
			if change == "same" {
				if p == nil || p.kind != kindInput || p.edit.Value() != "a" {
					t.Fatal("dialog edit lost on navigation")
				}
			} else if v.hasLocalInput() || p != nil && p.edit.Value() != "" {
				t.Fatal("stale dialog draft survived replacement")
			}
			for _, f := range queued(d) {
				if f.Method == proto.MethodSessionDialog {
					t.Fatal("restoring a draft sent an answer")
				}
			}
		})
	}
}

func TestInboxPreviewQuestionDraft(t *testing.T) {
	m, _, v := deliveryPreview(t, func(d *fakeDaemon) {
		d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
			s := snapshot("one")
			s.Meta.LogicalID = "one"
			s.Meta.Dialogs = []proto.Dialog{{ID: "q", Method: "select", Questionnaire: &view.Questionnaire{
				Questions: []view.Question{{Question: "What?", MultiSelect: true, Options: []string{"first"}}},
			}}}
			return s, nil
		})
	})
	item := v.item
	for _, k := range []rune{' ', tea.KeyDown, ' ', 'x'} {
		v.input(m, key(k))
	}
	v.selectTask(m, &m.daemonScope, item, false)
	previewDrain(t, m, v, v.selectTask(m, &m.daemonScope, item, true))
	v.view(m, 65, 20, true)
	p := v.child.cur.ask
	if p == nil || p.quest == nil || !p.quest.input || p.edit.Value() != "x" || len(p.quest.choices) != 1 || p.quest.choices[0] != "first" {
		t.Fatal("disconnect lost the custom editor or checked options")
	}
	v.selectTask(m, nil, proto.InboxItem{}, false)
	if m.requestExit() != nil || m.top() == nil {
		t.Fatal("quit without confirming discard of a saved dialog draft")
	}
}
