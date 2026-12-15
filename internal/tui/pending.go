package tui

import (
	"maps"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
)

// Include unresolved receipts from other clients as well as this tab's own
// operations. A newer local reply can supersede the last snapshot.
func (t *tab) unresolvedIDs() map[string]bool {
	ids := map[string]bool{}
	if t.creationID != "" && t.creationState == "create_unknown" {
		ids[t.creationID] = true
	}
	for id := range t.uncertain {
		if operationUnknown(t.latest[id]) {
			ids[id] = true
		}
	}
	for _, o := range t.meta().PendingOperations {
		if operationUnknown(t.pendingStatus(o)) {
			ids[o.OperationID] = true
		}
	}
	for id, o := range t.operations {
		if operationUnknown(t.pendingStatus(o)) {
			ids[id] = true
		} else {
			delete(ids, id)
		}
	}
	return ids
}

func (m *Model) reviewPending(t *tab) tea.Cmd {
	p := newPopup(kindList, m.tr("Review pending input", "处理未决输入"))
	p.session = t.session
	remote := m.remotePendingAction(t)
	switch remote {
	case pendingInspect:
		p.options = append(p.options, option{value: pendingInspect, label: m.tr("Check unconfirmed receipts", "查询未决回执")})
	case pendingResume:
		p.options = append(p.options, option{value: pendingResume, label: m.tr("Resume unsent queue", "继续未发送队列")})
	}
	for _, id := range slices.Sorted(maps.Keys(t.uncertain)) {
		p.options = append(p.options, option{value: "retrieve", data: id, label: m.tr("Retrieve input without sending", "取回输入，不发送"), detail: line(id)})
	}
	if remote == pendingInspect {
		for _, id := range slices.Sorted(maps.Keys(t.unresolvedIDs())) {
			p.options = append(p.options, option{value: "acknowledge", data: id, label: m.tr("Acknowledge uncertainty…", "确认知悉不确定结果…"), detail: line(id)})
		}
		if len(p.options) == 1 {
			return m.queryOperations(t, true)
		}
	}
	gen := m.generation
	current := func() bool { return m.cur == t && t.session == p.session && m.generation == gen }
	p.choose = func(m *Model, o option) tea.Cmd {
		if !current() {
			return nil
		}
		if o.value == "retrieve" {
			return m.recoverInput(t, o.data.(string))
		}
		if m.remotePendingAction(t) != remote {
			return nil
		}
		switch o.value {
		case pendingInspect:
			return m.queryOperations(t, true)
		case pendingResume:
			return m.resumePending(t)
		case "acknowledge":
			id := o.data.(string)
			if !t.unresolvedIDs()[id] {
				return nil
			}
			message := line(id) + "\n" + m.tr("No resend. Writing resumes after the native history tail is verified.", "不会重发；写入在原生历史尾部通过核验后恢复。")
			confirm := m.confirm(t.session, m.tr("Acknowledge uncertainty", "确认知悉不确定结果"), message, func(m *Model) tea.Cmd {
				if !current() || m.remotePendingAction(t) != pendingInspect || !t.unresolvedIDs()[id] {
					return nil
				}
				r := request{method: proto.MethodOperationsAcknowledge, tab: t.id, op: id}
				if id == t.creationID {
					r.action = actCreateCheck
				}
				return m.call(r, proto.OperationRef{OperationID: id})
			})
			confirm.selected = 1 // Default to Cancel.
		}
		return nil
	}
	m.push(p)
	return nil
}
