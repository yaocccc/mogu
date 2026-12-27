package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func deliveryPreview(t *testing.T, setup func(*fakeDaemon)) (*Model, *fakeDaemon, *inboxPreview) {
	t.Helper()
	m, d := wideFixture(t)
	if setup != nil {
		setup(d)
	}
	v := &m.board.preview
	t.Cleanup(func() { v.selectTask(m, nil, proto.InboxItem{}, false) })
	item := proto.InboxItem{LogicalID: "one", Kind: "unread"}
	previewDrain(t, m, v, v.selectTask(m, &m.daemonScope, item, true))
	queued(d)
	v.view(m, 65, 20, true)
	return m, d, v
}

func TestInboxPreviewNavigationBeforeWrite(t *testing.T) {
	for _, method := range []string{proto.MethodSessionSubmit, proto.MethodSessionDialog} {
		t.Run(method, func(t *testing.T) {
			m, d, v := deliveryPreview(t, func(d *fakeDaemon) {
				if method == proto.MethodSessionDialog {
					d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
						s := snapshot("one")
						s.Meta.LogicalID = "one"
						s.Meta.Dialogs = []proto.Dialog{{ID: "d", Method: "input", Title: "Where?"}}
						return s, nil
					})
				}
			})
			v.input(m, key('a'))
			_, send := v.input(m, key(tea.KeyEnter))
			old := v.child
			v.selectTask(m, nil, proto.InboxItem{}, false)
			if send == nil || old.ctx.Err() != nil {
				t.Fatal("navigation cancelled the action before its write")
			}
			if msg := send(); msg != nil {
				t.Fatalf("unexpected send failure %T", msg)
			}
			if f := req(t, d); f.Method != method {
				t.Fatal(f.Method)
			}
			response := <-old.conn.Events()
			v.update(m, previewMsg{old, wireMsg{Message: response}})
			if old.ctx.Err() == nil || len(v.saved) != 0 {
				t.Fatal("did not release after detached success")
			}
			noRequest(t, d)
		})
	}
}

func TestInboxPreviewDetachedRefusal(t *testing.T) {
	release := make(chan struct{})
	m, d, v := deliveryPreview(t, func(d *fakeDaemon) {
		d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) {
			select {
			case <-release:
			case <-t.Context().Done():
			}
			return nil, &proto.Error{Code: proto.CodeUnavailable, NotDelivered: true}
		})
		d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeNotFound}
		})
	})
	item, old := v.item, v.child
	v.input(m, key('a'))
	_, send := v.input(m, key(tea.KeyEnter))
	done := make(chan tea.Msg, 1)
	go func() { done <- send() }()
	if req(t, d).Method != proto.MethodSessionSubmit {
		t.Fatal("submit did not reach daemon")
	}
	v.selectTask(m, nil, proto.InboxItem{}, false)
	previewDrain(t, m, v, v.selectTask(m, &m.daemonScope, item, true))
	v.view(m, 65, 20, true)
	v.input(m, key('b'))
	if _, again := v.input(m, key(tea.KeyEnter)); again != nil {
		t.Fatal("reopened owner repeated an outstanding write")
	}
	close(release)
	if msg := <-done; msg != nil {
		t.Fatalf("lost ordered reply: %T", msg)
	}
	v.update(m, previewMsg{old, wireMsg{Message: <-old.conn.Events()}})
	if v.child.cur.editor.Value() != "b" || len(v.child.cur.uncertain) != 0 || old.ctx.Err() == nil {
		t.Fatal("refusal did not settle on the owning editor")
	}
	v.child.cur.setDraft("")
	v.input(m, key('r', tea.ModCtrl))
	if v.child.cur.editor.Value() != "a" {
		t.Fatal("pre-admission refusal lost the original draft")
	}
}

func TestInboxPreviewNewerDraft(t *testing.T) {
	m, d, v := deliveryPreview(t, nil)
	item := v.item
	v.input(m, key('a'))
	_, send := v.input(m, key(tea.KeyEnter))
	if send == nil || send() != nil {
		t.Fatal("missing write")
	}
	first := req(t, d)
	p, _ := decode[proto.SubmitParams](first.Params)
	v.input(m, key('b'))
	v.selectTask(m, nil, proto.InboxItem{}, false)
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{LogicalID: "one", OperationID: p.OperationID, State: "failed", NotDelivered: true}, nil
	})
	previewDrain(t, m, v, v.selectTask(m, &m.daemonScope, item, true))
	if got := v.child.cur.editor.Value(); got != "b" {
		t.Fatalf("overwrote newer draft with %q", got)
	}
	v.child.cur.setDraft("")
	v.view(m, 65, 20, true)
	v.input(m, key('r', tea.ModCtrl))
	if v.child.cur.editor.Value() != "a" {
		t.Fatal("rejected draft unavailable")
	}
}

func TestInboxPreviewHiddenComposer(t *testing.T) {
	m, d, v := deliveryPreview(t, nil)
	v.input(m, key('a'))
	v.view(m, 40, 5, true)
	v.input(m, key('b'))
	v.input(m, tea.PasteMsg{Content: "abc"})
	_, submit := v.input(m, key(tea.KeyEnter))
	if submit != nil || v.child.cur.editor.Value() != "a" {
		t.Fatal("hidden editor accepted input")
	}
	noRequest(t, d)
}

func TestInboxPreviewExit(t *testing.T) {
	for _, stage := range []string{"visible", "saved", "pending"} {
		t.Run(stage, func(t *testing.T) {
			m, _, v := deliveryPreview(t, nil)
			v.input(m, key('a'))
			if stage == "pending" {
				v.input(m, key(tea.KeyEnter))
			}
			if stage != "visible" {
				v.selectTask(m, nil, proto.InboxItem{}, false)
			}
			if m.requestExit() != nil || m.top() == nil {
				t.Fatal("quit without confirming discard")
			}
		})
	}
}

func TestInboxPreviewRetryDeferred(t *testing.T) {
	full := view.Item{ID: "answer", Role: "assistant", Text: "Complete answer after conflict"}
	body := raw(full)
	m, d, v := deliveryPreview(t, func(d *fakeDaemon) {
		d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
			s := snapshot("one")
			s.Meta.LogicalID = "one"
			s.Items = []view.Item{{ID: full.ID, Role: full.Role, Text: "answer", DeferredBytes: len(body)}}
			return s, nil
		})
		d.on(proto.MethodSessionItemChunk, func(proto.Frame) (any, *proto.Error) {
			return nil, &proto.Error{Code: proto.CodeConflict}
		})
	})
	_, cmd := v.input(m, key(tea.KeyPgUp))
	if cmd == nil || cmd() != nil {
		t.Fatal("missing first chunk request")
	}
	patch := proto.Patch{Session: "one", Revision: 4}
	v.update(m, previewMsg{v.child, wireMsg{Message: client.Message{Frame: proto.Frame{Event: proto.EventSessionPatch, Data: raw(patch)}}}})
	v.update(m, previewMsg{v.child, wireMsg{Message: <-v.child.conn.Events()}})
	for i := range 2 {
		v.view(m, 65, 20, true)
		if i == 1 {
			d.on(proto.MethodSessionItemChunk, func(proto.Frame) (any, *proto.Error) {
				return proto.SessionItemChunk{Revision: 4, Data: body, Done: true, Next: len(body)}, nil
			})
		}
		_, retry := v.input(m, key(tea.KeyPgUp))
		if retry == nil {
			t.Fatalf("could not retry after revision/conflict (attempt %d)", i+1)
		}
		previewDrain(t, m, v, retry)
	}
	if rows := ansi.Strip(strings.Join(v.view(m, 65, 20, true), "\n")); !strings.Contains(rows, full.Text) {
		t.Fatalf("full message not restored: revision=%d, rows=%s", v.child.cur.snapshot.Revision, rows)
	}
}
