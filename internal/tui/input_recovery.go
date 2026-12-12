package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Keep the original text and attachments out of the composer until the
// user explicitly retrieves them, or a receipt proves they weren't sent.
func (m *Model) holdInput(t *tab, id string, body echo) {
	if t.uncertain == nil {
		t.uncertain = make(map[string]echo)
	}
	t.uncertain[id] = body
	m.warn(m.tr("Input outcome unknown · not resent · /recover-input ", "输入结果未知 · 未自动重发 · /recover-input ") + line(id))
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

func (m *Model) recoverInput(id string) tea.Cmd {
	t := m.cur
	if id == "" && len(t.uncertain) == 1 {
		for key := range t.uncertain {
			id = key
		}
	}
	body, ok := t.uncertain[id]
	if !ok {
		var ids []string
		for key := range t.uncertain {
			ids = append(ids, line(key))
		}
		slices.Sort(ids)
		if len(ids) == 0 {
			m.notice(m.tr("No uncertain input to retrieve", "没有可取回的未知结果输入"))
		} else {
			m.notice("/recover-input <id>: " + strings.Join(ids, ", "))
		}
		return nil
	}
	delete(t.uncertain, id)
	t.clearImages()
	t.restoreDraft(body.draft, body.images)
	m.warn(m.tr("Input retrieved, not sent · check delivery before sending", "输入已取回，未发送 · 再次发送前请核对是否已送达"))
	return nil
}
