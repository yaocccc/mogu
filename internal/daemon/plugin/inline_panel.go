package plugin

import (
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// Bound the original graph (including shared, cyclic and ignored fields)
// before walking it. Copy only changed paths: the plugin can reuse its tables,
// and legacy panels keep their original encoding without a JSON round trip.
func encodePanel(v lua.LValue) ([]byte, error) {
	body, err := encodePostJSON(v)
	if err != nil {
		return nil, err
	}
	root := v.(*lua.LTable)
	copies := make(panelCopies)
	out, err := copies.normalize(root, "panel")
	if err != nil {
		return nil, err
	}
	if out == root {
		return body, nil
	}
	return encodePostJSON(out)
}

func copyPanelTable(t *lua.LTable) *lua.LTable {
	out := &lua.LTable{Metatable: t.Metatable}
	for k, v := t.Next(lua.LNil); k != lua.LNil; k, v = t.Next(k) {
		out.RawSet(k, v)
	}
	return out
}

// A plugin can share a table within or across roles. Never expand a shared
// subtree repeatedly or rewrite its unrelated uses.
type panelNode struct {
	table *lua.LTable
	role  string
}

type panelCopies map[panelNode]*lua.LTable

func (copies panelCopies) normalize(t *lua.LTable, role string) (*lua.LTable, error) {
	key := panelNode{t, role}
	if done := copies[key]; done != nil {
		return done, nil
	}
	if role == "block" {
		out, err := panelInlineBlock(t)
		copies[key] = out
		return out, err
	}
	out := t
	for k, v := t.Next(lua.LNil); k != lua.LNil; k, v = t.Next(k) {
		node, ok := v.(*lua.LTable)
		if !ok {
			continue // structural validation belongs to the panel decoder
		}
		// Go's JSON decoder also accepts folded names; e.g. Blocks must
		// not bypass the block checks.
		name, _ := k.(lua.LString)
		_, index := k.(lua.LNumber)
		var child string
		switch {
		case role == "panel" && strings.EqualFold(string(name), "tabs"):
			child = "tabs"
		case role == "tabs" && index:
			child = "tab"
		case role == "tab" && strings.EqualFold(string(name), "items"):
			child = "items"
		case role == "items" && index:
			child = "item"
		case role == "tab" && strings.EqualFold(string(name), "blocks"),
			role == "item" && strings.EqualFold(string(name), "detail"):
			child = "blocks"
		case role == "blocks" && index:
			child = "block"
		default:
			continue
		}
		next, err := copies.normalize(node, child)
		if err != nil {
			return nil, err
		}
		if next != node {
			if out == t {
				out = copyPanelTable(t)
			}
			out.RawSet(k, next)
		}
	}
	copies[key] = out
	return out, nil
}

func panelInlineBlock(t *lua.LTable) (*lua.LTable, error) {
	// Do not let a second spelling of a field overwrite a checked value
	// when decoded into a Go struct. Preserve unrelated fields verbatim.
	fields := t
	for k, v := t.Next(lua.LNil); k != lua.LNil; k, v = t.Next(k) {
		key, ok := k.(lua.LString)
		if !ok {
			continue
		}
		for _, name := range [...]string{"kind", "text", "spans", "markdown", "tone"} {
			if string(key) == name || !strings.EqualFold(string(key), name) {
				continue
			}
			if fields.RawGetString(name) != lua.LNil {
				return nil, errPostJSON
			}
			if fields == t {
				fields = copyPanelTable(t)
			}
			fields.RawSet(k, lua.LNil)
			fields.RawSetString(name, v)
			break
		}
	}
	rich := fields.RawGetString("spans") != lua.LNil || fields.RawGetString("markdown") != lua.LNil || fields.RawGetString("tone") != lua.LNil
	limit, multiline := 256, false
	switch fields.RawGetString("kind") {
	case lua.LString("text"):
		limit, multiline = 8192, true
	case lua.LString("heading"), lua.LString("meter"):
	default:
		if rich {
			return nil, errPostJSON
		}
		return t, nil
	}
	text, spans, ok := readInline(fields, "text", limit, multiline)
	if !ok {
		return nil, errPostJSON
	}
	if !rich {
		return t, nil
	}
	out := fields
	if out == t {
		out = copyPanelTable(t)
	}
	out.RawSetString("markdown", lua.LNil)
	out.RawSetString("tone", lua.LNil)
	out.RawSetString("text", lua.LString(text))
	if len(spans) != 0 {
		list := &lua.LTable{}
		for i, s := range spans {
			list.RawSetInt(i+1, panelSpan(s))
		}
		out.RawSetString("spans", list)
	}
	return out, nil
}

func panelSpan(s Span) *lua.LTable {
	item := &lua.LTable{}
	item.RawSetString("text", lua.LString(s.Text))
	if s.Tone != "" {
		item.RawSetString("tone", lua.LString(s.Tone))
	}
	flag := func(key string, on bool) {
		if on {
			item.RawSetString(key, lua.LTrue)
		}
	}
	flag("bold", s.Bold)
	flag("italic", s.Italic)
	flag("underline", s.Underline)
	flag("strike", s.Strike)
	flag("code", s.Code)
	return item
}
