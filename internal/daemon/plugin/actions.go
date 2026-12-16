package plugin

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

const maxActions = 10

// Only the display fields and opaque IDs leave the daemon. The bound handlers
// and arguments always belong to this VM, never to the clicking client.
type Action struct {
	ID, DeleteActionID, Text, Label string
	Spans                           []Span
	Checkable, Checked, CanUncheck  bool
	handler, deleteHandler, args    string
	private                         bool
}

func (c Card) equal(other Card) bool {
	return c.ID == other.ID && c.Title == other.Title && c.Text == other.Text && c.Checklist == other.Checklist &&
		slices.Equal(c.Spans, other.Spans) && slices.EqualFunc(c.Actions, other.Actions, Action.equal)
}

func (a Action) equal(b Action) bool {
	return a.ID == b.ID && a.DeleteActionID == b.DeleteActionID && a.Text == b.Text && a.Label == b.Label &&
		a.Checkable == b.Checkable && a.Checked == b.Checked && a.CanUncheck == b.CanUncheck &&
		a.handler == b.handler && a.deleteHandler == b.deleteHandler && a.args == b.args && a.private == b.private &&
		slices.Equal(a.Spans, b.Spans)
}

func (v *vm) renderCard(r renderer, area int) (Card, error) {
	if v.call(r.fn, 1) != nil {
		return Card{}, errors.New("card render failed")
	}
	value := v.L.Get(-1)
	v.L.Pop(1)
	c := Card{ID: r.id, Title: r.title}
	limit := 2048
	if area == sidebar {
		limit = 512
	}
	var ok bool
	if obj, table := value.(*lua.LTable); table {
		c.Text, c.Spans, ok = readInline(obj, "text", limit, true)
		if err := v.readActions(obj, &c); err != nil {
			return Card{}, err
		}
	} else {
		text, isString := value.(lua.LString)
		c.Text = string(text)
		ok = isString && validText(c.Text, limit)
	}
	if !ok || (area == sidebar && strings.Count(c.Text, "\n") > 3) || (len(c.Actions) > 0 && c.Text == "") {
		return Card{}, errors.New("invalid card text")
	}
	return c, nil
}

func (v *vm) readActions(obj *lua.LTable, c *Card) error {
	if raw := obj.RawGetString("checklist"); raw != lua.LNil {
		b, ok := raw.(lua.LBool)
		if !ok {
			return errors.New("invalid checklist flag")
		}
		c.Checklist = bool(b)
	}
	raw := obj.RawGetString("actions")
	if raw == lua.LNil {
		return nil
	}
	list, ok := raw.(*lua.LTable)
	if !ok {
		return errors.New("invalid card actions")
	}
	for k, val := list.Next(lua.LNil); k != lua.LNil; k, val = list.Next(k) {
		row, ok := val.(*lua.LTable)
		if !ok || k != lua.LNumber(len(c.Actions)+1) || len(c.Actions) >= maxActions {
			return errors.New("invalid card actions")
		}
		action, ok := v.readAction(row)
		if !ok || c.Checklist && !action.Checkable {
			return errors.New("invalid card action")
		}
		c.Actions = append(c.Actions, action)
	}
	return nil
}

func (v *vm) readAction(row *lua.LTable) (Action, bool) {
	text, spans, textOK := readInline(row, "text", 256, false)
	label, labelOK := meterText(row, "label", 32, true)
	args, argsOK := meterText(row, "args", 4096, false)
	if !textOK || !labelOK || strings.TrimSpace(text) == "" || strings.TrimSpace(label) == "" || !argsOK {
		return Action{}, false
	}
	a := Action{Text: text, Spans: spans, Label: label, args: args}
	if raw := row.RawGetString("checked"); raw != lua.LNil {
		checked, ok := raw.(lua.LBool)
		if !ok {
			return Action{}, false
		}
		a.Checkable, a.Checked = true, bool(checked)
	}
	if raw := row.RawGetString("canUncheck"); raw != lua.LNil {
		can, ok := raw.(lua.LBool)
		if !ok || !a.Checkable {
			return Action{}, false
		}
		a.CanUncheck = bool(can)
	}
	if raw := row.RawGetString("deleteAction"); raw != lua.LNil {
		name, ok := raw.(lua.LString)
		if !ok || !a.Checkable || v.actions[string(name)] == nil {
			return Action{}, false
		}
		a.deleteHandler = string(name)
	}
	target, handlers := row.RawGetString("command"), v.commands
	if private := row.RawGetString("action"); private != lua.LNil {
		if target != lua.LNil {
			return Action{}, false
		}
		a.private, target, handlers = true, private, v.actions
	}
	name, ok := target.(lua.LString)
	a.handler = string(name)
	return a, ok && handlers[a.handler] != nil
}

// IDs survive a re-render only for the same visible row and binding in the
// same card, area and VM. Reloading never resurrects a stale click.
func (s snapshot) bindActions(prev snapshot) {
	for area, cards := range s.cards {
		for _, c := range cards {
			if len(c.Actions) == 0 {
				continue
			}
			var old []Action
			for _, prior := range prev.cards[area] {
				if prior.ID == c.ID {
					old = prior.Actions
					break
				}
			}
			// Match by value, never by row number. Reuse each ID at most once.
			var used [maxActions]bool
			for i, a := range c.Actions {
				for j, original := range old {
					id, del := original.ID, original.DeleteActionID
					original.ID, original.DeleteActionID = "", ""
					if !used[j] && a.equal(original) {
						used[j] = true
						a.ID, a.DeleteActionID = id, del
						break
					}
				}
				if a.ID == "" {
					a.ID = rand.Text()
					if a.deleteHandler != "" {
						a.DeleteActionID = rand.Text()
					}
				}
				c.Actions[i] = a
			}
		}
	}
}

var errAction = errors.New("plugin action no longer available")

// Resolve on the worker, after all earlier mutations, so two clients
// completing one item cannot accidentally operate on its replacement.
func (s snapshot) action(cardID, actionID string) (Action, bool) {
	for _, cards := range s.cards {
		for _, c := range cards {
			if c.ID == cardID {
				for _, a := range c.Actions {
					if a.ID == actionID && (!a.Checked || a.CanUncheck) {
						return a, true
					}
					if a.DeleteActionID != "" && a.DeleteActionID == actionID {
						return Action{handler: a.deleteHandler, args: a.args, private: true}, true
					}
				}
			}
		}
	}
	return Action{}, false
}

func (m *Manager) Act(ctx context.Context, cardID, actionID string) (Result, error) {
	id, name, ok := strings.Cut(cardID, ".")
	if !ok || !validID.MatchString(id) || !validName.MatchString(name) || actionID == "" || len(actionID) > 64 {
		return Result{}, errAction
	}
	m.mu.RLock()
	p := m.active[id]
	m.mu.RUnlock()
	if p == nil {
		return Result{}, errAction
	}
	return p.submit(job{ctx: ctx, cardID: cardID, actionID: actionID})
}
