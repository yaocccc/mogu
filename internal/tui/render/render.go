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

	"charm.land/glamour/v2"
	gansi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

type Options struct {
	Tools            *ToolViews // Optional immutable presentation provider; nil uses native/generic views.
	ShowToolActivity bool       // Live-only recent-call card; never enabled for saved history alone.
	activityGroup    string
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
	messageTargets []messageTarget
	ActivityRows   []int // Heading rows animated by the UI without rebuilding the transcript.
	ImageLinks     []ImageLink
	DocumentRows
	Blocks       []Block
	MessageCount int
}

// Start is inclusive and End exclusive, in zero-based terminal lines of Text.
// Tool blocks inside an assistant bubble have their own non-overlapping ranges.
type Block = extensionapi.Block

// Clean removes all terminal commands and control characters from untrusted
// records before Markdown parsing. Renderer-generated SGR is never fed into it.
func Clean(s string) string {
	return strings.Map(cleanRune, ansi.Strip(s))
}

// cleanRune is Clean's per-rune policy; a negative result drops the rune.
func cleanRune(r rune) rune {
	if r == '\n' {
		return r
	}
	if r == '\t' {
		return ' '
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
		if strings.IndexFunc(html.UnescapeString(s[i:end]), func(r rune) bool { return r != '\t' && cleanRune(r) != r }) >= 0 {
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

func paint(s, color string) string {
	if color == "" {
		return s
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(s)
}
func oneLine(s string) string { return strings.Join(strings.Fields(Clean(s)), " ") }
func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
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

func newMarkdownRenderer(width int, theme config.Theme, preserveLines bool) (*glamour.TermRenderer, error) {
	style := styles.DarkStyleConfig
	zero := uint(0)
	style.Document.Margin = &zero
	style.Document.BlockPrefix, style.Document.BlockSuffix = "", ""
	style.Document.Color = &theme.Text
	style.CodeBlock.Margin = &zero
	style.CodeBlock.Theme = ""
	style.CodeBlock.Chroma = &gansi.Chroma{
		Text:          gansi.StylePrimitive{Color: &theme.Text},
		Comment:       gansi.StylePrimitive{Color: &theme.Muted},
		Keyword:       gansi.StylePrimitive{Color: &theme.Warning},
		NameFunction:  gansi.StylePrimitive{Color: &theme.Accent},
		LiteralString: gansi.StylePrimitive{Color: &theme.Success},
		LiteralNumber: gansi.StylePrimitive{Color: &theme.Accent},
	}
	style.Heading.Color, style.Link.Color, style.LinkText.Color = &theme.Accent, &theme.Muted, &theme.Accent
	style.H1.BackgroundColor, style.H1.Color = nil, &theme.Accent
	style.Code.BackgroundColor, style.Code.Color = nil, &theme.Accent
	opts := []glamour.TermRendererOption{glamour.WithStyles(style), glamour.WithWordWrap(max(1, width)), glamour.WithTableWrap(true)}
	if preserveLines {
		opts = append(opts, glamour.WithPreservedNewLines())
	}
	return glamour.NewTermRenderer(opts...)
}

type markdownRenderer struct {
	width         int
	theme         config.Theme
	term          *glamour.TermRenderer
	preserveLines bool
}

func markdown(text string, width int, theme config.Theme, preserveLines bool) []string {
	r := markdownRenderer{width: width, theme: theme, preserveLines: preserveLines}
	return r.render(text)
}

func (r *markdownRenderer) render(text string) []string {
	text = Clean(text)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if r.term == nil {
		r.term, _ = newMarkdownRenderer(r.width, r.theme, r.preserveLines)
		if r.term == nil {
			return visualWrap(text, r.width)
		}
	}
	rendered, err := r.term.Render(guardEntities(text))
	if err != nil {
		r.term = nil // Don't reuse partially rendered parser state.
		return visualWrap(text, r.width)
	}
	// A second, ANSI-aware hard wrap handles unbroken code, URLs, wide tables,
	// and graphemes that the Markdown renderer cannot soft-wrap.
	return visualWrap(cleanRendered(strings.Trim(rendered, "\n")), r.width)
}

// compactBubble removes only end-of-row layout padding (not leading/code
// indentation). ANSI-aware truncation retains generated colors and resets.
func compactBubble(body []string, title string, available int) ([]string, int) {
	return fitBubble(body, title, available, 6, 4)
}

// Width includes title and body padding. Both layouts can measure each
// line while trimming it, without scanning the formatted bubble again.
func fitBubble(body []string, title string, available, titlePad, bodyPad int) ([]string, int) {
	rows := make([]string, len(body))
	width := max(4, ansi.StringWidth(title)+titlePad)
	for i, row := range body {
		visible := strings.TrimRight(ansi.Strip(row), " \t")
		cells := ansi.StringWidth(visible)
		if cells > 0 {
			rows[i] = ansi.Truncate(row, cells, "")
		}
		width = max(width, cells+bodyPad)
	}
	return rows, min(available, width)
}

func frame(body []string, title string, width int, kind string, right bool, available int, themes ...config.Theme) []string {
	rows, _ := frameContent(body, title, width, kind, right, available, themes...)
	return rows
}

// A blank line in a frame is a selectable row, even when wrapping
// ordinary empty text would yield no lines.
func frameParts(row string, width int) []string {
	if row == "" {
		return []string{""}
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
	middle := strings.Repeat("─", width-2)
	if title != "" {
		middle = "─ " + title + " " + strings.Repeat("─", max(0, width-5-ansi.StringWidth(title)))
	}
	head := frames.Border(kind, "topLeft", "╭") + frames.Border(kind, "top", middle) + frames.Border(kind, "topRight", "╮")
	out := make([]string, 1, len(body)+2)
	out[0] = head
	spans := make([]ContentSpan, 1, len(body)+2)
	leftBorder, rightBorder := frames.Border(kind, "left", "│"), frames.Border(kind, "right", "│")
	left := 2
	if right {
		left += max(0, available-width)
	}
	for _, row := range body {
		// body already wrapped; preserve all rows rather than truncating content.
		for _, part := range frameParts(row, width-4) {
			spans = append(spans, contentSpan(part, left))
			out = append(out, leftBorder+" "+part+strings.Repeat(" ", max(0, width-4-ansi.StringWidth(part)))+" "+rightBorder)
		}
	}
	out = append(out, frames.Border(kind, "bottomLeft", "╰")+frames.Border(kind, "bottom", strings.Repeat("─", width-2))+frames.Border(kind, "bottomRight", "╯"))
	out = frames.Gradient(kind, out, width, themes...)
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
	if rows, _, ok := cardLayout(item, theme, opts, width); ok {
		return rows
	}
	if name := visualName(item.ToolName); name == "write" || name == "edit" {
		width = min(width, changeContentWidth+4) // Preserve the existing frame padding.
	}
	expanded := isExpanded(item.ID, opts)
	out := []string{toolCallHeader(item, expanded, theme, width)}
	if !expanded {
		return out
	}
	contentWidth := Variant(width >= 8, width-4, width)
	detail := toolDetailRows(item, theme, contentWidth, opts.Tools)
	if width >= 8 {
		name := cmp.Or(oneLine(item.ToolName), "tool")
		if visualName(item.ToolName) == "codemode" {
			// Its trusted styled title is built separately. Keep the border neutral
			// even on errors; the original error state still colors status/output.
			frameTheme, frameItem := theme, item
			frameTheme.Border = "#71899f"
			frameItem.Error = false
			detail = codemodeFrame(detail, frameItem, frameTheme, width)
		} else {
			cardWidth := width
			if tool := visualName(item.ToolName); tool == "read" || tool == "bash" || tool == "edit" || tool == "write" || extensionPolicy(tool, opts.Tools).Compact || genericTool(tool, opts.Tools) {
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
			for _, line := range strings.Split(rest, "\n") {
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

// Transcript displays every visible record. Adjacent assistant text and tools
// share one left-aligned bubble; user messages are right-aligned and narrower.
// Hidden thinking and collapsed tool output remain untouched in the input data.
func Transcript(items []view.Item, theme config.Theme, opts Options) Document {
	return transcript(items, theme, opts, markdown)
}

type markdownFunc func(string, int, config.Theme, bool) []string

func transcript(items []view.Item, theme config.Theme, opts Options, md markdownFunc) Document {
	if opts.Width <= 0 {
		return Document{}
	}
	items = visibleItems(items, &opts)
	doc, _ := assemble(items, opts.MessageCount, nil, func(chunk []view.Item, _ cachedSection) cachedSection {
		return cachedSection{doc: renderSection(chunk, theme, opts, md)}
	})
	return doc
}

func contentSpan(row string, left int) ContentSpan {
	return ContentSpan{Start: left, End: left + ansi.StringWidth(strings.TrimRight(ansi.Strip(row), " ")), Content: true}
}

// A section is a single message or one contiguous assistant/tool group.
// Its row offsets are local until assemble joins the transcript.
func renderSection(items []view.Item, theme config.Theme, opts Options, md markdownFunc) Document {
	// Thaw only on a cache miss and only on visibleItems' private slice.
	for i := range items {
		items[i] = items[i].MaterializeLayoutJSON()
	}
	it := items[0]
	width := messageArea(opts.Width, theme)
	margin := messageMargin(opts.Width, theme)
	owner := ""
	var doc Document
	var rows []string
	var spans []ContentSpan
	switch {
	case assistantItem(it):
		owner = "assistant"
		margin += assistantInset(width, theme)
		rows, spans = doc.assistantSection(items, theme, opts, width, margin, md)
	case it.Role == "user":
		owner = "user"
		bubbleWidth := userBubbleWidth(width)
		body, targets := messageRows(it.Text, md(it.Text, userBodyWidth(bubbleWidth, theme), theme, true))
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
		if width < 8 {
			rows = systemRows(it, width, theme)
		} else {
			title := Variant(minimalStyle(theme), "", " ") + tr(theme, "system", "系统")
			body, bubbleWidth := compactBubble(systemRows(it, width-4, theme), title, width)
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
	if owner != "assistant" {
		doc.Blocks = []Block{{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, End: len(rows)}}
	}
	// Unframed rows are selectable through their last visible cell.
	for _, row := range rows[len(spans):] {
		spans = append(spans, contentSpan(row, 0))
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

func (doc *Document) assistantSection(items []view.Item, theme config.Theme, opts Options, width, margin int, md markdownFunc) ([]string, []ContentSpan) {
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
			expanded, activity := isExpanded(id, opts), id == opts.activityGroup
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
			var rows []string
			var blocks []Block
			if expanded {
				rows, blocks = toolRun(run, theme, opts, inner, activity, true)
			} else if activity {
				rows, blocks = toolActivityLayout(run, theme, opts, inner)
			}
			doc.Blocks = appendBlocks(doc.Blocks, blocks, len(body)+top)
			for _, r := range rows {
				if slices.ContainsFunc(gutterPrefixes, func(p string) bool { return strings.HasPrefix(r, p) }) {
					gutterRows = append(gutterRows, len(body))
				}
				body = append(body, r)
			}
			afterTools = true
			continue
		}

		// Wrap before framing so link and block offsets cannot move.
		var rows []string
		thinking := Variant(it.Role == "thinking", it.Text, it.Thinking)
		if opts.ShowThinking && thinking != "" {
			rows = appendWrapped(rows, "thinking", theme.Thinking, inner)
			rows = appendWrapped(rows, Clean(thinking), theme.Thinking, inner)
		}
		if it.Role != "thinking" {
			if len(rows) > 0 && it.Text != "" {
				rows = append(rows, "")
			}
			lines, links := messageRows(it.Text, md(it.Text, inner, theme, false))
			offset := top + len(body) + len(rows) + Variant(afterTools, 1, 0)
			doc.messageTargets = appendMessageTargets(doc.messageTargets, links, offset, cell)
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
		doc.Blocks = append(doc.Blocks, Block{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, Start: start, End: len(body) + top})
	}
	if activityRow >= 0 {
		doc.ActivityRows = []int{activityRow}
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
		var bubbleWidth int
		body, bubbleWidth = compactBubble(body, title, width)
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
