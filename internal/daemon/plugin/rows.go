package plugin

import (
	"strings"

	lua "github.com/yuin/gopher-lua"
)

func (p *blockParser) rows(raw lua.LValue, parent string, depth int) []row {
	var rows []row
	seen := map[string]bool{}
	for i, v := range p.array(raw, 128) {
		t := p.object(v, "key", "text", "spans", "markdown", "tone", "meta", "hint", "marker", "markerLabel", "timer", "checked", "collapsed", "blocks", "on", "actions")
		r := row{Key: p.str(t, "key", 128, false), Checked: p.flag(t, "checked")}
		path := p.path(parent, r.Key, i, seen)
		text, spans, ok := readInline(t, 256, false)
		p.require(ok && strings.TrimSpace(text) != "")
		if len(spans) == 0 {
			spans = []Span{{Text: text}}
		}
		r.Spans = spans
		r.Meta = p.rowSpans(t, "meta", 256)
		r.Hint = p.rowSpans(t, "hint", 512)
		r.Marker = p.rowSpans(t, "marker", 32)
		r.MarkerLabel = p.str(t, "markerLabel", 128, false)
		p.require(r.MarkerLabel == "" || len(r.Marker) > 0)
		if timerValue := t.RawGetString("timer"); timerValue != lua.LNil {
			value := p.object(timerValue, "startedAt", "finishedAt")
			r.Timer = &timer{StartedAt: p.integer(value, "startedAt", maxDisplayTime), FinishedAt: p.integer(value, "finishedAt", maxDisplayTime)}
			p.require(r.Timer.StartedAt > 0 && (r.Timer.FinishedAt == 0 || r.Timer.FinishedAt >= r.Timer.StartedAt))
		}
		if c := p.flag(t, "collapsed"); c != nil {
			r.Collapsed = *c
		}
		r.Action = p.primary(t, "")
		if actions := t.RawGetString("actions"); actions != lua.LNil {
			p.require(p.area != container && p.vm != nil)
			for _, a := range p.array(actions, 8) {
				r.Actions = append(r.Actions, p.click(a, ""))
			}
		}
		if p.bad {
			return nil
		}
		if p.area != container {
			if r.Checked != nil {
				if *r.Checked {
					text = "✓ " + text
				} else {
					text = "☐ " + text
				}
			}
			if r.MarkerLabel != "" {
				text = r.MarkerLabel + " " + text
			}
			for _, group := range [][]Span{r.Meta, r.Hint} {
				if len(group) > 0 {
					text += " "
				}
				for _, span := range group {
					text += span.Text
				}
			}
			p.lines = append(p.lines, text)
		}
		if children := t.RawGetString("blocks"); children != lua.LNil {
			childPath := path
			if p.area != container {
				// Scope descendants to this row before issuing any IDs.
				// Neither random child IDs nor sibling rows belong in this path.
				childPath += ":" + p.signature(r)
			}
			r.Blocks = p.blocks(children, childPath, depth+1)
		}
		p.bind(path, r, r.Action, r.Actions)
		rows = append(rows, r)
	}
	return rows
}

// Meta, hint and marker accept a literal or a span array, like the wire
// fields. Use the same guarded inline reader as the main row.
func (p *blockParser) rowSpans(t *lua.LTable, key string, limit int) []Span {
	v := t.RawGetString(key)
	if v == lua.LNil {
		return nil
	}
	if s, ok := inlineText(v, limit, false); ok {
		return []Span{{Text: s}}
	}
	wrapper := &lua.LTable{}
	wrapper.RawSetString("spans", v)
	_, spans, ok := readInline(wrapper, limit, false)
	p.require(ok)
	return spans
}
