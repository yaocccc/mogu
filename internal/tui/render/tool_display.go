package render

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// DisplayPage is the same read-only layout for card bodies, details and child
// introductions. Targets use document rows, never terminal escape sequences.
type DisplayPage struct {
	Lines      []string
	Targets    []Block
	LiveSecond int64
}

// A card records only the first line of each loading row. Its offset includes
// the assistant heading, preceding tools and the card's own frame.
type loadingLayout struct {
	doc    *Document
	offset int
}

type displayLayout struct {
	DisplayPage
	theme  config.Theme
	width  int
	second int64
	folds  map[string]bool
	parent string
	task   *Block // innermost open row; ordinary sublines inherit its action
	// compact puts leaf child-session rows of a card on one line.
	compact bool
	loading loadingLayout
}

func liveTimer(t *view.DisplayTimer) bool { return t != nil && t.StartedAt > 0 && t.FinishedAt <= 0 }

func blocksLive(blocks []view.DisplayBlock) bool {
	for _, b := range blocks {
		if blocksLive(b.Blocks) {
			return true
		}
		for _, r := range b.Rows {
			if liveTimer(r.Timer) || blocksLive(r.Blocks) {
				return true
			}
		}
	}
	return false
}

// A detail-only projection must not displace the host's transcript card.
func hasDisplayCard(d *view.ToolDisplay) bool {
	return d != nil && (len(d.Title)+len(d.Badge)+len(d.Blocks) != 0 || d.Timer != nil)
}

// HasToolCard reports whether the projection can supply the transcript card
// without the native payload. A detail-only projection cannot.
func HasToolCard(item *view.Item) bool {
	return IsTool(item.Role) && hasDisplayCard(item.Display)
}

func displayLive(d *view.ToolDisplay) bool {
	return d != nil && (liveTimer(d.Timer) || blocksLive(d.Blocks))
}

func (l *displayLayout) timer(t *view.DisplayTimer) string {
	if t == nil || t.StartedAt <= 0 {
		return ""
	}
	end := t.FinishedAt
	if liveTimer(t) {
		l.LiveSecond = l.second
		end = l.second * 1000
	}
	elapsed := max(0, end-t.StartedAt)
	seconds := elapsed / 1000
	if elapsed%1000 >= 500 {
		seconds++
	}
	if seconds > int64((1<<63-1)/time.Second) {
		return ""
	}
	return (time.Duration(seconds) * time.Second).String()
}

func spanText(spans []view.PluginSpan) string {
	var s strings.Builder
	for _, span := range spans {
		s.WriteString(span.Text)
	}
	return s.String()
}

func (l *displayLayout) add(depth int, heading bool, spans ...view.PluginSpan) {
	start := len(l.Lines)
	l.addLines(depth, heading, spans...)
	l.mark(start)
}

// mark attaches the current task action to the lines appended since start.
func (l *displayLayout) mark(start int) {
	if l.task == nil || start == len(l.Lines) {
		return
	}
	// Keep targets sorted and disjoint for hit testing. A fold header or a
	// nested task splits the surrounding task into separate clickable runs.
	if n := len(l.Targets); n > 0 && l.Targets[n-1].ID == l.task.ID && l.Targets[n-1].End == start {
		l.Targets[n-1].End = len(l.Lines)
		return
	}
	b := *l.task
	b.Start, b.End = start, len(l.Lines)
	l.Targets = append(l.Targets, b)
}

func (l *displayLayout) addLines(depth int, heading bool, spans ...view.PluginSpan) {
	// Clean the concatenation before wrapping: an escape can cross a span
	// boundary. Apply only trusted style attributes, after row boundaries exist.
	indent := strings.Repeat(" ", min(depth*2, max(0, l.width-4)))
	text := spanText(spans)
	rows := visualWrap(Clean(text), l.width-len(indent))
	for _, row := range PluginInlineRows(text, spans, rows, l.theme, heading) {
		l.Lines = append(l.Lines, indent+row)
	}
}

func muted(text string) view.PluginSpan  { return view.PluginSpan{Text: text, Tone: "muted"} }
func accent(text string) view.PluginSpan { return view.PluginSpan{Text: text, Tone: "accent"} }
func dim(text string) view.PluginSpan    { return view.PluginSpan{Text: text, Tone: "dim"} }

// appendTimer keeps the original spacing on plain rows and badged headings.
func appendTimer(spans []view.PluginSpan, elapsed string, dotted bool) []view.PluginSpan {
	if elapsed == "" {
		return spans
	}
	if dotted {
		if oneLine(spanText(spans)) == "" {
			return []view.PluginSpan{dim(elapsed)}
		}
		return append(spans, dim(" · "+elapsed))
	}
	return append(spans, muted(Variant(len(spans) > 0, "  ", "")+elapsed))
}

// heading also returns the tool name inserted by the host, if any.
func (l *displayLayout) heading(item view.Item) ([]view.PluginSpan, string) {
	d := item.Display
	elapsed := l.timer(d.Timer)
	batch := l.compact && len(d.Title) > 0 && len(d.Badge) == 0 && elapsed != ""
	var spans []view.PluginSpan
	var name string
	if len(d.Title) == 0 || batch {
		name = oneLine(item.ToolName)
		spans = append(spans, view.PluginSpan{Text: cmp.Or(name, "tool") + Variant(batch, " ", "")})
	}
	for _, span := range d.Title {
		// Beside the host's tool name, an untoned title reads as its summary.
		if batch && span.Tone == "" {
			span.Tone = "dim"
		}
		spans = append(spans, span)
	}
	if len(d.Badge) > 0 {
		spans = append(spans, muted("  "))
		spans = append(spans, d.Badge...)
	}
	return appendTimer(spans, elapsed, batch), name
}

func displaySource(item view.Item) string {
	name, plugin := oneLine(item.ToolName), oneLine(item.Display.Plugin)
	if name == plugin || name == "" {
		return "[" + plugin + "]"
	}
	return name + " · [" + plugin + "]"
}

func displayCard(item view.Item, th config.Theme, opts Options, width int) ([]string, []Block) {
	d := item.Display
	expanded, set := opts.Expanded[item.ID]
	if !set {
		expanded = opts.ExpandTools || !opts.earlierTool && d.Expanded
	}
	l := displayLayout{theme: th, width: width, second: opts.displaySecond, folds: opts.Expanded, parent: item.ID, compact: true}
	heading, name := l.heading(item)
	marker := toolCallMarker(item, expanded, th)
	text := spanText(heading)
	title := PluginInlineRows(text, heading, []string{oneLine(text)}, th, false)[0]
	badge := ""
	if !expanded {
		badge = paint("["+oneLine(d.Plugin)+"]", th.Muted)
	}
	if tokens := tokenBadge(item.EstimatedTokens, th); tokens != "" && ansi.StringWidth(badge)+ansi.StringWidth(tokens)+12 <= width {
		badge = strings.TrimSpace(badge + " " + tokens)
	}
	header := withToolBadge(marker+title, badge, width, 1, false)
	root := Block{ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, End: 1, Foldable: true, Expanded: expanded}
	if !expanded {
		return []string{header}, []Block{root}
	}
	if width >= 8 {
		l.width -= 4
	}
	root.InspectHeader = name != "" && name == oneLine(d.Plugin)
	if !root.InspectHeader {
		l.add(0, false, muted(displaySource(item)))
	}
	if ansi.StringWidth(marker+title)+ansi.StringWidth(badge)+Variant(badge != "", 1, 0) > width {
		l.add(0, false, heading...)
	}
	offset := 1
	if width >= 8 && !minimalStyle(th) && !toolGutter(th) {
		offset++
	}
	l.loading = opts.loading
	l.loading.offset += offset
	l.blocks(d.Blocks, 0, "card:"+item.ID)
	body := l.Lines
	if width >= 8 && len(body) > 0 {
		body = frame(body, "", width, "tool", false, width, th)
	}
	root.End += len(body)
	return append([]string{header}, body...), appendBlocks([]Block{root}, l.Targets, offset)
}

// DisplayDetail never delegates raw content to a specialized view. Raw is a
// host action; templates cannot suppress it or select which arguments to show.
func DisplayDetail(item view.Item, th config.Theme, width int, folds map[string]bool, raw bool) DisplayPage {
	if item.Display == nil || !IsTool(item.Role) {
		return DisplayPage{}
	}
	// Detail may be only a child index. Never expose it as a second
	// inspector, even if a previous projection had the raw toggle on.
	if item.Display.GenericDetail {
		return DisplayPage{Lines: nativeToolRows(item, th, width)}
	}
	l := displayLayout{theme: th, width: width, second: time.Now().Unix(), folds: folds, parent: item.ID}
	label := tr(th, "Show raw", "显示原始内容")
	if raw {
		label = tr(th, "Show view", "显示视图")
	}
	l.add(0, false, accent("↔ "+label))
	l.Targets = append(l.Targets, Block{Role: "displayRaw", End: len(l.Lines)})
	// Execution status belongs to the host, even on raw or empty projections.
	status := tr(th, "Done", "完成")
	switch {
	case item.Error:
		status = tr(th, "Failed", "失败")
	case item.Running:
		status = tr(th, "Running", "运行中")
	case !item.HasResult:
		status = tr(th, "No result (interrupted)", "没有结果（已中断）")
	}
	l.add(0, false, muted(displaySource(item)+" · "+status))
	if raw {
		for _, field := range []struct{ label, value string }{
			{tr(th, "Arguments", "参数"), string(item.Arguments)},
			{tr(th, "Output", "输出"), item.Text},
			{tr(th, "Details", "详情"), string(item.Details)},
		} {
			l.add(0, true, accent(field.label))
			l.add(0, false, view.PluginSpan{Text: field.value})
		}
	} else {
		heading, _ := l.heading(item)
		l.add(0, false, heading...)
		blocks := item.Display.Detail
		if len(blocks) == 0 {
			blocks = item.Display.Blocks
		}
		l.blocks(blocks, 0, "detail:"+item.ID)
	}
	return l.DisplayPage
}

func DisplayIntro(blocks []view.DisplayBlock, th config.Theme, width int, folds map[string]bool) DisplayPage {
	return DisplayBlocks(blocks, th, width, folds, "intro")
}

// HasMessageDetail distinguishes a message projection from a tool's inspector.
func HasMessageDetail(item view.Item) bool {
	return (item.Role == "user" || item.Role == "assistant") && item.Display != nil && len(item.Display.Detail) > 0
}

// DisplayMessage keeps the original text behind an independent local fold.
func DisplayMessage(item view.Item, th config.Theme, width int, folds map[string]bool, path string) DisplayPage {
	l := displayLayout{theme: th, width: width, second: time.Now().Unix(), folds: folds}
	l.blocks(item.Display.Detail, 0, path+"/view")
	if item.Text != "" {
		raw := view.DisplayBlock{Kind: "section", Label: tr(th, "Original", "原文"), Collapsed: true,
			Blocks: []view.DisplayBlock{{Kind: "text", Text: item.Text}}}
		l.blocks([]view.DisplayBlock{raw}, 0, path+"/raw")
	}
	return l.DisplayPage
}

// DisplayBlocks renders a read-only projection. The path scopes local folds;
// without a parent tool there are no recording actions.
func DisplayBlocks(blocks []view.DisplayBlock, th config.Theme, width int, folds map[string]bool, path string) DisplayPage {
	l := displayLayout{theme: th, width: width, second: time.Now().Unix(), folds: folds}
	l.blocks(blocks, 0, path)
	return l.DisplayPage
}

func (l *displayLayout) foldTarget(id string, start int, expanded bool) {
	l.Targets = append(l.Targets, Block{ID: id, Role: "displaySection", InspectorParent: l.parent, Start: start, End: len(l.Lines), Foldable: true, Expanded: expanded})
}

func (l *displayLayout) blocks(blocks []view.DisplayBlock, depth int, path string) {
	for i, b := range blocks {
		id := path + "/" + strconv.Itoa(i)
		switch b.Kind {
		case "section":
			expanded, set := l.folds[id]
			if !set {
				expanded = !b.Collapsed
			}
			start := len(l.Lines)
			l.addLines(depth, true, accent(Variant(expanded, "⌄ ", "› ")+b.Label))
			l.foldTarget(id, start, expanded)
			if expanded {
				l.blocks(b.Blocks, depth+1, id)
			}
		case "list":
			for j, r := range b.Rows {
				l.row(r, depth, id+"/"+strconv.Itoa(j))
			}
		case "line", "text", "field", "heading", "code", "output", "markdown":
			spans := b.Spans
			if len(spans) == 0 {
				spans = []view.PluginSpan{{Text: b.Text, Code: b.Kind == "code"}}
			}
			if b.Kind == "field" {
				spans = append([]view.PluginSpan{muted(b.Label + ": ")}, spans...)
			}
			if b.Kind == "markdown" {
				spans = displayMarkdown(Clean(b.Text))
			}
			l.add(depth, b.Kind == "heading", spans...)
		default:
			continue
		}
		if b.Omitted > 0 {
			l.add(depth, false, muted(fmt.Sprintf(tr(l.theme, "… %d more", "… 还有 %d 项"), b.Omitted)))
		}
	}
}

// singleLine flattens declared spans to one cleaned line. Spans that are
// already a single clean line keep their styles; otherwise the first span's
// style covers the whole folded text.
func singleLine(spans []view.PluginSpan, limit int) []view.PluginSpan {
	text := spanText(spans)
	one := oneLine(text)
	if limit > 0 {
		one = ansi.Truncate(one, limit, "")
	}
	if one == "" {
		return nil
	}
	if one == text && validPluginSpans(text, spans) {
		return spans
	}
	s := spans[0]
	s.Text = one
	return []view.PluginSpan{s}
}

// rowMarker is the row's declared icon or the default task/bullet glyph. An
// unstyled declared icon uses the accent tone like the default one.
func rowMarker(marker []view.PluginSpan, open bool) []view.PluginSpan {
	spans := singleLine(marker, 4)
	if len(spans) == 0 {
		return []view.PluginSpan{accent(Variant(open, "↗", "•"))}
	}
	out := slices.Clone(spans)
	for i := range out {
		out[i].Tone = cmp.Or(out[i].Tone, "accent")
	}
	return out
}

// DisplayFoldHeader lets a flat log use the same local target and header as
// a plugin row while retaining its native body layout. No ID means no body.
func DisplayFoldHeader(row view.DisplayRow, th config.Theme, width int, folds map[string]bool, id string) DisplayPage {
	l := displayLayout{theme: th, width: width, second: time.Now().Unix(), folds: folds}
	l.foldHeader(row, 0, id)
	return l.DisplayPage
}

// Only a declaration creates a fold. Never synthesize a preview from the
// body: a hint is optional, and must yield to the title on narrow screens.
func (l *displayLayout) foldHeader(row view.DisplayRow, depth int, id string) {
	start := len(l.Lines)
	expanded := id != "" && l.folds[id]
	prefix := "  "
	if id != "" {
		prefix = Variant(expanded, "⌄ ", "› ")
	}
	spans := []view.PluginSpan{muted(prefix)}
	if len(row.Marker) > 0 {
		spans = append(spans, rowMarker(row.Marker, false)...)
		spans = append(spans, muted(" "))
	}
	spans = append(spans, row.Spans...)
	if meta := appendTimer(slices.Clip(row.Meta), l.timer(row.Timer), true); len(meta) > 0 {
		spans = append(spans, muted("  "))
		spans = append(spans, meta...)
	}
	if expanded {
		l.addLines(depth, false, spans...)
	} else {
		indent := strings.Repeat(" ", min(depth*2, max(0, l.width-4)))
		width := l.width - len(indent)
		title := paint(prefix, l.theme.Muted) + l.inlineLine(spans[1:])
		if hint := l.inlineLine(row.Hint); hint != "" && ansi.StringWidth(title)+2 < width {
			title += "  " + hint
		}
		l.Lines = append(l.Lines, indent+fit(title, width))
	}
	if id != "" {
		l.foldTarget(id, start, expanded)
	}
}

func (l *displayLayout) row(row view.DisplayRow, depth int, id string) {
	if row.Collapsed {
		l.foldHeader(row, depth, Variant(len(row.Blocks) != 0, id, ""))
		if len(row.Blocks) != 0 && l.folds[id] {
			l.blocks(row.Blocks, depth+1, id)
		}
		return
	}
	parent := l.task
	open := row.Open != nil && row.Open.Kind == "subsession" && row.Open.Task >= 0 && l.parent != ""
	if open {
		l.task = &Block{ID: id, Role: "subsession", InspectorParent: l.parent, InspectorTask: "subsession:" + strconv.Itoa(row.Open.Task), Expanded: true}
	}
	// Prepare the same parts for compact and wrapped rows without modifying
	// the published slices. Only marker/hint rows opt into the new spacing.
	rich := len(row.Marker)+len(row.Hint) > 0
	if spanText(row.Marker) == "[loading]" {
		row.Marker = []view.PluginSpan{accent(loadingFrames[0])}
		if doc := l.loading.doc; doc != nil {
			doc.loadingRows = append(doc.loadingRows, l.loading.offset+len(l.Lines))
		}
	} else {
		row.Marker = rowMarker(row.Marker, open)
	}
	row.Hint = singleLine(row.Hint, 0)
	row.Meta = appendTimer(slices.Clip(row.Meta), l.timer(row.Timer), rich)
	if open && l.compact && len(row.Blocks) == 0 {
		l.compactRow(depth, row, rich)
	} else {
		spans := row.Marker
		spans[len(spans)-1].Text += " "
		spans = append(spans, row.Spans...)
		if len(row.Hint) > 0 {
			if len(row.Spans) > 0 {
				spans = append(spans, muted("  "))
			}
			spans = append(spans, row.Hint...)
		}
		if len(row.Meta) > 0 {
			spans = append(spans, muted("  "))
			spans = append(spans, row.Meta...)
		}
		l.add(depth, false, spans...)
		l.blocks(row.Blocks, depth+1, id)
	}
	l.task = parent
}

// inlineLine renders spans as one styled line, keeping template spacing.
func (l *displayLayout) inlineLine(spans []view.PluginSpan) string {
	raw := spanText(spans)
	text := strings.TrimSpace(strings.ReplaceAll(Clean(raw), "\n", " "))
	if text == "" {
		return ""
	}
	return PluginInlineRows(raw, spans, []string{text}, l.theme, false)[0]
}

// fitTidy avoids a dangling separator or space before the ellipsis.
func fitTidy(s string, width int) string {
	if width > 1 && ansi.StringWidth(s) > width {
		cut := ansi.Truncate(ansi.Strip(s), width-1, "")
		width = ansi.StringWidth(strings.TrimRight(cut, " ·")) + 1
	}
	return fit(s, width)
}

// Compact leaf tasks share a right edge. Keep the legacy half-row title
// budget; marker/hint rows reserve the status before spending space on hint.
func (l *displayLayout) compactRow(depth int, row view.DisplayRow, rich bool) {
	indent := strings.Repeat(" ", min(depth*2, max(0, l.width-4)))
	width := l.width - len(indent)
	marker := l.inlineLine(row.Marker) + " "
	title, hint := l.inlineLine(row.Spans), l.inlineLine(row.Hint)
	if title == "" {
		title, hint = hint, ""
	}
	head := marker + title
	right := l.inlineLine(row.Meta)
	reserve := max(12, width/2)
	if rich {
		reserve = ansi.StringWidth(marker) + 12
	}
	budget := width - 1 - min(ansi.StringWidth(head), reserve)
	if rich {
		if ansi.StringWidth(right) > budget && budget < 8 {
			right = ""
		} else {
			right = fitTidy(right, budget)
		}
		left := width
		if right != "" {
			left -= ansi.StringWidth(right) + 1
		}
		// One space before the activity, at least three before the
		// statistics (left already reserves one). Drop the activity first.
		rest := left - ansi.StringWidth(head) - 1
		minHint := 6 // retain the narrow-screen cutoff when statistics didn't fit
		if right != "" {
			rest -= 2
			minHint = 5
		}
		if hint != "" && rest >= minHint {
			head += " " + fitTidy(hint, rest)
		} else {
			head = fitTidy(head, left)
		}
	} else if budget >= 2 {
		right = fit(right, budget)
	} else {
		right = ""
	}
	start := len(l.Lines)
	l.Lines = append(l.Lines, indent+withToolBadge(head, right, width, 1, true))
	l.mark(start)
}

// DisplayChild resolves only declared read-only rows. A task index is not a
// recording path or an RPC method. Re-resolve when a summary becomes full.
func DisplayChild(d *view.ToolDisplay, key string) *view.DisplayOpen {
	open, _ := DisplayChildTitle(d, key)
	return open
}

// DisplayChildTitle also returns the child row's label for the pane title.
func DisplayChildTitle(d *view.ToolDisplay, key string) (*view.DisplayOpen, string) {
	row, title := DisplayChildRow(d, key)
	if row == nil {
		return nil, ""
	}
	return row.Open, title
}

// DisplayChildRow prefers the full declaration, even when the card has an
// action for the same task. Only the detail row may carry its introduction.
func DisplayChildRow(d *view.ToolDisplay, key string) (*view.DisplayRow, string) {
	if d == nil {
		return nil, ""
	}
	var find func([]view.DisplayBlock) *view.DisplayRow
	find = func(blocks []view.DisplayBlock) *view.DisplayRow {
		for _, b := range blocks {
			for i := range b.Rows {
				r := &b.Rows[i]
				if o := r.Open; o != nil && o.Kind == "subsession" && o.Task >= 0 && key == "subsession:"+strconv.Itoa(o.Task) {
					return r
				}
				if o := find(r.Blocks); o != nil {
					return o
				}
			}
			if o := find(b.Blocks); o != nil {
				return o
			}
		}
		return nil
	}
	row := find(d.Detail)
	if row == nil {
		row = find(d.Blocks)
	}
	if row == nil {
		return nil, ""
	}
	return row, oneLine(spanText(row.Spans))
}
