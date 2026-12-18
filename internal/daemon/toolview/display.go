package toolview

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

const (
	cardLimit   = 8 << 10
	detailLimit = 64 << 10
)

type displayEval struct {
	*evaluation
	output  string
	summary bool
	sub     *node
	// In extraction mode traverse the same guarded list rows without rendering.
	collect  bool
	children []Child
	seen     map[int]childSlot
	detail   bool
}

type childSlot struct {
	pos    int  // position in children
	detail bool // the detail includes an action for this index
}

// Display never mutates the native item. The detail budget is independent
// of the card: a large report must not remove access to its recording.
func (r *Registry) Display(driver string, item view.Item) *view.ToolDisplay {
	t := r.lookup(driver, item.ToolName)
	if t == nil || item.Role != "" && item.Role != "tool" && item.Role != "toolResult" {
		return nil
	}
	e := displayEval{evaluation: t.start(item.Arguments, item.Details), output: item.Text, summary: item.ToolSummary}
	if e.evaluation == nil {
		return nil
	}
	e.remaining = cardLimit
	if driver == "pi" && t.hasChildren {
		e.indexChildren(t)
	}
	card := t.root.get("card")
	d := &view.ToolDisplay{
		Plugin:        t.plugin,
		Expanded:      t.root.flag("expanded"),
		GenericDetail: t.root.flag("genericDetail"),
	}
	s := scope{timer: &d.Timer}
	d.Title = e.emit(e.spans(card.get("title"), s))
	d.Badge = e.emit(e.spans(card.get("badge"), s))
	d.Blocks = e.blocks(card.get("blocks"), s)
	if !e.fits(d, cardLimit) {
		if !d.GenericDetail || !e.ok() {
			return nil
		}
		// These cards can be the only entry point to their children. Try
		// sharing repeated style metadata without dropping any text or rows.
		for _, block := range d.Blocks {
			for i := range block.Rows {
				row := &block.Rows[i]
				row.Meta = compactUniform(row.Meta)
				row.Hint = compactUniform(row.Hint)
			}
		}
		if !e.fits(d, cardLimit) {
			return nil
		}
	}
	if !item.ToolSummary {
		e.remaining = detailLimit
		e.detail = true
		d.Detail = e.blocks(t.root.get("detail"), scope{})
		if !e.ok() {
			d.Detail = nil // never expose a partially evaluated list
		} else {
			d.Detail = fitDetail(d.Detail)
		}
	}
	if len(d.Title)+len(d.Badge)+len(d.Blocks)+len(d.Detail) == 0 && d.Timer == nil {
		return nil
	}
	return d
}

// ProjectMessages decorates only the retained replay, newest first. Share a
// work budget across the batch and never evict native text for a layout.
func (r *Registry) ProjectMessages(name string, items []view.Item, budget int) []view.Item {
	t := r.lookup("pi", name)
	if t == nil {
		return items
	}
	messages := t.root.get("subsession").get("messages")
	if messages == nil {
		return items
	}
	e := displayEval{evaluation: newEvaluation()}
	var out []view.Item
	for i := len(items) - 1; i >= 0 && budget > 0; i-- {
		m := messages.get(items[i].Role)
		text := items[i].Text
		if m == nil || len(text) > maxInput {
			continue
		}
		e.remaining = detailLimit
		if !e.spend(len(text)) {
			break
		}
		row := e.messageObject(m, text)
		if row == nil {
			continue
		}
		e.output = string(row.raw)
		detail := e.blocks(m.get("blocks"), scope{row: row})
		if len(detail) == 0 || !e.ok() {
			continue
		}
		d := &view.ToolDisplay{Plugin: t.plugin, Detail: detail}
		raw, err := json.Marshal(d)
		size := len(raw) + len(`,"display":`)
		if err != nil || len(raw) > detailLimit || size > budget {
			continue
		}
		if out == nil {
			out = slices.Clone(items)
		}
		out[i].Display = d
		budget -= size
	}
	if out == nil {
		return items
	}
	return out
}

func (e *evaluation) messageObject(m *node, text string) *node {
	match := func(s string) *node {
		s = strings.Trim(s, " \t\r\n")
		if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
			return nil
		}
		row, err := parseBudget([]byte(s), maxInput, &e.steps)
		if err != nil || row.obj == nil || !e.matches(m.get("when"), row) {
			return nil
		}
		return row
	}
	if m.get("source").str() == "json" {
		return match(text)
	}
	for line := range strings.SplitSeq(text, "\n") {
		if !e.spend(0) {
			break
		}
		if row := match(line); row != nil {
			return row
		}
	}
	return nil
}

// Stop before marshalling a huge escaped string. Only charge text left after
// max_lines; fits still checks the exact encoded size including metadata.
func (e *displayEval) emit(spans []view.PluginSpan) []view.PluginSpan {
	left := e.remaining
	for _, span := range spans {
		left -= len(span.Text)
		if left < 0 && e.detail {
			// Leave room for later rows instead of stopping the traversal.
			return []view.PluginSpan{{Text: "…"}}
		}
	}
	e.remaining = left
	return spans
}

// Escaping and framing can put otherwise small reports over the wire limit.
// Keep the action index (including guards and task numbers) intact and replace
// the largest optional blocks first. Only the overflow path walks it twice.
func fitDetail(blocks []view.DisplayBlock) []view.DisplayBlock {
	if len(blocks) == 0 {
		return nil
	}
	data, err := json.Marshal(blocks)
	if err != nil {
		return nil
	}
	excess := len(data) - detailLimit
	if excess <= 0 {
		return blocks
	}
	type part struct {
		block *view.DisplayBlock
		size  int
	}
	var parts []part
	var visit func([]view.DisplayBlock) bool
	visit = func(list []view.DisplayBlock) bool {
		index := false
		for i := range list {
			b := &list[i]
			start := len(parts)
			keep := visit(b.Blocks)
			for _, row := range b.Rows {
				if row.Open != nil {
					keep = true
					visit(row.Open.Header)
					visit(row.Open.Intro)
				}
				keep = visit(row.Blocks) || keep
			}
			if keep {
				index = true
				continue
			}
			raw, _ := json.Marshal(b)
			parts = append(parts[:start], part{b, len(raw)})
		}
		return index
	}
	visit(blocks)
	slices.SortStableFunc(parts, func(a, b part) int { return b.size - a.size })
	omitted := view.DisplayBlock{Kind: "text", Spans: []view.PluginSpan{{Text: "…"}}}
	raw, _ := json.Marshal(omitted)
	for _, p := range parts {
		if p.size <= len(raw) {
			break
		}
		*p.block = omitted
		excess -= p.size - len(raw)
		if excess <= 0 {
			return blocks
		}
	}
	return nil // the index itself cannot fit; the card remains usable
}

func (e *displayEval) fits(v any, limit int) bool {
	if !e.ok() {
		return false
	}
	data, err := json.Marshal(v)
	return err == nil && len(data) <= limit
}

// visible drops whitespace-only output, such as a literal separator between
// two missing values, so clients never draw an orphan hint or marker.
func visible(spans []view.PluginSpan) []view.PluginSpan {
	if strings.TrimSpace(plain(spans)) == "" {
		return nil
	}
	return spans
}

func compactUniform(spans []view.PluginSpan) []view.PluginSpan {
	if len(spans) < 2 {
		return spans
	}
	style := spans[0]
	style.Text = ""
	for _, span := range spans[1:] {
		span.Text = ""
		if span != style {
			return spans
		}
	}
	style.Text = plain(spans)
	return []view.PluginSpan{style}
}

func plain(spans []view.PluginSpan) string {
	if len(spans) == 1 {
		return spans[0].Text
	}
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Preserve span styling across a line cut, including newlines split across
// expressions. The omitted count belongs to the enclosing block.
func clip(spans []view.PluginSpan, limit int) ([]view.PluginSpan, int) {
	if limit == 0 {
		return spans, 0
	}
	lines := 1
	end := len(spans)
	for i, s := range spans {
		for j, r := range s.Text {
			if r != '\n' {
				continue
			}
			if lines == limit {
				end = i
				if j > 0 {
					spans[i].Text = strings.Clone(s.Text[:j])
					end++
				}
			}
			lines++
		}
	}
	clear(spans[end:])
	return spans[:end], max(0, lines-limit)
}

func (e *displayEval) blocks(list *node, s scope) []view.DisplayBlock {
	var out []view.DisplayBlock
	for _, b := range list.items() {
		if !e.spend(0) {
			break
		}
		if !e.matches(b.get("when"), s.row) {
			continue
		}
		block := view.DisplayBlock{Kind: b.get("kind").str()}
		switch block.Kind {
		case "section":
			block.Blocks = e.blocks(b.get("blocks"), s)
			if len(block.Blocks) == 0 {
				continue
			}
			block.Label = plain(e.emit(e.spans(b.get("title"), s)))
			block.Collapsed = b.flag("collapsed")
		case "list":
			block.Rows, block.Omitted = e.rows(b, s.row)
			if len(block.Rows) == 0 {
				continue
			}
		default:
			if e.collect {
				continue
			}
			var spans []view.PluginSpan
			switch block.Kind {
			case "field":
				block.Label = plain(e.emit(e.spans(b.get("label"), s)))
				spans = e.spans(b.get("value"), s)
			case "line":
				spans = e.spans(b.get("spans"), s)
			case "heading":
				spans = e.spans(b.get("text"), s)
			case "output":
				if e.spend(len(e.output)) {
					spans = []view.PluginSpan{{Text: clean(e.output)}}
				}
			default:
				spans = e.spans(b.get("value"), s)
			}
			limit, _ := b.get("max_lines").integer()
			spans, block.Omitted = clip(spans, int(limit))
			spans = e.emit(spans)
			if len(spans) == 0 && block.Omitted == 0 {
				continue
			}
			switch block.Kind {
			case "markdown", "code", "output":
				block.Text = plain(spans)
			default:
				block.Spans = spans
			}
		}
		out = append(out, block)
	}
	return out
}

func (e *displayEval) rows(b, parent *node) ([]view.DisplayRow, int) {
	var rows []view.DisplayRow
	limit, _ := b.get("max_rows").integer()
	if limit == 0 {
		limit = maxRows
	}
	row := b.get("row")
	when := row.get("when")
	items := e.lookup(b.get("each"), parent).items()
	count := 0
	for i, item := range items {
		if count >= int(limit) && when == nil {
			count += len(items) - i
			break
		}
		if !e.spend(0) {
			break
		}
		if !e.matches(when, item) {
			continue
		}
		count++
		if count > int(limit) {
			continue
		}
		var r view.DisplayRow
		s := scope{item, &r.Timer}
		if !e.collect {
			r.Collapsed = row.flag("collapsed")
			r.Spans = e.emit(e.spans(row.get("spans"), s))
			r.Meta = e.emit(e.spans(row.get("meta"), s))
			// Presentation-only fields never claim the row timer.
			ps := scope{row: item}
			r.Marker = visible(e.emit(e.spans(row.get("marker"), ps)))
			if r.Marker != nil {
				r.MarkerLabel = strings.TrimSpace(plain(e.emit(e.spans(row.get("markerLabel"), ps))))
			}
			r.Hint = visible(e.emit(e.spans(row.get("hint"), ps)))
		}
		if sub := row.get("open").get("subsession"); sub != nil && e.sub != nil {
			r.Open = e.open(sub, item, i)
		}
		r.Blocks = e.blocks(row.get("blocks"), s)
		if !e.collect {
			rows = append(rows, r)
		}
	}
	return rows, max(0, count-int(limit))
}

// Child is a row address and the native descriptor, not an authorization to
// open it. The driver checks descriptor validity and session binding.
type Child struct {
	Index  int
	Active bool
	Model  string
	Ref    json.RawMessage
}

// HasChildren checks for a declared child reader without inspecting a tool payload.
func (r *Registry) HasChildren(driver, name string) bool {
	t := r.lookup(driver, name)
	return driver == "pi" && t != nil && t.hasChildren
}

func (r *Registry) Children(driver, name string, details json.RawMessage) (rpc string, children []Child) {
	t := r.lookup(driver, name)
	if t == nil || driver != "pi" || !t.hasChildren {
		return "", nil
	}
	e := displayEval{evaluation: t.start(nil, details)}
	if e.evaluation == nil {
		return "", nil
	}
	e.indexChildren(t)
	if !e.ok() {
		return "", nil
	}
	return t.SubsessionRPC(), slices.DeleteFunc(e.children, func(c Child) bool { return c.Index < 0 })
}

// Index both surfaces before rendering either. Even a lazy card must suppress
// ambiguous actions, and the full item should only carry a shared header and intro once.
func (e *displayEval) indexChildren(t *Template) {
	e.sub = t.root.get("subsession")
	e.seen = make(map[int]childSlot)
	e.collect = true
	e.blocks(t.root.get("card").get("blocks"), scope{})
	e.detail = true
	e.blocks(t.root.get("detail"), scope{})
	e.detail, e.collect = false, false
}

func (e *displayEval) open(sub, item *node, index int) *view.DisplayOpen {
	if n := e.lookup(sub.get("index"), item); n != nil {
		i, ok := n.integer()
		if !ok || i < 0 || int64(int(i)) != i {
			return nil
		}
		index = int(i)
	}
	slot, seen := e.seen[index]
	if e.collect {
		var ref json.RawMessage
		if n := e.lookup(sub.get("ref"), item); n != nil && e.spend(len(n.raw)) {
			ref = n.raw
		}
		if seen {
			pos := slot.pos
			if e.detail {
				slot.detail = true
				e.seen[index] = slot
			}
			// Card and detail can repeat a recording. A conflicting address
			// stays invalid even if a later row repeats the original ref.
			if !bytes.Equal(e.children[pos].Ref, ref) {
				e.children[pos].Index = -1
			}
			return nil
		}
		e.seen[index] = childSlot{pos: len(e.children), detail: e.detail}
		c := Child{Index: index, Ref: bytes.Clone(ref)}
		if cond := sub.get("active"); cond != nil {
			c.Active = e.matches(cond, item)
		}
		model := e.lookup(sub.get("model"), item).str()
		if e.spend(len(model)) {
			c.Model = clean(model)
		}
		e.children = append(e.children, c)
		return nil
	}
	if !seen || e.children[slot.pos].Index < 0 {
		return nil
	}
	o := &view.DisplayOpen{Kind: "subsession", Task: index, CollapseTools: e.sub.flag("collapseTools")}
	if !e.summary && (e.detail || !slot.detail) {
		s := scope{row: item}
		o.Header = e.blocks(e.sub.get("header"), s)
		o.Intro = e.blocks(e.sub.get("intro"), s)
	}
	return o
}
