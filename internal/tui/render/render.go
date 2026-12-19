// Package render contains pure, terminal-safe presentation of session records.
package render

import (
	"cmp"
	"html"
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

type Options struct {
	ToolViews        bool
	ProjectMessages  bool // Render child recording message details in their own bubbles.
	ShowToolActivity bool // Open the latest group while the turn is active.
	activityGroup    string
	earlierTool      bool // Only the last call can use a card's default expansion.
	displaySecond    int64
	loading          loadingLayout
	Width            int
	MessageCount     int
	// AssistantTitle is the current model's display name (or ID).
	AssistantTitle            string
	AssistantStats            map[string]string // Frozen working metrics keyed by a block in the bubble.
	ExpandTools, ShowThinking bool
	// An explicit entry overrides ExpandTools, permitting individual collapse.
	Expanded map[string]bool
}

// ContentSpan identifies selectable content cells on a rendered line. A false
// Content marks frame decoration; an empty true span preserves a blank body row.
type ContentSpan struct {
	Start, End int
	Content    bool
}

type Document struct {
	LiveSecond     int64 // Unix second of live tool timers in this layout, or zero.
	messageTargets []messageTarget
	loadingRows    []int // Sorted first lines of declared loading markers.
	ActivityRows   []int // Heading rows animated by the UI without rebuilding the transcript.
	ImageLinks     []ImageLink
	DocumentRows
	Blocks       []Block
	MessageCount int
}

// Start is inclusive and End exclusive, in zero-based terminal lines of Text.
// Tool blocks inside an assistant bubble have their own non-overlapping ranges.
type Block struct {
	ID, Role                                        string
	InspectorParent, InspectorTask, InspectorTarget string
	MessageIndex                                    int
	Start, End                                      int
	Foldable, Expanded                              bool
	InspectHeader                                   bool // No separate source row for the root inspector button.
}

// Clean removes all terminal commands and control characters from untrusted
// records before Markdown parsing. Renderer-generated SGR is never fed into it.
func Clean(s string) string {
	return strings.Map(cleanRune, stripCommands(s))
}

// A valid UTF-8 string without ESC has no byte-oriented ANSI sequences.
// Controls encoded as Unicode still pass through cleanRune.
func stripCommands(s string) string {
	if strings.ContainsRune(s, '\x1b') || !utf8.ValidString(s) {
		return ansi.Strip(s)
	}
	return s
}

// cleanRune is Clean's per-rune policy; a negative result drops the rune.
func cleanRune(r rune) rune {
	if r == '\t' {
		return ' '
	}
	return sourceRune(r)
}

// Markdown and code expand tabs after determining indentation.
func sourceRune(r rune) rune {
	if r == '\n' || r == '\t' {
		return r
	}
	if unicode.IsControl(r) || r == '\u202e' || r == '\u202d' || (r >= '\u2066' && r <= '\u2069') {
		return -1
	}
	return r
}

// entityMark stands in for the '&' of a character reference that decodes to
// a control. The Markdown renderer unescapes entities after Clean has run, so
// such a reference must stay literal; cleanRendered restores the '&'. A
// noncharacter cannot collide with legitimate text.
const entityMark = '\ufdd0'

func guardEntities(s string) string {
	if !strings.ContainsRune(s, '&') && !strings.ContainsRune(s, entityMark) {
		return s
	}
	s = strings.ReplaceAll(s, string(entityMark), "")
	var out strings.Builder
	for {
		i := strings.IndexByte(s, '&')
		if i < 0 {
			break
		}
		// A superset of what html.UnescapeString consumes for one reference.
		end := i + 1
		for end < len(s) && (s[end] == '#' || s[end] >= '0' && s[end] <= '9' || s[end]|0x20 >= 'a' && s[end]|0x20 <= 'z') {
			end++
		}
		if end < len(s) && s[end] == ';' {
			end++
		}
		out.WriteString(s[:i])
		if strings.IndexFunc(html.UnescapeString(s[i:end]), func(r rune) bool { return sourceRune(r) != r }) >= 0 {
			out.WriteRune(entityMark)
		} else {
			out.WriteByte('&')
		}
		s = s[i+1:]
	}
	out.WriteString(s)
	return out.String()
}

// cleanRendered applies Clean's policy to Markdown output, where decoded
// entities may have reintroduced controls. Only the renderer's own SGR and
// OSC 8 sequences keep their ESC; anything else becomes inert text.
func cleanRendered(s string) string {
	var out strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if s[i] == '\n' || s[i] >= ' ' && s[i] < 0x7f {
			i++
			continue
		}
		if s[i] == '\x1b' {
			if n := rendererSequence(s[i:]); n > 0 {
				if strings.ContainsRune(s[i:i+n], entityMark) { // link destination
					out.WriteString(s[last:i])
					out.WriteString(strings.ReplaceAll(s[i:i+n], string(entityMark), "&"))
					last = i + n
				}
				i += n
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		keep := cleanRune(r)
		if r == entityMark {
			keep = '&'
		}
		if keep != r || (r == utf8.RuneError && n == 1) {
			out.WriteString(s[last:i])
			if keep >= 0 {
				out.WriteRune(keep)
			}
			last = i + n
		}
		i += n
	}
	if last == 0 {
		return s
	}
	out.WriteString(s[last:])
	return out.String()
}

// rendererSequence returns the length of a leading SGR or OSC 8 sequence.
func rendererSequence(s string) int {
	if strings.HasPrefix(s, "\x1b[") {
		i := 2
		for i < len(s) && s[i] >= '0' && s[i] <= ';' {
			i++
		}
		if i < len(s) && s[i] == 'm' {
			return i + 1
		}
	} else if rest, ok := strings.CutPrefix(s, "\x1b]8;"); ok {
		end := strings.IndexAny(rest, "\a\x1b\n")
		if end < 0 || strings.IndexFunc(rest[:end], func(r rune) bool { return cleanRune(r) != r }) >= 0 {
			return 0
		}
		if rest[end] == '\a' {
			return 4 + end + 1
		}
		if strings.HasPrefix(rest[end:], "\x1b\\") {
			return 4 + end + 2
		}
	}
	return 0
}

// sequences keeps ANSI control sequences and grapheme clusters intact.
// Each yielded string carries its terminal cell width (zero for escapes).
func sequences(row string) iter.Seq2[string, int] {
	return func(yield func(string, int) bool) {
		var state byte
		for len(row) > 0 {
			// DecodeSequence treats printable ASCII as a complete cell,
			// even if a variation selector or combining mark follows.
			if state == 0 && len(row) > 1 && row[0] >= ' ' && row[0] < 0x7f && row[1] >= utf8.RuneSelf {
				part, cells := ansi.FirstGraphemeCluster(row, ansi.GraphemeWidth)
				if !yield(part, cells) {
					return
				}
				row = row[len(part):]
				continue
			}
			s, cells, n, next := ansi.DecodeSequence(row, state, nil)
			if !yield(s, cells) {
				return
			}
			row, state = row[n:], next
		}
	}
}

// at returns the zero value when optional layout data is absent.
func at[T any](values []T, i int) T {
	if i >= 0 && i < len(values) {
		return values[i]
	}
	var zero T
	return zero
}

// Variant selects between two already computed values (e.g. a marker or
// color). Both arguments are evaluated, so keep queries and effects outside.
func Variant[T any](active bool, on, off T) T {
	if active {
		return on
	}
	return off
}

func foreground(color string) ansi.Style {
	if fg := lipgloss.Color(color); fg != (lipgloss.NoColor{}) {
		return ansi.Style{}.ForegroundColor(fg)
	}
	return nil
}

func paint(s, color string) string {
	if color == "" {
		return s
	}
	// Only tabs and multiline text need Lip Gloss expansion and alignment.
	if !strings.ContainsAny(s, "\t\n") {
		return foreground(color).Styled(s)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(s)
}
func oneLine(s string) string {
	s = Clean(s)
	if !strings.ContainsFunc(s, unicode.IsSpace) {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}
func fit(s string, width int) string { return Truncate(s, width, "…") }

// Truncate clips a sanitized row without splitting grapheme clusters, including
// keycaps starting with ASCII. Preserve style resets after the clipped text.
func Truncate(s string, width int, tail string) string {
	if width <= 0 {
		return ""
	}
	if len(s) <= width {
		return s
	}
	tailWidth := ansi.StringWidth(tail)
	end, used, cut := 0, 0, 0
	for part, cells := range sequences(s) {
		end += len(part)
		used += cells
		if used <= width-tailWidth {
			cut = end
		}
		if used > width {
			if tailWidth > width {
				return ""
			}
			if !strings.Contains(s[cut:], "\x1b") {
				return s[:cut] + tail
			}
			var out strings.Builder
			out.WriteString(s[:cut])
			out.WriteString(tail)
			for seq := range sequences(s[cut:]) {
				if seq[0] == '\x1b' {
					out.WriteString(seq)
				}
			}
			return out.String()
		}
	}
	return s
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
func wrap(s string, width int) []string {
	// Byte length is an upper bound on cell width, even with escapes and
	// wide graphemes. Already-short rows need only split at existing newlines.
	if len(s) <= width {
		return lines(s)
	}
	return lines(ansi.Hardwrap(s, max(1, width), true))
}

// compactBubble removes only end-of-row layout padding (not leading/code
// indentation). ANSI-aware truncation retains generated colors and resets.
func compactBubble(body []string, title string, available int) ([]string, int) {
	return fitBubble(body, title, available, 6, 4)
}

// Width includes title and body padding. Both layouts can measure each
// line while trimming it, without scanning the formatted bubble again.
func fitBubble(body []string, title string, available, titlePad, bodyPad int) ([]string, int) {
	rows := append([]string{}, body...)
	width := max(4, ansi.StringWidth(title)+titlePad, compactRows(rows)+bodyPad)
	return rows, min(available, width)
}

// compactRows trims section-owned rows in place and returns their widest content.
func compactRows(rows []string) int {
	width := 0
	for i, row := range rows {
		plain := ansi.Strip(row)
		visible := strings.TrimRight(plain, " \t")
		cells := ansi.StringWidth(visible)
		if cells == 0 {
			rows[i] = ""
		} else if len(visible) < len(plain) {
			rows[i] = ansi.Truncate(row, cells, "")
		}
		width = max(width, cells)
	}
	return width
}

func frame(body []string, title string, width int, kind string, right bool, available int, themes ...config.Theme) []string {
	rows, _ := frameContent(body, title, width, kind, right, available, themes...)
	return rows
}

// A blank line in a frame is a selectable row, even when wrapping
// ordinary empty text would yield no lines.
func frameParts(row string, width int) []string {
	if !strings.ContainsRune(row, '\n') && (len(row) <= width || ansi.StringWidth(row) <= width) {
		return []string{row}
	}
	return wrap(row, width)
}

func frameContent(body []string, title string, width int, kind string, right bool, available int, themes ...config.Theme) ([]string, []ContentSpan) {
	theme := at(themes, 0)
	if toolGutter(theme) && kind != "user" && kind != "assistant" && kind != "system" {
		return gutterFrame(body, width, theme)
	}
	if minimalStyle(theme) {
		if kind == "tool" {
			title = "" // The tool call row above already names it.
		}
		return minimalFrame(body, title, width, kind, right, available, theme)
	}
	width = max(4, width)
	title = fit(oneLine(title), width-6)
	out := make([]string, 1, len(body)+2)
	spans := make([]ContentSpan, 1, len(body)+2)
	left := 2
	if right {
		left += max(0, available-width)
	}
	for _, row := range body {
		// body already wrapped; preserve all rows rather than truncating content.
		for _, part := range frameParts(row, width-4) {
			spans = append(spans, contentSpan(part, left))
			inside := " " + part + strings.Repeat(" ", max(1, width-3-ansi.StringWidth(part)))
			out = append(out, inside)
		}
	}
	out = frames.Outline(kind, append(out, ""), width, true, title, themes...)
	if right {
		for i := range out {
			out[i] = strings.Repeat(" ", max(0, available-width)) + out[i]
		}
	}
	spans = append(spans, ContentSpan{})
	return out, spans
}

func isExpanded(id string, opts Options) bool {
	if value, exists := opts.Expanded[id]; exists {
		return value
	}
	return opts.ExpandTools
}

func toolBody(item view.Item, theme config.Theme, opts Options, width int) []string {
	tool := visualName(item.ToolName)
	if !item.ToolSummary && changeTool(tool) {
		width = min(width, changeContentWidth+4) // Preserve the existing frame padding.
	}
	expanded := isExpanded(item.ID, opts)
	out := []string{toolCallHeader(item, expanded, theme, width)}
	if !expanded {
		return out
	}
	if item.ToolSummary {
		if preview := oneLine(item.Text); preview != "" {
			out = append(out, paint(fit("  "+preview, width), theme.Muted))
		}
		return out
	}
	detail := toolDetailRows(item, theme, Variant(width >= 8, width-4, width))
	if width >= 8 {
		if tool == "codemode" {
			// Its trusted styled title is built separately. Keep the border neutral
			// even on errors; the original error state still colors status/output.
			theme.Border, item.Error = "#71899f", false
			detail = codemodeFrame(detail, item, theme, width)
		} else {
			name := cmp.Or(oneLine(item.ToolName), "tool")
			cardWidth := width
			if tool != "shell" && tool != "powershell" {
				detail, cardWidth = compactBubble(detail, name, width)
			}
			detail = frame(detail, name, cardWidth, "tool", false, width, theme)
		}
	}
	return append(out, detail...)
}

func systemSynopsis(text string, theme config.Theme) string {
	text = Clean(text)
	for _, prefix := range []string{"Context compacted — earlier messages retained", "Branch summary"} {
		if strings.HasPrefix(text, prefix) {
			// The prefixes are Pi's data; only the label is UI copy.
			label := Variant(strings.HasPrefix(prefix, "Context"), tr(theme, "Context compacted", "上下文已压缩"), tr(theme, "Branch summary", "分支摘要"))
			rest := strings.TrimSpace(strings.TrimPrefix(text, prefix))
			// Skip Markdown-only headings rather than spend the row on 'Summary'.
			for line := range strings.SplitSeq(rest, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "#") || line == "" {
					continue
				}
				return label + " · " + oneLine(line)
			}
			return label
		}
	}
	return oneLine(text)
}

func userBubbleWidth(width int) int {
	return Variant(width >= 20, width*4/5, width)
}

// MarkdownRole displays a standalone Markdown section without a chat bubble.
const MarkdownRole = "markdown"

// Transcript displays every visible record. Adjacent assistant text and tools
// share one left-aligned bubble; user messages are right-aligned and narrower.
// Hidden thinking and collapsed tool output remain untouched in the input data.
func Transcript(items []view.Item, theme config.Theme, opts Options) Document {
	return transcript(items, theme, opts, markdown)
}

type markdownFunc func(string, int, config.Theme, bool) markdownBody

func transcript(items []view.Item, theme config.Theme, opts Options, md markdownFunc) Document {
	if opts.Width <= 0 {
		return Document{}
	}
	items = visibleItems(items, &opts)
	doc, _ := assemble(items, opts.MessageCount, nil, func(chunk []view.Item, _ cachedSection) cachedSection {
		return cachedSection{doc: renderSection(chunk, theme, opts, func(source string, width int, theme config.Theme, keep bool) markdownBody {
			return md(source, width, theme, keep).withTargets(source, !keep)
		})}
	})
	return doc
}

func contentSpan(row string, left int) ContentSpan {
	return ContentSpan{Start: left, End: left + ansi.StringWidth(strings.TrimRight(ansi.Strip(row), " ")), Content: true}
}

func (opts Options) messageBody(it view.Item, width int, theme config.Theme, md markdownFunc) (markdownBody, DisplayPage) {
	if opts.ProjectMessages && HasMessageDetail(it) {
		page := DisplayMessage(it, theme, width, opts.Expanded, "message:"+it.ID)
		return markdownBody{rows: page.Lines}, page
	}
	return md(it.Text, width, theme, it.Role == "user"), DisplayPage{}
}

func (doc *Document) messageBlock(it view.Item, start, end int, page DisplayPage, offset int) {
	doc.Blocks = append(doc.Blocks, Block{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, Start: start, End: end})
	doc.Blocks = appendBlocks(doc.Blocks, page.Targets, offset)
	doc.LiveSecond = max(doc.LiveSecond, page.LiveSecond)
}

// A section is a single message or one contiguous assistant/tool group.
// Its row offsets are local until assemble joins the transcript.
func renderSection(items []view.Item, theme config.Theme, opts Options, md markdownFunc) Document {
	it := items[0]
	width := messageArea(opts.Width, theme)
	margin := messageMargin(opts.Width, theme)
	owner := ""
	var doc Document
	var rows []string
	var spans []ContentSpan
	var labels []codeLabel
	switch {
	case assistantRole(it.Role):
		owner = "assistant"
		margin += assistantInset(width, theme)
		rows, spans = doc.assistantSection(items, theme, opts, width, margin, md, &labels)
	case it.Role == MarkdownRole:
		rendered := md(it.Text, width, theme, true)
		rows = rendered.rows
		labels = rendered.appendLabels(labels, 0)
		doc.messageTargets = appendMessageTargets(nil, rendered.targets, 0, margin)
		if len(labels) > 0 {
			rows = slices.Clone(rows)
			doc.decorateCode(rows, labels, 0, margin, width, surfaceSGR(surfaceColor("code", theme)), false, theme)
		}
	case it.Role == "user":
		owner = "user"
		bubbleWidth := userBubbleWidth(width)
		rendered, page := opts.messageBody(it, userBodyWidth(bubbleWidth, theme), theme, md)
		body, targets := rendered.rows, rendered.targets
		if len(body) == 0 {
			return Document{}
		}
		// Paint image references before framing, so they share the bubble's background.
		rows, doc.ImageLinks = imageRows(body, it.ID, len(it.Images), 0)
		row, cell := 0, margin
		if width >= 8 {
			title := Variant(minimalStyle(theme), "", " ") + tr(theme, "You", "你")
			rows, bubbleWidth = messageBubble(rows, title, bubbleWidth, theme)
			rows, spans = frameContent(rows, title, bubbleWidth, "user", true, width, theme)
			row, cell = 1, cell+spans[1].Start
		}
		doc.messageBlock(it, 0, len(rows), page, row)
		labels = rendered.appendLabels(labels, row)
		doc.messageTargets = appendMessageTargets(nil, targets, row, cell)
		for i := range doc.ImageLinks {
			link := &doc.ImageLinks[i]
			link.Row += row
			link.Start += cell
			link.End += cell
		}
	case it.Role == "historyMarker":
		rows = []string{paint(ansi.Truncate(oneLine(it.Text), width, "…"), theme.Muted)}
		it.MessageIndex = 0
	case it.Role == "system" || it.Role == "compaction" || it.Role == "branch_summary":
		expanded := opts.Expanded[it.ID] // Summaries start folded, like the Web client.
		inner := Variant(width < 8, width, width-4)
		rows = systemHeading(it, inner, theme, expanded)
		if expanded && systemFoldable(it) {
			summary := md(systemSummary(it.Text), inner, theme, false)
			rows = append(rows, "")
			labels = summary.appendLabels(labels, len(rows)+Variant(width >= 8, 1, 0))
			rows = append(rows, summary.rows...)
		}
		if width >= 8 {
			title := Variant(minimalStyle(theme), "", " ") + tr(theme, "system", "系统")
			body, bubbleWidth := compactBubble(rows, title, width)
			rows, spans = frameContent(body, title, bubbleWidth, "system", false, width, theme)
		}
	default:
		title := cmp.Or(oneLine(it.Role), tr(theme, "notice", "通知"))
		heading := Variant(minimalStyle(theme), title, "─ "+title+" ─")
		rows = wrap(paint(heading, theme.Muted), width)
		if minimalStyle(theme) { // The role heading is not copied.
			spans = make([]ContentSpan, len(rows))
		}
		rows = append(rows, wrap(Clean(it.Text), width)...)
	}
	if len(rows) == 0 {
		return Document{}
	}
	if owner == "" {
		doc.Blocks = []Block{{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, End: len(rows)}}
		if (it.Role == "system" || it.Role == "compaction" || it.Role == "branch_summary") && systemFoldable(it) {
			doc.Blocks[0].Foldable, doc.Blocks[0].Expanded = true, opts.Expanded[it.ID]
		}
	}
	// Unframed rows are selectable through their last visible cell.
	for _, row := range rows[len(spans):] {
		spans = append(spans, contentSpan(row, 0))
	}
	for _, label := range labels {
		spans[label.row] = ContentSpan{}
		// Keep the visual inset out of selections, preserving source indentation.
		for y := label.row + 1; y < label.end; y++ {
			spans[y].Start = min(spans[y].Start+1, spans[y].End)
		}
	}
	rows = withMargins(rows, owner, opts.Width, theme)
	if margin > 0 {
		for i := range spans {
			spans[i].Start += margin
			spans[i].End += margin
		}
	}
	// Each section owns its gap. A gap is layout, never selection content.
	if minimalStyle(theme) && rows[len(rows)-1] != "" {
		rows = append(rows, "")
		spans = append(spans, ContentSpan{})
	}
	doc.DocumentRows = RowsWithSpans(rows, spans)
	return doc
}

func (doc *Document) assistantSection(items []view.Item, theme config.Theme, opts Options, width, margin int, md markdownFunc, labels *[]codeLabel) ([]string, []ContentSpan) {
	inner := assistantInner(width, theme)
	toolIndent := min(2, max(0, inner-1))
	var body []string
	var gutterRows []int
	var gutterPrefixes []string
	if toolGutter(theme) && inner-toolIndent >= 8 {
		indent := strings.Repeat(" ", toolIndent)
		gutterPrefixes = []string{indent + toolGutterMarker(theme, false), indent + toolGutterMarker(theme, true)}
	}
	// Both the framed and minimal assistant layouts add one title row.
	framed := minimalStyle(theme) || width >= 8
	top := Variant(framed, 1, 0)
	cell := margin
	if !minimalStyle(theme) && framed {
		cell += 2
	}
	activityRow := -1
	measured, bubbleWidth := 0, 0
	afterTools := false
	for i := 0; i < len(items); {
		it := items[i]
		i++
		if IsTool(it.Role) {
			start := i - 1
			for i < len(items) && IsTool(items[i].Role) {
				i++
			}
			run := items[start:i]
			id := "tool-group:" + it.ID
			activity := id == opts.activityGroup
			expanded, set := opts.Expanded[id]
			if !set {
				expanded = activity || opts.ExpandTools
			}
			if len(body) > 0 && strings.TrimSpace(ansi.Strip(body[len(body)-1])) != "" {
				body = append(body, "")
			}
			row := len(body) + top
			body = append(body, toolGroupHeader(run, expanded, theme, inner, activity))
			index := 0
			if !expanded {
				for _, child := range run {
					index = max(index, child.MessageIndex)
				}
			}
			doc.Blocks = append(doc.Blocks, Block{ID: id, Role: "toolGroup", MessageIndex: index, Start: row, End: row + 1, Foldable: true, Expanded: expanded})
			if activity {
				activityRow = row
			}
			afterTools = true
			if !expanded {
				continue
			}
			opts.loading = loadingLayout{doc: doc, offset: len(body) + top}
			rows, blocks := toolRun(run, theme, opts, inner, activity)
			doc.Blocks = appendBlocks(doc.Blocks, blocks, len(body)+top)
			for _, r := range rows {
				if slices.ContainsFunc(gutterPrefixes, func(p string) bool { return strings.HasPrefix(r, p) }) {
					gutterRows = append(gutterRows, len(body))
				}
				body = append(body, r)
			}
			continue
		}

		// Wrap before framing so link and block offsets cannot move.
		var rows []string
		thinking := Variant(it.Role == "thinking", it.Text, it.Thinking)
		if opts.ShowThinking && thinking != "" {
			rows = appendWrapped(rows, "thinking", theme.Thinking, inner)
			rows = appendWrapped(rows, Clean(thinking), theme.Thinking, inner)
		}
		var page DisplayPage
		var offset int
		if it.Role != "thinking" {
			if len(rows) > 0 && it.Text != "" {
				rows = append(rows, "")
			}
			var rendered markdownBody
			rendered, page = opts.messageBody(it, inner, theme, md)
			lines, links := rendered.rows, rendered.targets
			offset = top + len(body) + len(rows) + Variant(afterTools, 1, 0)
			*labels = rendered.appendLabels(*labels, offset)
			doc.messageTargets = appendMessageTargets(doc.messageTargets, links, offset, cell)
			if rendered.compactWidth != 0 {
				// Measure only the uncached gap (tools, thinking and the
				// preceding message's last row) before this prepared prefix.
				gap := max(compactRows(body[measured:]), compactRows(rows))
				bubbleWidth = max(bubbleWidth, gap+4, rendered.compactWidth)
				measured = offset - top + len(lines) - 1
			}
			rows = append(rows, lines...)
		}
		if it.Error {
			rows = appendWrapped(rows, tr(theme, "Response ended with an error", "回复因错误结束"), theme.Error, inner)
		}
		if len(rows) == 0 {
			continue
		}
		if afterTools {
			body = append(body, "")
		}
		afterTools = false
		start := len(body) + top
		body = append(body, rows...)
		doc.messageBlock(it, start, len(body)+top, page, offset)
	}
	if activityRow >= 0 {
		doc.ActivityRows = []int{activityRow}
	}
	if !framed || minimalStyle(theme) {
		doc.decorateCode(body, *labels, top, cell, inner, cardBackground(theme), true, theme)
	}
	if !framed || len(body) == 0 {
		return body, nil
	}
	stats := ""
	for _, it := range slices.Backward(items) {
		if stats = oneLine(opts.AssistantStats[it.ID]); stats != "" {
			break
		}
	}
	title := cmp.Or(oneLine(opts.AssistantTitle), tr(theme, "Assistant", "助手"))
	var spans []ContentSpan
	if minimalStyle(theme) {
		body, spans = assistantMinimal(body, title, stats, inner, theme)
	} else {
		title = "󰧑 " + title
		if stats != "" {
			title += " · " + stats
		}
		bubbleWidth = min(width, max(bubbleWidth, ansi.StringWidth(title)+6, compactRows(body[measured:])+4))
		for _, label := range *labels {
			codeWidth := snugCodeWidth(body[label.row-top:label.end-top], ansi.StringWidth(copyButton(theme)))
			bubbleWidth = max(bubbleWidth, min(width, codeWidth+4))
		}
		doc.decorateCode(body, *labels, top, cell, bubbleWidth-4, cardBackground(theme), true, theme)
		body, spans = frameContent(body, title, bubbleWidth, "assistant", false, width, theme)
	}
	skipToolGutters(spans, gutterRows, toolIndent)
	return body, spans
}

func appendWrapped(rows []string, text, color string, width int) []string {
	for _, part := range wrap(text, width) {
		rows = append(rows, paint(part, color))
	}
	return rows
}
