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
	Buttons    []PluginButton
	LiveSecond int64
	LiveRows   []int // plugin row headers, including wrapped lines
}

const loadingGlyph = ""

type displayLayout struct {
	DisplayPage
	theme     config.Theme
	width     int
	second    int64
	folds     map[string]bool
	state     *DisplayState
	now       time.Time
	parent    string
	toolViews bool
	summary   bool
	task      *Block // innermost open row; ordinary sublines inherit its action
	// compact puts leaf child-session rows of a card on one line.
	compact bool
}

func liveTimer(t *view.DisplayTimer) bool { return t != nil && t.StartedAt > 0 && t.FinishedAt <= 0 }

func blocksLive(blocks []view.DisplayBlock) bool {
	return hasLiveRows(blocks, false)
}

// PluginBlocksLive is a pre-layout hint, including tabs. The rendered page
// narrows this to rows actually shown after folding, selection and scrolling.
func PluginBlocksLive(blocks []view.DisplayBlock) bool {
	return hasLiveRows(blocks, true)
}

func TimerVisible(rows []int, top, height int) bool {
	return slices.ContainsFunc(rows, func(y int) bool { return y >= top && y < top+height })
}

func hasLiveRows(blocks []view.DisplayBlock, tabs bool) bool {
	for _, b := range blocks {
		if tabs {
			for _, tab := range b.Tabs {
				if PluginBlocksLive(tab.Blocks) {
					return true
				}
			}
		}
		if hasLiveRows(b.Blocks, tabs) {
			return true
		}
		for _, r := range b.Rows {
			if liveTimer(r.Timer) || hasLiveRows(r.Blocks, tabs) {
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
	indent := l.indent(depth)
	text := spanText(spans)
	rows := visualWrap(Clean(text), l.width-len(indent))
	style := pluginStyle{theme: l.theme, heading: heading, summary: l.summary}
	for _, row := range style.rows(text, spans, rows) {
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
	l := displayLayout{theme: th, width: width, second: opts.displaySecond, folds: opts.Expanded, parent: item.ID, toolViews: opts.ToolViews, compact: true}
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
	l.blocks(d.Blocks, 0, "card:"+item.ID)
	body := l.Lines
	if width >= 8 && len(body) > 0 {
		body = frame(body, "", width, "tool", false, width, th)
	}
	root.End += len(body)
	return append([]string{header}, body...), appendBlocks([]Block{root}, l.Targets, offset)
}

// RawTool shows the unprojected fields regardless of the plugin's card.
func RawTool(item view.Item, th config.Theme, width int) []string {
	l := displayLayout{theme: th, width: width}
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

	for _, field := range []struct{ label, value string }{
		{tr(th, "Arguments", "参数"), string(item.Arguments)},
		{tr(th, "Output", "输出"), item.Text},
		{tr(th, "Details", "详情"), string(item.Details)},
	} {
		l.add(0, true, accent(field.label))
		l.add(0, false, view.PluginSpan{Text: field.value})
	}
	return l.Lines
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

// Display shares the tool layout and adds local controls and leaf targets.
// Containers that only allow reading need not dispatch published actions.
func (s *DisplayState) Display(blocks []view.DisplayBlock, th config.Theme, width int, path string, compact bool, now time.Time) DisplayPage {
	return s.display(blocks, th, width, path, compact, now, now.Unix())
}

// Card meters count down by daemon minute even when a row updates by second.
func (s *DisplayState) display(blocks []view.DisplayBlock, th config.Theme, width int, path string, compact bool, meterTime time.Time, second int64) DisplayPage {
	if width < 1 {
		return DisplayPage{}
	}
	l := displayLayout{theme: th, width: width, second: second, now: meterTime, folds: s.Folds, state: s, compact: compact}
	l.blocks(blocks, 0, path)
	return l.DisplayPage
}

// Summary renders the panel's synthetic card sections. Only these headers
// span the content width; nested sections keep their usual layout and paths.
func (s *DisplayState) Summary(cards []view.DisplayBlock, counts map[string]int, th config.Theme, width int, path string, now time.Time) DisplayPage {
	if width < 1 || len(cards) == 0 || cards[0].Kind != "section" {
		return s.Display(cards, th, width, path, false, now)
	}
	l := displayLayout{theme: th, width: width, second: now.Unix(), now: now, folds: s.Folds, state: s, summary: true}
	for i, card := range cards {
		if i > 0 {
			l.Lines = append(l.Lines, paint(strings.Repeat("─", width), visualDim(th)))
		}
		id := path + "/" + displayKey(i, card.Key)
		expanded, set := s.Folds[id]
		expanded = !set || expanded
		progress := ""
		if count, ok := counts[card.Key]; ok {
			progress = " " + strconv.Itoa(count)
		} else if len(card.Blocks) == 1 && card.Blocks[0].Omitted == 0 {
			if done, ok := readOnlyChecklist(card.Blocks[0]); ok {
				progress = fmt.Sprintf(" %d/%d", done, len(card.Blocks[0].Rows))
			}
		}
		// Clip the label first, but never leave a partial count or fraction.
		if width-2 <= len(progress) {
			progress = ""
		}
		title := fit(oneLine(card.Label), width-2-len(progress)) + progress
		label := pluginStyle{theme: th, heading: true, summary: true}.paint(title, view.PluginSpan{})
		arrow := paint(Variant(expanded, "⌄", "›"), th.Text)
		start := len(l.Lines)
		l.Lines = append(l.Lines, label+strings.Repeat(" ", width-1-ansi.StringWidth(title))+arrow)
		l.foldTarget(id, start, expanded)
		if expanded {
			l.blocks(card.Blocks, 0, id)
		}
	}
	return l.DisplayPage
}

func displayKey(i int, key string) string {
	if key != "" {
		return strconv.Quote(key)
	}
	return strconv.Itoa(i)
}

// UniqueRowKeys excludes blank and ambiguous keys. Those rows can still
// use their position locally, but never to identify another snapshot.
func UniqueRowKeys(rows []view.DisplayRow) map[string]bool {
	keys := make(map[string]bool, len(rows))
	for _, r := range rows {
		if strings.TrimSpace(r.Key) != "" {
			_, seen := keys[r.Key]
			keys[r.Key] = !seen
		}
	}
	return keys
}

// StableControls visits declared local controls, including inside closed
// sections. A positional row can only own state within this response.
func StableControls(blocks []view.DisplayBlock, path string, visit func(path, tab string)) {
	for i, b := range blocks {
		id := path + "/" + displayKey(i, b.Key)
		switch b.Kind {
		case "section":
			visit(id, "")
			StableControls(b.Blocks, id, visit)
		case "list":
			keys := UniqueRowKeys(b.Rows)
			for _, r := range b.Rows {
				if !keys[r.Key] {
					continue
				}
				row := id + "/" + strconv.Quote(r.Key)
				if r.Collapsed && len(r.Blocks) != 0 {
					visit(row, "")
				}
				StableControls(r.Blocks, row, visit)
			}
		case "tabs":
			for j, tab := range b.Tabs {
				key := displayKey(j, tab.Key)
				visit(id, key)
				StableControls(tab.Blocks, id+"/"+key, visit)
			}
		}
	}
}

func (l *displayLayout) foldTarget(id string, start int, expanded bool) {
	if l.state != nil {
		l.target(start, PluginButton{Path: id, Fold: true, Expanded: expanded})
		return
	}
	l.Targets = append(l.Targets, Block{ID: id, Role: "displaySection", InspectorParent: l.parent, Start: start, End: len(l.Lines), Foldable: true, Expanded: expanded})
}

func (l *displayLayout) blocks(blocks []view.DisplayBlock, depth int, path string) {
	for i, b := range blocks {
		id := path + "/" + displayKey(i, b.Key)
		start := len(l.Lines)
		switch b.Kind {
		case "tabs":
			l.tabs(b.Tabs, depth, id)
		case "table":
			indent := l.indent(depth)
			for _, line := range DisplayTable(b.Table, l.width-len(indent), l.theme) {
				l.Lines = append(l.Lines, indent+line)
			}
			l.leaf(start, id, b.Action)
		case "meter":
			if b.Percent != nil {
				indent := l.indent(depth)
				q := PluginMeters([]view.PluginMeter{{Label: b.Label, Percent: *b.Percent, Tone: b.Tone, ResetAt: b.ResetAt}}, l.now)
				for _, line := range meterRows(q, l.width-len(indent), l.theme) {
					l.Lines = append(l.Lines, indent+line)
				}
				l.leaf(start, id, b.Action)
			}
		case "button":
			if l.parent != "" {
				parent := l.task
				l.task = l.toolTarget(id, b.Key, b.Action)
				label := b.Label
				if label == "" && b.Action != nil {
					label = b.Action.Label
				}
				if l.task != nil {
					label = "↗ " + label
				}
				l.add(depth, false, accent(label))
				l.task = parent
			} else {
				l.button(depth, id, b.Action, b.Label, nil)
			}
		case "section":
			expanded, set := l.folds[id]
			if !set {
				expanded = !b.Collapsed
			}
			l.addLines(depth, true, view.PluginSpan{Text: Variant(expanded, "⌄ ", "› ") + b.Label})
			l.foldTarget(id, start, expanded)
			if expanded {
				l.blocks(b.Blocks, depth+1, id)
			}
		case "list":
			if _, ok := readOnlyChecklist(b); ok {
				l.checklist(b.Rows, depth)
				break
			}
			var keys map[string]bool
			if l.state != nil {
				keys = UniqueRowKeys(b.Rows)
			}
			for j, r := range b.Rows {
				if l.summary && depth == 0 && b.Action == nil && summaryStatsRow(r) {
					l.summaryRow(r)
					continue
				}
				key := r.Key
				if keys != nil && !keys[key] {
					key = ""
				}
				l.row(r, depth, id+"/"+displayKey(j, key))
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
			l.leaf(start, id, b.Action)
		default:
			continue
		}
		if b.Omitted > 0 {
			l.add(depth, false, muted(fmt.Sprintf(tr(l.theme, "… %d more", "… 还有 %d 项"), b.Omitted)))
		}
	}
}

// A marker is presentation, not a checkbox or an action. Never reinterpret
// individual rows of a mixed list, even if one marker happens to match.
func readOnlyChecklist(b view.DisplayBlock) (int, bool) {
	if b.Kind != "list" || len(b.Rows) == 0 || b.Action != nil {
		return 0, false
	}
	done := 0
	for _, r := range b.Rows {
		if r.Checked != nil || r.Action != nil || len(r.Actions) != 0 || r.Open != nil ||
			r.Collapsed || len(r.Blocks) != 0 || r.Timer != nil || len(r.Meta)+len(r.Hint) != 0 ||
			len(r.Marker) == 0 || strings.TrimSpace(spanText(r.Spans)) == "" {
			return 0, false
		}
		switch spanText(r.Marker) {
		case "✓":
			done++
		case "☐", "[loading]":
		default:
			return 0, false
		}
	}
	return done, true
}

func (l *displayLayout) checklist(rows []view.DisplayRow, depth int) {
	start := len(l.Lines)
	indent := l.indent(depth)
	width := l.width - len(indent)
	for _, r := range rows {
		marker := spanText(r.Marker)
		checked := marker == "✓"
		mark := taskMark(checked, l.theme)
		if marker == "[loading]" {
			mark = paint(loadingGlyph, l.theme.Accent)
		}
		if width <= 2 {
			l.Lines = append(l.Lines, indent+fit(mark, width))
			continue
		}
		style := pluginStyle{theme: l.theme, checked: checked, summary: l.summary}
		for _, line := range taskTextRows(r, mark+" ", width, style, false) {
			l.Lines = append(l.Lines, indent+line)
		}
	}
	l.mark(start)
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
	if spanText(marker) == "[loading]" {
		return []view.PluginSpan{accent(loadingGlyph)}
	}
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
	return DisplayFoldHeaderAt(row, th, width, folds, id, time.Now())
}

// DisplayFoldHeaderAt lets a plugin browser share its daemon clock with the preview.
func DisplayFoldHeaderAt(row view.DisplayRow, th config.Theme, width int, folds map[string]bool, id string, now time.Time) DisplayPage {
	l := displayLayout{theme: th, width: width, second: now.Unix(), folds: folds}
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
		indent := l.indent(depth)
		width := l.width - len(indent)
		title := paint(prefix, l.theme.Muted) + l.inlineLine(spans[1:])
		if hint := l.inlineLine(row.Hint); hint != "" && ansi.StringWidth(title)+2 < width {
			title += "  " + hint
		}
		l.Lines = append(l.Lines, indent+fit(title, width))
	}
	l.markLive(row.Timer, start)
	if id != "" {
		l.foldTarget(id, start, expanded)
	}
}

// Track the header only, not the body of an expanded row. Its timer
// may wrap below the title and remain visible after scrolling.
func (l *displayLayout) markLive(t *view.DisplayTimer, start int) {
	if l.state != nil && liveTimer(t) {
		for i := start; i < len(l.Lines); i++ {
			l.LiveRows = append(l.LiveRows, i)
		}
	}
}

func (l *displayLayout) row(row view.DisplayRow, depth int, id string) {
	if l.state != nil && (!row.Collapsed || len(row.Blocks) == 0) && (row.Checked != nil || row.Action != nil) {
		l.actionRow(row, depth, id)
		return
	}
	if row.Collapsed {
		// The title discloses the body. A published checkbox belongs to
		// the separate primary button, never to the disclosure target.
		primary := l.state != nil && validAction(row.Action)
		if row.Checked != nil && !primary {
			row.Spans = append([]view.PluginSpan{muted(Variant(*row.Checked, "✓ ", "☐ "))}, row.Spans...)
		}
		l.foldHeader(row, depth, Variant(len(row.Blocks) != 0, id, ""))
		if l.state != nil {
			if primary {
				l.button(depth+1, id, row.Action, "", row.Checked)
			}
			l.secondary(row, depth, id)
		}
		if len(row.Blocks) != 0 && l.folds[id] {
			l.blocks(row.Blocks, depth+1, id)
		}
		return
	}
	parent := l.task
	if row.Action != nil {
		l.task = l.toolTarget(id, row.Key, row.Action)
	}
	open := row.Action != nil && l.task != nil
	// Prepare the same parts for compact and wrapped rows without modifying
	// the published slices. Only marker/hint rows opt into the new spacing.
	rich := len(row.Marker)+len(row.Hint) > 0
	row.Marker = rowMarker(row.Marker, open)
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
		start := len(l.Lines)
		l.add(depth, false, spans...)
		l.markLive(row.Timer, start)
		if l.state != nil {
			l.secondary(row, depth, id)
		}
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

func summaryStatsRow(r view.DisplayRow) bool {
	return len(r.Marker) > 0 && len(r.Spans) > 0 && (len(r.Meta) > 0 || r.Timer != nil) &&
		len(r.Hint) == 0 && len(r.Blocks) == 0 && !r.Collapsed && r.Checked == nil &&
		r.Action == nil && len(r.Actions) == 0 && r.Open == nil
}

func (l *displayLayout) summaryRow(row view.DisplayRow) {
	marker := l.inlineLine(rowMarker(row.Marker, false))
	indent := ansi.StringWidth(marker) + 1
	title := fitTidy(l.inlineLine(row.Spans), l.width-indent)
	head := fit(marker, l.width)
	if title != "" {
		head += " " + title
	}
	l.Lines = append(l.Lines, head)

	meta := slices.Clone(row.Meta)
	for i := range meta {
		meta[i].Tone = cmp.Or(meta[i].Tone, "dim")
	}
	// Align metadata with the title, but keep the clock even if it must stand alone.
	elapsed := l.timer(row.Timer)
	if len(elapsed) > l.width {
		elapsed = ""
	}
	available := l.width - indent
	if elapsed != "" {
		available -= len(elapsed) + 1
	}
	left := fitTidy(l.inlineLine(meta), available)
	if left != "" {
		left = strings.Repeat(" ", indent) + left
	}
	if elapsed == "" {
		l.Lines = append(l.Lines, left)
		return
	}
	gap := strings.Repeat(" ", l.width-len(elapsed)-ansi.StringWidth(left))
	l.Lines = append(l.Lines, left+gap+paint(elapsed, visualDim(l.theme)))
	l.markLive(row.Timer, len(l.Lines)-1)
}

// Compact leaf tasks share a right edge. Keep the legacy half-row title
// budget; marker/hint rows reserve the status before spending space on hint.
func (l *displayLayout) compactRow(depth int, row view.DisplayRow, rich bool) {
	indent := l.indent(depth)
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

func (l *displayLayout) toolTarget(id, key string, a *view.DisplayAction) *Block {
	if !l.toolViews || l.parent == "" || strings.TrimSpace(key) == "" || a == nil || strings.TrimSpace(a.ID) == "" {
		return nil
	}
	return &Block{ID: id, Role: "toolView", InspectorParent: l.parent, InspectorTask: key, InspectorTarget: a.ID, Expanded: true}
}
