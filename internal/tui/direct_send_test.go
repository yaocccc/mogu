package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func TestEchoOperationIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		item view.Item
		want int
	}{
		{"wrong ID", view.Item{Role: "user", OperationID: "other", Text: "caption", Images: []view.Image{imgA}}, 1},
		{"missing ID", view.Item{Role: "user", Text: "caption", Images: []view.Image{imgA}}, 1},
		{"assistant", view.Item{Role: "assistant", OperationID: "mine"}, 1},
		{"resized", view.Item{Role: "user", OperationID: "mine", Text: "rewritten", Images: []view.Image{imgB}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := &tab{echoes: []*echo{{op: "mine", run: "run", text: "caption", wireImages: []view.Image{imgA}}}}
			x.snapshot.Items = []view.Item{tc.item}
			x.settleEcho()
			require.That(t, len(x.echoes) == tc.want, "remaining echoes", len(x.echoes))
		})
	}
}

func TestSuccessiveInjections(t *testing.T) {
	for _, second := range []string{"B", "A"} {
		t.Run(second, func(t *testing.T) {
			m, x := nativeRouteFixture()
			x.snapshot.ItemBase, x.snapshot.Items = 1, nil
			x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{LogicalID: x.logicalID, OperationID: "run", State: "accepted"}}
			send := func(body string) string {
				x.setDraft(body)
				_ = m.send() // deliver receipts directly, without running the transport
				require.That(t, x.sendingOp != "", "not submitted", body)
				return x.sendingOp
			}
			update := func(id, state string) {
				m.operationUpdate(x, proto.OperationStatus{LogicalID: x.logicalID, OperationID: id, State: state, NotDelivered: state == "failed"})
			}
			a := send("A")
			update(a, "completed")
			b := send(second)
			items := m.historyDisplayItems(x)
			require.That(t, len(items) == 2 && items[0].Text == "A" && items[0].Role == "user" &&
				items[1].Text == second && items[1].Role == render.SendingRole && items[0].ID != items[1].ID, items)
			require.That(t, len(x.history()) == 0 && x.forkProblem(items[0].ID) == proto.ForkNoTurn)
			if second == "B" {
				update(b, "failed")
				items = m.historyDisplayItems(x)
				require.That(t, x.editor.Value() == "B" && len(items) == 1 && items[0].Text == "A", items, x.editor.Value())
				send("C")
				update("run", "completed")
				items = m.historyDisplayItems(x)
				require.That(t, len(items) == 1 && items[0].Text == "C" && items[0].Role == render.SendingRole, items)
				return
			}
			update(b, "accepted")
			got := m.historyDisplayItems(x)
			require.That(t, len(got) == 2 && got[1].Role == "user", got)
			update(b, "completed")
			x.snapshot.Items = []view.Item{{ID: "first", OperationID: a, Role: "user", Text: " A ", DeferredBytes: 100}}
			x.settleEcho()
			require.That(t, len(x.items()) == 3, "placeholder consumed an echo")
			x.snapshot.Items[0].DeferredBytes = 0
			for range 2 {
				m.reconcileOperations(x)
				x.settleEcho()
				got := m.historyDisplayItems(x)
				require.That(t, len(got) == 2 && got[0].ID == "first" && got[1].ID == items[1].ID, got)
			}
			x.snapshot.ItemBase = 0
			x.snapshot.Items = append([]view.Item{{ID: "older", Role: "user", Text: "A"}}, x.snapshot.Items...)
			x.settleEcho()
			require.That(t, len(x.items()) == 3, "prepend reused a native row")
			x.snapshot.Items = append(x.snapshot.Items, view.Item{ID: "second", OperationID: b, Role: "user", Text: "A"})
			x.settleEcho()
			require.That(t, len(x.items()) == 3 && x.items()[2].ID == "second", x.items())
		})
	}
}

func TestDirectSendingEcho(t *testing.T) {
	for _, mode := range []string{"idle", "busy"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			m.opts.Theme.Muted = "#123456"
			x.snapshot.Meta.Busy = mode == "busy"
			label := "正在发送…"
			if x.snapshot.Meta.Busy {
				m.setLanguage(i18n.English)
				label = "Sending…"
			}
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
			const body = "urgent [image1]"
			x.editor.SetValue(body)
			x.images = []view.Image{imgA}
			cmd := m.send()
			mustContain(t, m, "urgent", "[image1]", label)
			require.That(t, strings.Contains(x.doc.FullText(), label) && strings.Count(x.doc.FullText(), "urgent") == 1)
			dimmed := func() bool { return strings.Contains(x.doc.FullText(), "38;2;18;52;86murgent") }
			require.That(t, dimmed(), "sending message not muted")
			items := x.items()
			it := items[len(items)-1]
			require.That(t, it.Text == body && slices.Equal(it.Images, []view.Image{imgA}))
			if mode == "idle" {
				m.operationUpdate(x, proto.OperationStatus{OperationID: x.sendingOp, LogicalID: "L", State: "accepted", Seq: 1})
				require.That(t, !strings.Contains(screen(m), label) && strings.Count(x.doc.FullText(), "urgent") == 1)
			}
			drain(t, m, cmd)
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			require.That(t, p.Text == body && slices.Equal(p.Images, it.Images))
			require.That(t, !strings.Contains(screen(m), label))
			it.ID, it.OperationID = "native", p.OperationID
			x.snapshot.Items = append(x.snapshot.Items, it)
			x.dirty = true
			m.snapshotChanged(x, false)
			mustContain(t, m, "urgent")
			require.That(t, len(x.items()) == 1 && len(x.echoes) == 0 && strings.Count(x.doc.FullText(), "urgent") == 1)
			require.That(t, !dimmed(), "native message still muted")
			noQueuedRequest(t, d)
		})
	}
}

func TestInjectedEchoUntilNativeOrRunEnd(t *testing.T) {
	for _, mode := range []string{"metadata first", "completed first", "native first", "stop", "run receipt", "rebind"} {
		t.Run(mode, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			meta := &x.snapshot.Meta
			meta.Busy = true
			meta.PendingOperations = []proto.OperationStatus{{LogicalID: "L", OperationID: "run", State: "accepted"}}
			d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
			x.setDraft("urgent [image1]")
			x.images = []view.Image{imgA}
			cmd := m.send()
			it := x.items()[0]
			it.ID, it.OperationID = "native", x.sendingOp
			native := func() {
				x.snapshot.Items = append(x.snapshot.Items, it)
				m.snapshotChanged(x, false)
			}
			switch mode {
			case "metadata first":
				m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: x.sendingOp, State: "accepted"})
				m.reconcileOperations(x)
				require.That(t, len(x.echoes) == 1 && x.echoes[0].accepted, "gap before completion")
			case "native first":
				native()
			}
			drain(t, m, cmd)
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			m.reconcileOperations(x)
			if mode != "native first" {
				require.That(t, len(x.echoes) == 1 && x.echoes[0].accepted && !x.sending, "completion lost echo")
				require.That(t, x.items()[0].Text == p.Text && slices.Equal(x.items()[0].Images, p.Images))
				mustContain(t, m, "urgent")
				mustNotContain(t, m, "正在发送…")
			}
			switch mode {
			case "stop":
				meta.PendingOperations = nil
				m.reconcileOperations(x)
			case "run receipt":
				m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: "run", State: "failed", Reason: "interrupted"})
			case "rebind":
				meta.BindingEpoch++
				m.snapshotChanged(x, true)
			case "native first":
			default:
				x.snapshot.Items = append(x.snapshot.Items, view.Item{ID: "other", Role: "user", Text: p.Text})
				m.snapshotChanged(x, false)
				require.That(t, len(x.echoes) == 1, "same text without image settled injection")
				native()
			}
			require.That(t, len(x.echoes) == 0 && len(x.items()) == len(x.snapshot.Items), "stale echo")
			noQueuedRequest(t, d)
		})
	}
}

func TestInjectedEchoOutlivesEarlierRequest(t *testing.T) {
	for _, order := range []string{"event", "metadata", "accepted"} {
		m, d, x := boundWithModels(t)
		meta := &x.snapshot.Meta
		meta.Busy = true
		run := proto.OperationStatus{LogicalID: "L", OperationID: "run", State: "send_attempting"}
		meta.PendingOperations = []proto.OperationStatus{run}
		d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
		x.setDraft("still waiting")
		drain(t, m, m.send())
		p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
		own := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "send_attempting"}
		if order == "accepted" {
			own.State = "accepted"
			m.operationUpdate(x, own)
		}
		if order != "metadata" {
			run.State = "completed"
			m.operationUpdate(x, run)
		}
		meta.PendingOperations = []proto.OperationStatus{own}
		m.snapshotChanged(x, true)
		mustContain(t, m, "still waiting")
		if order != "accepted" {
			mustContain(t, m, "正在发送…")
		} else {
			mustNotContain(t, m, "正在发送…")
		}
		x.snapshot.Items = append(x.snapshot.Items, view.Item{ID: "native", OperationID: p.OperationID, Role: "user", Text: p.Text})
		m.snapshotChanged(x, false)
		require.That(t, len(x.echoes) == 0 && len(x.items()) == 1)
	}
}

func TestDirectEnterAndRemovedBindings(t *testing.T) {
	m, d, x := boundWithModels(t)
	for _, name := range []string{"app.message.steer", "app.message.cancelPending"} {
		require.That(t, len(m.opts.Keys.Keys(name)) == 0, name)
	}
	for _, name := range []string{"operation", "resume-next", "recover-input", "ack-operation", "cancel-next", "close"} {
		_, ok := findBuiltin(name)
		require.That(t, !ok, "obsolete command", name)
	}
	x.snapshot.Meta.Busy, x.snapshot.Meta.ActiveThinking = true, "high"
	x.editor.SetValue("first")
	press(t, m, key(tea.KeyEnter, tea.ModAlt), key(tea.KeyUp, tea.ModAlt))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "first", x.editor.Value())
	press(t, m, key(tea.KeyEnter, tea.ModShift))
	typeText(t, m, "second")
	require.That(t, x.editor.Value() == "first\nsecond", x.editor.Value())
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
	press(t, m, key(tea.KeyEnter))
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	require.That(t, p.RouteID == "A" && p.Thinking == "high" && p.OperationID != "" && p.Text == "first\nsecond" && x.editor.Value() == "", p)
	x.setDraft("/help")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && !strings.Contains(screen(m), "引导当前轮次"), "busy slash command submitted")
	noQueuedRequest(t, d)
}

func TestStopDuringDirectDelivery(t *testing.T) {
	m, d, x := ownerFixture(t)
	x.logicalID = "L"
	x.snapshot.Meta.LogicalID = "L"
	x.snapshot.Meta.Busy = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{OperationID: "run", LogicalID: "L", State: "accepted", Seq: 5},
		{OperationID: "later", LogicalID: "L", State: "send_attempting", Seq: 2},
	}

	// Esc while busy sends guarded session.abort for the running operation.
	d.on(proto.MethodSessionAbort, fixedReply(struct{}{}, nil))
	press(t, m, key(tea.KeyEscape))
	var abortRef proto.SessionRef
	expect(t, d, proto.MethodSessionAbort, &abortRef)
	require.That(t, abortRef.Session == x.session && abortRef.Operation == "run" && abortRef.BindingEpoch != nil && *abortRef.BindingEpoch == 4, abortRef)
	noQueuedRequest(t, d)
}
