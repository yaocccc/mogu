package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Drive the same ordered reader as the preview; don't consume from the main connection.
func previewDrain(t *testing.T, m *Model, v *inboxPreview, cmd tea.Cmd) {
	t.Helper()
	pending := 0
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch msg := c().(type) {
		case tea.BatchMsg:
			for _, one := range msg {
				walk(one)
			}
		case nil:
			pending++
		default:
			ok, follow := v.update(m, msg)
			if !ok {
				t.Fatalf("untagged preview event %T", msg)
			}
			walk(follow)
		}
	}
	walk(cmd)
	for pending > 0 {
		pending--
		select {
		case frame := <-v.child.conn.Events():
			_, follow := v.update(m, previewMsg{v.child, wireMsg{Message: frame}})
			walk(follow)
		case <-time.After(2 * time.Second):
			t.Fatal("missing response")
		}
	}
}

func TestInboxPreviewIsolation(t *testing.T) {
	m, local := wideFixture(t)
	parent := m.cur
	parent.setDraft("workspace draft")
	parent.unread = true
	remote, address := newFakeDaemon(t)
	m.startKey = "other"
	m.startDial = func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
		c, err := client.Dial(ctx, address, harnessCredential)
		return c, proto.DaemonInfo{}, err
	}
	scope := &daemonScope{key: "other"}
	remote.on(proto.MethodSessionSubscribe, func(f proto.Frame) (any, *proto.Error) {
		s := snapshot("one")
		s.Meta.LogicalID = "one"
		s.Items[0].Text = "worker output"
		s.ItemBase = 1
		return s, nil
	})
	remote.on(proto.MethodSessionHistory, func(f proto.Frame) (any, *proto.Error) {
		return proto.SessionHistoryPage{Revision: 3, Items: []view.Item{{ID: "first", Role: "user", Text: "earlier context"}}}, nil
	})
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{LogicalID: "one", Kind: "unread"}
	previewDrain(t, m, &v, v.selectTask(m, scope, item, true))
	if v.selectTask(m, scope, item, true) != nil {
		t.Fatal("selection restarted")
	}
	if req(t, remote).Method != proto.MethodSessionOpen || req(t, remote).Method != proto.MethodSessionSubscribe {
		t.Fatal("cold preview must open then subscribe")
	}
	for _, size := range [][2]int{{60, 24}, {32, 14}, {14, 8}, {2, 1}} {
		rows := v.view(m, size[0], size[1], true)
		if len(rows) != size[1] {
			t.Fatal("bad height")
		}
		for _, row := range rows {
			if ansi.StringWidth(row) != size[0] {
				t.Fatalf("width %d: %q", size[0], row)
			}
		}
	}
	body := func() string { return ansi.Strip(strings.Join(v.view(m, 62, 24, true), "\n")) }
	if !strings.Contains(body(), "worker output") {
		t.Fatal(body())
	}
	_, cmd := v.input(m, key(tea.KeyPgUp))
	previewDrain(t, m, &v, cmd)
	if !strings.Contains(body(), "earlier context") {
		t.Fatal(body())
	}
	old := v.child
	_, cmd = v.input(m, tea.PasteMsg{Content: "remote draft"})
	previewDrain(t, m, &v, cmd)
	previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true))
	if old.ctx.Err() == nil || strings.Contains(body(), "remote draft") || m.cur != parent || len(m.tabs) != 1 || !parent.unread || parent.editor.Value() != "workspace draft" {
		t.Fatal("parent or other host mutated")
	}
	if _, follow := v.update(m, previewMsg{old, wireMsg{closed: true}}); follow != nil || !v.child.cur.ready {
		t.Fatal("applied stale disconnect")
	}
	if req(t, local).Method != proto.MethodSessionOpen || req(t, local).Method != proto.MethodSessionSubscribe {
		t.Fatal("wrong destination")
	}
	previewDrain(t, m, &v, v.selectTask(m, scope, item, true))
	if v.child.cur.editor.Value() != "remote draft" {
		t.Fatal("lost isolated draft")
	}
	v.selectTask(m, scope, item, false)
	if v.child != nil {
		t.Fatal("kept disconnected subscription")
	}
}

func TestInboxPreviewDialogAndSend(t *testing.T) {
	m, d := wideFixture(t)
	s := snapshot("a")
	s.Meta.LogicalID = "L"
	s.Meta.BindingEpoch = 3
	s.Meta.Dialogs = []proto.Dialog{{ID: "d", Method: "input", BindingEpoch: 3, Title: "Which project?"}}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
	d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{Session: "a", LogicalID: "L", Kind: "waiting"}
	previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true))
	if !strings.Contains(ansi.Strip(strings.Join(v.view(m, 65, 20, true), "\n")), "Which project?") {
		t.Fatal("missing question")
	}
	press := func(k tea.KeyPressMsg) {
		_, cmd := v.input(m, k)
		previewDrain(t, m, &v, cmd)
	}
	press(key('n'))
	press(key(tea.KeyEnter))
	press(key(tea.KeyEnter))
	answers := 0
	for _, f := range queued(d) {
		if f.Method == proto.MethodSessionDialog {
			answers++
			r, err := decode[proto.DialogResponse](f.Params)
			if err != nil || r.Session != "a" || r.Dialog != "d" || r.BindingEpoch == nil || *r.BindingEpoch != 3 || r.Value == nil || *r.Value != "n" {
				t.Fatalf("bad dialog response %+v", r)
			}
		} else if f.Method != proto.MethodSessionSubscribe && f.Method != proto.MethodSessionCommands && f.Method != proto.MethodSessionModels && f.Method != proto.MethodModelsPreview {
			t.Fatal(f.Method)
		}
	}
	if answers != 1 {
		t.Fatalf("sent %d answers", answers)
	}
	s.Meta.Dialogs = nil
	patch := proto.Patch{Session: "a", Revision: 4, Meta: &s.Meta}
	_, cmd := v.update(m, previewMsg{v.child, wireMsg{Message: client.Message{Frame: proto.Frame{Event: proto.EventSessionPatch, Data: raw(patch)}}}})
	previewDrain(t, m, &v, cmd)
	v.view(m, 65, 20, true)
	press(key('j'))
	press(key(tea.KeyEnter))
	press(key(tea.KeyEnter))
	f := req(t, d)
	p, err := decode[proto.SubmitParams](f.Params)
	if err != nil || f.Method != proto.MethodSessionSubmit || p.Session != "a" || p.OperationID == "" || p.Text != "j" || p.RouteID != "fixture" {
		t.Fatalf("bad submission %s %+v", f.Method, p)
	}
	noRequest(t, d)
}

func TestInboxPreviewDialogueReplacedBeforeRedraw(t *testing.T) {
	m, d := wideFixture(t)
	s := snapshot("a")
	s.Meta.LogicalID = "L"
	s.Meta.BindingEpoch = 3
	s.Meta.Dialogs = []proto.Dialog{{ID: "old", Method: "confirm", BindingEpoch: 3, Title: "Run tests?"}}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{Session: "a", LogicalID: "L", Kind: "waiting"}
	previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true))
	queued(d)
	v.view(m, 70, 24, true)
	s.Meta.Dialogs = []proto.Dialog{{ID: "new", Method: "select", BindingEpoch: 3,
		Questionnaire: &view.Questionnaire{Questions: []view.Question{{
			Question: "Choose a project", Label: "Project", Options: []string{"one", "two"}, NoCustom: true,
		}}},
	}}
	patch := proto.Patch{Session: "a", Revision: 4, Meta: &s.Meta}
	_, cmd := v.update(m, previewMsg{v.child, wireMsg{Message: client.Message{Frame: proto.Frame{Event: proto.EventSessionPatch, Data: raw(patch)}}}})
	previewDrain(t, m, &v, cmd)
	// A keystroke targeting the previous prompt cannot accept a new one.
	_, cmd = v.input(m, key(tea.KeyEnter))
	previewDrain(t, m, &v, cmd)
	noRequest(t, d)
	panel := ansi.Strip(strings.Join(v.view(m, 70, 24, true), "\n"))
	if !strings.Contains(panel, "Choose a project") || !strings.Contains(panel, "等待回复") || v.child.lay.ask.y >= 12 {
		t.Fatal(panel)
	}
	v.input(m, key(tea.KeyDown))
	_, cmd = v.input(m, key(tea.KeyEnter))
	previewDrain(t, m, &v, cmd)
	var answer proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &answer)
	if answer.Dialog != "new" || answer.Answer == nil || strings.Join(answer.Answer.Choices, ",") != "two" {
		t.Fatalf("wrong question answered: %+v", answer)
	}
}

func TestInboxPreviewDetachedSubmitReconcilesWithoutRetry(t *testing.T) {
	m, d := wideFixture(t)
	m.cur.setDraft("not the preview")
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{LogicalID: "one", Kind: "unread"}
	open := func() { previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true)) }
	open()
	queued(d)
	v.view(m, 65, 20, true)
	v.input(m, key('j'))
	_, send := v.input(m, key(tea.KeyEnter))
	if send == nil || send() != nil {
		t.Fatal("expected an ordered write")
	}
	first := req(t, d)
	p, err := decode[proto.SubmitParams](first.Params)
	if err != nil || first.Method != proto.MethodSessionSubmit || p.OperationID == "" {
		t.Fatal("missing submit")
	}
	// The server received the message. Before its receipt reaches the UI
	// the operator selected another conversation, dropping the old peer.
	v.selectTask(m, nil, proto.InboxItem{}, false)
	d.on(proto.MethodOperationsGet, func(f proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeNotFound}
	})
	open()
	if v.child.cur.editor.Value() != "" || len(v.child.cur.uncertain) != 1 {
		t.Fatal("not_found cannot prove non-delivery")
	}
	v.selectTask(m, nil, proto.InboxItem{}, false)
	d.on(proto.MethodOperationsGet, func(f proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{LogicalID: "one", OperationID: p.OperationID, State: "failed", NotDelivered: true}, nil
	})
	open()
	lookups := 0
	for _, f := range queued(d) {
		switch f.Method {
		case proto.MethodOperationsGet:
			ref, err := decode[proto.OperationRef](f.Params)
			if err != nil || ref.OperationID != p.OperationID {
				t.Fatalf("queried the wrong receipt %v", ref)
			}
			lookups++
		case proto.MethodSessionSubmit:
			t.Fatal("resent after delivery ambiguity")
		}
	}
	if lookups != 2 || v.child.cur.editor.Value() != "j" || m.cur.editor.Value() != "not the preview" {
		t.Fatalf("incorrect recovery: %d lookups, preview %q, main %q", lookups, v.child.cur.editor.Value(), m.cur.editor.Value())
	}
}

func TestInboxPreviewDeferredResult(t *testing.T) {
	m, d := wideFixture(t)
	full := view.Item{ID: "answer", Role: "assistant", Text: "Complete answer from the daemon"}
	body := raw(full)
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		s := snapshot("a")
		s.Meta.LogicalID = "L"
		s.Items = []view.Item{{ID: full.ID, Role: full.Role, Text: "answer", DeferredBytes: len(body)}}
		return s, nil
	})
	d.on(proto.MethodSessionItemChunk, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionItemChunk{Revision: 3, Data: body, Done: true, Next: len(body)}, nil
	})
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{LogicalID: "L", Session: "a", Kind: "unread"}
	previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true))
	v.view(m, 64, 24, true)
	_, cmd := v.input(m, key(tea.KeyPgUp))
	previewDrain(t, m, &v, cmd)
	if !strings.Contains(ansi.Strip(strings.Join(v.view(m, 64, 24, true), "\n")), full.Text) {
		t.Fatal("PgUp left deferred result unavailable")
	}
}

func TestInboxPreviewEscAndApproval(t *testing.T) {
	m, d := wideFixture(t)
	s := snapshot("a")
	s.Meta.LogicalID = "L"
	s.Meta.BindingEpoch = 3
	s.Meta.Dialogs = []proto.Dialog{{ID: "d", Method: "select", BindingEpoch: 3, Title: "Run tests?", Options: []string{"Yes", "No"}}}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return s, nil })
	var v inboxPreview
	defer v.selectTask(m, nil, proto.InboxItem{}, false)
	item := proto.InboxItem{Session: "a", LogicalID: "L", Kind: "waiting"}
	previewDrain(t, m, &v, v.selectTask(m, &m.daemonScope, item, true))
	queued(d)
	v.view(m, 63, 25, true)
	if handled, cmd := v.input(m, key(tea.KeyEscape)); handled || cmd != nil {
		t.Fatal("Esc should move focus back without cancelling")
	}
	g := v.child.lay.ask
	click := tea.MouseClickMsg{X: g.x + 3, Y: g.y + g.optionY + 1, Button: tea.MouseLeft}
	_, cmd := v.input(m, click)
	previewDrain(t, m, &v, cmd)
	var reply proto.DialogResponse
	expect(t, d, proto.MethodSessionDialog, &reply)
	if reply.Value == nil || *reply.Value != "No" || reply.BindingEpoch == nil || *reply.BindingEpoch != 3 {
		t.Fatalf("unexpected mouse response: %+v", reply)
	}
	_, cmd = v.input(m, click)
	previewDrain(t, m, &v, cmd)
	noRequest(t, d)
}
