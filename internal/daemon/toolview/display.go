package toolview

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

const (
	cardLimit   = 8 << 10
	detailLimit = 64 << 10
)

type displayEval struct {
	*evaluation
	output  string
	named   bool
	actions *actions
}

// Display is the unscoped counterpart of DisplayFor.
func (r *Registry) Display(driver string, item view.Item) *view.ToolDisplay {
	return r.DisplayFor(driver, item, Scope{})
}

// DisplayFor renders only the card, regardless of the native item's summary flag.
func (r *Registry) DisplayFor(driver string, item view.Item, binding Scope) *view.ToolDisplay {
	d, _ := r.card(driver, item, binding, "")
	return d
}

func (r *Registry) card(driver string, item view.Item, binding Scope, target string) (*view.ToolDisplay, *displayEval) {
	t := r.lookup("card", driver, item.ToolName)
	if t == nil || item.Role != "" && item.Role != "tool" && item.Role != "toolResult" {
		return nil, nil
	}
	e := r.startDisplay(t, driver, item)
	if e == nil {
		return nil, nil
	}
	if t.root.get("views") != nil && item.ID != "" {
		e.actions = r.actions(driver, item, binding, t, target)
	}
	card := t.root.get("card")
	d := &view.ToolDisplay{Plugin: t.plugin, Expanded: t.root.flag("expanded"), GenericDetail: true}
	s := scope{timer: &d.Timer}
	d.Title = e.emit(e.spans(card.get("title"), s))
	d.Badge = e.emit(e.spans(card.get("badge"), s))
	d.Blocks = e.blocks(card.get("blocks"), s)
	if !e.ok() || len(d.Title)+len(d.Badge)+len(d.Blocks) == 0 && d.Timer == nil {
		return nil, nil
	}
	if !fits(d, cardLimit) {
		// Share repeated style metadata without dropping text or rows.
		for _, block := range d.Blocks {
			for i := range block.Rows {
				row := &block.Rows[i]
				row.Meta = compactUniform(row.Meta)
				row.Hint = compactUniform(row.Hint)
			}
		}
		// An actionable summary may be the only way to reach a task.
		if e.actions != nil {
			for limit := 256; limit >= 16 && !fits(d, cardLimit); limit /= 2 {
				clipSpans(d.Title, limit)
				clipSpans(d.Badge, limit)
				clipBlocks(d.Blocks, limit)
			}
		}
		if !fits(d, cardLimit) {
			return nil, nil
		}
	}
	return d, e
}

func (r *Registry) startDisplay(t *Template, driver string, item view.Item) *displayEval {
	e := &displayEval{evaluation: t.start(item.Arguments, item.Details), output: item.Text}
	if e.evaluation == nil {
		return nil
	}
	if tr := r.lookup("transcript", driver, item.ToolName); tr != nil {
		e.hideRefs(tr.root)
	}
	e.remaining = cardLimit
	return e
}

// Summary evaluates only the newest matching call, never a stale fallback.
// A nil registry still supports sources; there are no transcript refs to hide.
func (r *Registry) Summary(t *Template, driver string, items []view.Item) []view.DisplayBlock {
	if _, ok := drivers[driver]; !ok || t == nil || t.kind != "summary" {
		return nil
	}
	name := t.root.get("tool").str()
	if !slices.Contains(t.keys, driver+":"+name) {
		return nil
	}
	for i := len(items) - 1; i >= max(0, len(items)-8192); i-- {
		item := &items[i]
		if item.Role != "tool" && item.Role != "toolResult" || toolName(driver, item.ToolName) != name {
			continue
		}
		if item.DeferredBytes != 0 || item.ToolSummary {
			return nil
		}
		e := r.startDisplay(t, driver, *item)
		if e == nil || e.arguments.missing() && e.details.missing() && item.Text == "" {
			return nil
		}
		blocks := e.blocks(t.root.get("card").get("blocks"), scope{})
		if !e.ok() || len(blocks) == 0 || !fits(blocks, cardLimit) {
			return nil
		}
		return blocks
	}
	return nil
}

// ProjectMessages decorates only the retained replay, newest first. Share a
// work budget across the batch and never evict native text for a layout.
func (r *Registry) ProjectMessages(driver, name string, items []view.Item, budget int) []view.Item {
	t := r.lookup("transcript", driver, name)
	if t == nil {
		return items
	}
	messages := t.root.get("messages")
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
	for i, span := range spans {
		if (e.named || e.actions != nil) && len(span.Text) > e.remaining {
			// Keep an excerpt, leaving room for following fields and activities.
			spans[i].Text = excerpt(span.Text, min(8192, e.remaining/2))
			e.remaining = max(0, e.remaining-len(spans[i].Text))
			return spans[:i+1]
		}
		e.remaining -= len(span.Text)
	}
	return spans
}

func excerpt(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + "…"
}

func fits(v any, limit int) bool {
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
		case "button":
			block.Key = b.get("key").str()
			block.Action = e.actions.issue(b.get("on"), block.Key, nil)
			if block.Action == nil {
				continue
			}
			block.Label = b.get("label").str()
			if block.Label == "" {
				block.Label = block.Action.Label
			}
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
	limit, _ := b.get("max_rows").integer()
	tail, _ := b.get("tail").integer()
	if tail > 0 {
		limit = tail
	}
	if limit == 0 {
		limit = maxRows
	}
	row := b.get("row")
	when := row.get("when")
	items := e.lookup(b.get("each"), parent).items()
	key := row.get("key")
	// Check identity over the complete source, including filtered/omitted
	// duplicates. Never render the bodies of rows outside the requested window.
	var unique map[string]*node
	if key != nil {
		unique = make(map[string]*node)
		for _, item := range items {
			k, _ := e.rowKey(key, item)
			if !e.ok() {
				return nil, 0
			}
			if k != "" {
				if _, exists := unique[k]; exists {
					unique[k] = nil
				} else {
					unique[k] = item
				}
			}
		}
	}
	count := len(items)
	if when != nil {
		var matching []*node
		for _, item := range items {
			if !e.ok() {
				return nil, 0
			}
			if e.matches(when, item) {
				matching = append(matching, item)
			}
		}
		items = matching
		count = len(items)
	}
	omitted := max(0, count-int(limit))
	if tail > 0 {
		items = items[omitted:]
	} else {
		items = items[:count-omitted]
	}
	var rows []view.DisplayRow
	for _, item := range items {
		if !e.spend(0) {
			break
		}
		var r view.DisplayRow
		s := scope{item, &r.Timer}
		if key != nil {
			k, identity := e.rowKey(key, item)
			if unique[k] == item {
				r.Key = k
				r.Action = e.actions.issue(row.get("on"), identity, item)
			}
		}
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
		r.Blocks = e.blocks(row.get("blocks"), s)
		rows = append(rows, r)
	}
	return rows, omitted
}
