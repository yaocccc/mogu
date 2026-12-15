package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Keep the original text and attachments out of the composer until the
// user explicitly retrieves them, or a receipt proves they weren't sent.
func (m *Model) holdInput(t *tab, id string, body echo) {
	maputil.Put(&t.uncertain, id, body)
	m.warn(m.tr("Input outcome unknown · not resent · ", "输入结果未知 · 未自动重发 · ") + m.keyLabel("mogu.session.pending") + " · " + line(id))
}

func (m *Model) holdOperation(t *tab, id string) {
	if body, ok := t.unsent[id]; ok {
		delete(t.unsent, id)
		m.holdInput(t, id, body)
	}
}

// Detaching a handle loses the reply, not necessarily the write. A routed
// send owns its body by ID even if its optimistic echo has been retired.
func (m *Model) detachInput(t *tab) {
	m.dismissPluginPanel(t)
	switch {
	case t.sendingOp != "":
		m.holdOperation(t, t.sendingOp)
	case t.creating || t.sending && m.routes:
		// Create/selection/subscription, before building the submit step.
		if t.echo != nil {
			t.restoreDraft(t.echo.draft, t.echo.images)
		}
	case t.sending && t.echo != nil:
		// The legacy protocol has no receipt ID. Use a local retrieval ID.
		m.holdInput(t, operationID(), *t.echo)
	}
	for id := range t.unsent {
		if t.operations[id].State == "send_attempting" {
			m.holdOperation(t, id)
		}
	}
	t.sending, t.creating, t.sendingOp, t.echo = false, false, "", nil
}

func (m *Model) recoverInput(t *tab, id string) tea.Cmd {
	body, ok := t.uncertain[id]
	if !ok {
		return m.warn(m.tr("Input no longer pending", "输入已不再待处理"))
	}
	if t.editor.Value() != "" || len(t.images) != 0 || t.pasting > 0 {
		return m.warn(m.tr("Save or clear the current draft before retrieving input", "请先保存或清空当前草稿，再取回输入"))
	}
	delete(t.uncertain, id)
	t.restoreDraft(body.draft, body.images)
	return m.warn(m.tr("Input retrieved, not sent · check delivery before sending", "输入已取回，未发送 · 再次发送前请核对是否已送达"))
}
