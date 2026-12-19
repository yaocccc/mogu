package plugin

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// Only the display fields leave the VM. Resolve the target on its worker,
// after all earlier mutations, never from client-supplied arguments.
type click struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Icon   string `json:"icon,omitempty"`
	target binding
}

type binding struct {
	handler, args string
	private       bool
}

type actionKey struct {
	area                int
	card, path, visible string
	slot                int
	target              binding
}

func (p *blockParser) primary(t *lua.LTable, label string) *click {
	if t.RawGetString("on") == lua.LNil {
		return nil
	}
	on := p.object(t.RawGetString("on"), "click")
	a := p.click(on.RawGetString("click"), label)
	return &a
}

func (p *blockParser) click(raw lua.LValue, label string) click {
	t := p.object(raw, "action", "command", "args", "label", "icon")
	if t.RawGetString("label") != lua.LNil {
		label = p.str(t, "label", 128, true)
	}
	a := click{Label: label, Icon: p.str(t, "icon", 32, false)}
	p.require(strings.TrimSpace(label) != "" && p.area != container && p.vm != nil)
	if p.bad {
		return a
	}
	action, command := t.RawGetString("action"), t.RawGetString("command")
	p.require((action == lua.LNil) != (command == lua.LNil))
	if rawArgs := t.RawGetString("args"); rawArgs != lua.LNil {
		var ok bool
		a.target.args, ok = inlineText(rawArgs, 4096, false)
		p.require(ok)
	}
	if action != lua.LNil {
		a.target.private = true
		a.target.handler = p.str(t, "action", 128, true)
		p.require(p.vm.actions[a.target.handler] != nil)
	} else {
		a.target.handler = p.str(t, "command", 128, true)
		p.require(p.vm.commands[a.target.handler] != nil)
	}
	return a
}

func (p *blockParser) signature(visible any) string {
	body, err := json.Marshal(visible)
	p.require(err == nil)
	return string(body)
}

// Match the whole visible leaf/row before assigning its IDs. A toggle also
// expires its delete button. Only the preceding snapshot of this VM can
// supply IDs, so removing then restoring a row cannot resurrect a click.
func (p *blockParser) bind(path string, visible any, primary *click, secondary []click) {
	if p.bad || primary == nil && len(secondary) == 0 {
		return
	}
	key := actionKey{area: p.area, card: p.card.ID, path: path, visible: p.signature(visible)}
	if p.bad {
		return
	}
	issue := func(a *click, slot int) {
		key.target, key.slot = a.target, slot
		a.ID = p.prev.bindings[key]
		if a.ID == "" {
			a.ID = rand.Text()
		}
		p.out.bindings[key] = a.ID
	}
	if primary != nil {
		issue(primary, 0)
	}
	for i := range secondary {
		issue(&secondary[i], i+1)
	}
}

var errAction = errors.New("plugin action no longer available")

func (s snapshot) action(cardID, actionID string) (binding, bool) {
	for key, id := range s.bindings {
		if key.card == cardID && id == actionID {
			return key.target, true
		}
	}
	return binding{}, false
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
