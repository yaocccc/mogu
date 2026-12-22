package render

import (
	"cmp"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// A turn owns its heading, gaps and frame. Its immutable parts own only
// local rows and hit regions, so a changed part can move its neighbors
// without laying them out again. Only the first item of a tool run has a part.
type turnItem struct {
	thought, body *turnBlock
	run           int
}

// A background may pad a line beyond the last selectable cell.
type rowMetrics struct {
	spans []ContentSpan
	cells []int
}

type turnBlock struct {
	rowMetrics
	rows     []string
	width    int
	blankEnd bool
	labels   []codeLabel
	doc      Document
}

type turnCache struct {
	old, next     []turnItem
	before, after []transcriptItemKey
	folds         map[string]bool
	foldsChanged  bool
}

func (c *turnCache) reuse(i, n int, opts Options) turnItem {
	if c == nil || i >= len(c.old) {
		return turnItem{}
	}
	prev := c.old[i]
	if prev.run != n {
		return turnItem{}
	}
	before, after := c.before[i:i+n], c.after[i:i+n]
	if before[0].id != after[0].id || before[0].role != after[0].role {
		return turnItem{}
	}
	if IsTool(after[0].role) {
		if !slices.Equal(before, after) {
			return turnItem{}
		}
	} else {
		a, b := before[0], after[0]
		if a.thinking != b.thinking || a.role == "thinking" && a.text != b.text {
			prev.thought = nil
		}
		a.thinking, b.thinking = "", ""
		if a != b {
			prev.body = nil
		}
	}
	if c.foldsChanged && prev.body != nil && sectionFoldsChanged(cachedSection{items: before, doc: prev.body.doc}, c.folds, opts.Expanded) {
		prev.body = nil
	}
	return prev
}

// The Markdown prefix can already be compacted except for its last row.
// Finish measurement once per part. Snug code decorations are independent
// of siblings: their own measured width is a lower bound on the frame.
func (b *turnBlock) measure(compact bool, inner, cell int, theme config.Theme) {
	if len(b.rows) == 0 {
		return
	}
	b.blankEnd = strings.TrimSpace(ansi.Strip(b.rows[len(b.rows)-1])) == ""
	if compact {
		from := 0
		if b.width > 0 {
			from = len(b.rows) - 1
		}
		b.width = max(b.width, compactRows(b.rows[from:])+4)
		for _, label := range b.labels {
			b.width = max(b.width, snugCodeWidth(b.rows[label.row:label.end], ansi.StringWidth(copyButton(theme)))+4)
		}
	}
	b.doc.decorateCode(b.rows, b.labels, 0, cell, inner, cardBackground(theme), true, theme)
	b.spans = make([]ContentSpan, len(b.rows))
	if compact {
		b.cells = make([]int, len(b.rows))
	}
	for i, row := range b.rows {
		b.spans[i] = contentSpan(row, 0)
		if compact {
			b.cells[i] = ansi.StringWidth(row)
		}
	}
}

func toolGroupBlock(run []view.Item, theme config.Theme, opts Options, inner int, compact bool) *turnBlock {
	id := "tool-group:" + run[0].ID
	active := id == opts.activityGroup
	expanded, set := opts.Expanded[id]
	if !set {
		expanded = active || opts.ExpandTools
	}
	header := Block{ID: id, Role: "toolGroup", End: 1, Foldable: true, Expanded: expanded}
	if !expanded {
		for _, it := range run {
			header.MessageIndex = max(header.MessageIndex, it.MessageIndex)
		}
	}
	b := &turnBlock{rows: []string{toolGroupHeader(run, expanded, theme, inner, active)}}
	b.doc.Blocks = []Block{header}
	if active {
		b.doc.ActivityRows = []int{0}
	}
	if expanded {
		opts.liveSecond = &b.doc.LiveSecond
		rows, blocks := toolRun(run, theme, opts, inner, active)
		b.rows = append(b.rows, rows...)
		b.doc.Blocks = appendBlocks(b.doc.Blocks, blocks, 1)
	}
	b.measure(compact, inner, 0, theme)
	indent := min(2, max(0, inner-1))
	if toolGutter(theme) && inner-indent >= 8 {
		prefix := strings.Repeat(" ", indent)
		mid, last := prefix+toolGutterMarker(theme, false), prefix+toolGutterMarker(theme, true)
		for i, row := range b.rows[1:] {
			if strings.HasPrefix(row, mid) || strings.HasPrefix(row, last) {
				s := &b.spans[i+1]    // Group header precedes the calls.
				s.Start += indent + 2 // Exclude the guide and its space.
				s.End = max(s.End, s.Start)
			}
		}
	}
	return b
}

func (part *turnItem) message(it view.Item, theme config.Theme, opts Options, inner, cell int, compact bool, md markdownFunc) {
	thinking := Variant(it.Role == "thinking", it.Text, it.Thinking)
	if part.thought == nil && opts.ShowThinking && thinking != "" {
		rows := appendWrapped(nil, "thinking", theme.Thinking, inner)
		part.thought = &turnBlock{rows: appendWrapped(rows, Clean(thinking), theme.Thinking, inner)}
		part.thought.measure(compact, inner, cell, theme)
	}
	if part.body == nil {
		b := &turnBlock{}
		if it.Role != "thinking" {
			m, page := opts.messageBody(it, inner, theme, md)
			b.rows, b.labels, b.width = slices.Clone(m.rows), m.labels, m.compactWidth
			b.doc.messageTargets = appendMessageTargets(nil, m.targets, 0, cell)
			b.doc.Blocks, b.doc.LiveSecond = page.Targets, page.LiveSecond
		}
		if it.Error {
			b.rows = appendWrapped(b.rows, tr(theme, "Response ended with an error", "回复因错误结束"), theme.Error, inner)
			b.width = 0 // More than the last Markdown row needs measuring.
		}
		b.measure(compact, inner, cell, theme)
		part.body = b
	} else if it.Role != "thinking" && !(opts.ProjectMessages && HasMessageDetail(it)) {
		// Keep the unchanged Markdown entry in this generation's cache.
		md(it.Text, inner, theme, false)
	}
}

func (doc *Document) assistantSection(items []view.Item, theme config.Theme, opts Options, width, margin int, md markdownFunc, labels *[]codeLabel, cache *turnCache) ([]string, []ContentSpan) {
	inner := assistantInner(width, theme)
	minimal := minimalStyle(theme)
	compact := !minimal && width >= 8
	top := Variant(compact || minimal, 1, 0)
	cell := margin + Variant(compact, 2, 0)
	// Keep layout order (nil marks a gap) so we can size the row slices once.
	// Allow two thought/prose/tool groups and their gaps before growing.
	blocks := make([]*turnBlock, 0, 12)
	rows, bubbleWidth := 0, 0
	blankEnd, afterTools := true, false
	gap := func() {
		blocks = append(blocks, nil)
		rows++
		blankEnd = true
	}
	add := func(b *turnBlock) {
		if b == nil || len(b.rows) == 0 {
			return
		}
		offset := top + rows
		blocks = append(blocks, b)
		rows += len(b.rows)
		*labels = markdownBody{labels: b.labels}.appendLabels(*labels, offset)
		doc.appendMetadata(b.doc, offset)
		bubbleWidth = max(bubbleWidth, b.width)
		blankEnd = b.blankEnd
	}
	for i := 0; i < len(items); {
		start := i
		it := items[i]
		i++
		if IsTool(it.Role) {
			for i < len(items) && IsTool(items[i].Role) {
				i++
			}
		}
		part := cache.reuse(start, i-start, opts)
		part.run = i - start
		if IsTool(it.Role) {
			if !blankEnd {
				gap()
			}
			if part.body == nil {
				part.body = toolGroupBlock(items[start:i], theme, opts, inner, compact)
			}
			add(part.body)
			afterTools = true
		} else {
			part.message(it, theme, opts, inner, cell, compact, md)
			if part.thought != nil || len(part.body.rows) > 0 {
				if afterTools {
					gap()
				}
				afterTools = false
				row := top + rows
				idx := len(doc.Blocks)
				doc.Blocks = append(doc.Blocks, Block{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, Start: row})
				add(part.thought)
				if part.thought != nil && it.Role != "thinking" && it.Text != "" {
					gap()
				}
				if it.Role == "assistant" {
					doc.Blocks[idx].ProseOffset = top + rows - row
				}
				add(part.body)
				doc.Blocks[idx].End = top + rows
			}
		}
		if cache != nil {
			cache.next[start] = part
		}
	}
	if rows == 0 {
		return nil, nil
	}
	at, capacity := 0, rows
	if minimal {
		// Reserve the heading and leave room for stats and the section gap.
		at, capacity = 1, rows+3
	}
	body := make([]string, at+rows, capacity)
	metrics := rowMetrics{spans: make([]ContentSpan, at+rows, capacity)}
	if compact {
		metrics.cells = make([]int, rows)
	}
	for _, b := range blocks {
		if b == nil {
			metrics.spans[at].Content = true
			at++
			continue
		}
		copy(body[at:], b.rows)
		copy(metrics.spans[at:], b.spans)
		if compact {
			copy(metrics.cells[at:], b.cells)
		}
		at += len(b.rows)
	}
	if top == 0 {
		return body, metrics.spans
	}
	stats := ""
	for _, it := range slices.Backward(items) {
		if stats = oneLine(opts.AssistantStats[it.ID]); stats != "" {
			break
		}
	}
	title := cmp.Or(oneLine(opts.AssistantTitle), tr(theme, "Assistant", "助手"))
	if minimal {
		return assistantMinimal(body, metrics.spans, title, stats, inner, theme)
	}
	title = "󰧑 " + title
	if stats != "" {
		title += " · " + stats
	}
	bubbleWidth = min(width, max(bubbleWidth, ansi.StringWidth(title)+6))
	return framedContent(body, metrics, title, bubbleWidth, "assistant", false, width, theme)
}
