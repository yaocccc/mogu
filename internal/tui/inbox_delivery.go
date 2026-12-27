package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Ordered replies share the peer's event stream with transcript patches. Keep
// the original owner through its one committed action, including the gap before
// Bubble Tea starts the command. Model.call bounds the wait (45s); no retry.
type previewDelivery struct {
	owner  *Model
	cancel context.CancelFunc
	op     string // empty for session.dialog
}

func (v *inboxPreview) hasLocalInput() bool {
	if len(v.saved) != 0 || len(v.pending) != 0 {
		return true
	}
	if v.child == nil {
		return false
	}
	d := v.child.board.preview.draft
	return v.child.cur.hasLocalInput() || len(d.rejected) != 0 || d.dialog != nil || v.child.previewAnswer() != nil
}

func draftTarget(item proto.InboxItem) proto.InboxItem {
	return proto.InboxItem{
		Kind: "draft", LogicalID: item.LogicalID, Title: item.Title,
		Cwd: item.Cwd, ProjectCwd: item.ProjectCwd, BackendID: item.BackendID, ReadOnly: item.ReadOnly,
	}
}

// The active editor moves out of saved while subscribed. Only editable
// follow-ups (including definite refusals) can stand in for a missing row.
// A dialog needs its live occurrence, and unknown receipts are not drafts.
func (v *inboxPreview) localDrafts(m *Model) map[previewKey]proto.InboxItem {
	var rows map[previewKey]proto.InboxItem
	add := func(key previewKey, item proto.InboxItem, d *previewDraft, active bool) {
		if item.LogicalID == "" {
			return
		}
		scope, _ := m.inboxHost(key.host)
		if scope == nil || scope.inboxResults[item.LogicalID].LogicalID != "" {
			return
		}
		text := d.text
		if active {
			text = v.child.cur.editor.Value()
		}
		if text == "" && len(d.rejected) == 0 {
			return
		}
		if rows == nil {
			rows = make(map[previewKey]proto.InboxItem)
		}
		rows[key] = draftTarget(item)
	}
	for key, d := range v.saved {
		add(key, d.target, d, false)
	}
	if c := v.child; c != nil {
		add(v.key, v.item, c.board.preview.draft, true)
	}
	return rows
}

func (d *previewDraft) restore(c *Model) {
	c.board.preview.draft = d
	c.cur.setDraft(d.text)
	c.cur.latest, c.cur.unsent, c.cur.uncertain = d.latest, d.unsent, d.uncertain
}

func (v *inboxPreview) saveDraft(key previewKey, c *Model) {
	t, d := c.cur, c.board.preview.draft
	if t.editor.Value() == "" && d.dialog == nil && len(d.rejected)+len(t.uncertain)+len(t.unsent) == 0 {
		delete(v.saved, key)
		return
	}
	if v.saved == nil {
		v.saved = make(map[previewKey]*previewDraft)
	}
	d.text, d.latest, d.unsent, d.uncertain = t.editor.Value(), t.latest, t.unsent, t.uncertain
	v.saved[key] = d
}

// A private editor can be reopened with a newer draft before a receipt arrives.
// Keep explicitly rejected text separately; unknown bodies are never exposed.
func (m *Model) restoreRejected(t *tab, draft string, images []view.Image, handoff bool) {
	if d := m.board.preview.draft; d != nil && t.editor.Value() != "" {
		d.rejected = append(d.rejected, draft)
		return
	}
	t.restoreInput(draft, images, handoff)
}

func (v *inboxPreview) deliveryUpdate(m *Model, e previewMsg) (bool, tea.Cmd) {
	key := e.owner.board.preview.key
	pending := v.pending[key]
	if pending.owner != e.owner {
		return false, nil
	}
	var reply *wireMsg
	switch x := e.msg.(type) {
	case wireMsg:
		r, _ := x.Tag.(request)
		if r.method == proto.MethodSessionSubmit || r.method == proto.MethodSessionDialog {
			reply = &x
		} else if !x.closed {
			if e.owner != v.child {
				// Only drain the old peer, never apply its live updates.
				return true, previewCommand(e.owner, e.owner.next())
			}
			return false, nil
		}
	case localFailure:
		if x.req.method != proto.MethodSessionSubmit && x.req.method != proto.MethodSessionDialog {
			return true, nil
		}
	default:
		return false, nil
	}
	delete(v.pending, key)
	if pending.owner == v.child {
		return false, nil // ordinary ordered response path
	}
	pending.cancel()
	if reply == nil || reply.Error != nil {
		m.warn(m.tr("Inbox action unconfirmed · not resent", "收件箱操作未确认 · 未自动重发"))
	}
	if reply != nil && pending.op != "" {
		v.detachedReceipt(key, pending, *reply)
	}
	return true, nil
}

func (v *inboxPreview) detachedReceipt(key previewKey, p previewDelivery, reply wireMsg) {
	c := p.owner
	if v.key == key && v.child != nil {
		c = v.child
	} else if d := v.saved[key]; d != nil {
		d.restore(c)
	} else {
		return
	}
	body, held := c.cur.uncertain[p.op]
	if !held {
		return // a receipt lookup already settled this operation
	}
	if reply.Error != nil {
		if reply.Error.NotDelivered {
			delete(c.cur.uncertain, p.op)
			c.restoreRejected(c.cur, body.draft, body.images, body.handoff)
		}
	} else if status, err := decode[proto.OperationStatus](reply.Result); err == nil && status.OperationID == p.op {
		c.operationUpdate(c.cur, status)
	}
	if c != v.child {
		v.saveDraft(key, c)
	}
}
