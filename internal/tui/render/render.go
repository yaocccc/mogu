// Package render contains pure, terminal-safe presentation of session records.
package render

import (
	"cmp"
	"fmt"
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
	ShowToolActivity bool // Open the latest group while the turn is active.
	activityGroup    string
	earlierTool      bool // Only the last call can use a card's default expansion.
	displaySecond    int64
	liveSecond       *int64 // Records a visible tool timer in the current document.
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
	ProseOffset                                     int // assistant text relative to Start, after any inline thinking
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

// At returns the zero value when optional layout data is absent.
func At[T any](values []T, i int) T {
	if i >= 0 && i < len(values) {
		return values[i]
	}
	var zero T
	return zero
}

func at[T any](values []T, i int) T { return At(values, i) }

// ScrollThumb places a scrollbar thumb of at least one row; size is zero when
// nothing overflows.
func ScrollThumb(total, visible, offset int) (start, size int) {
	if visible <= 0 || total <= visible {
		return 0, 0
	}
	size = max(1, visible*visible/total)
	start = min(max(0, offset), total-visible) * (visible - size) / (total - visible)
	return start, size
}

// Variant selects between two already computed values (e.g. a marker or
// color). Both arguments are evaluated, so keep queries and effects outside.
func Variant[T any](active bool, on, off T) T {
	if active {
		return on
	}
	return off
}

func colorRGBA(c string) [3]uint32 {
	r, g, b, _ := lipgloss.Color(c).RGBA()
	return [3]uint32{r, g, b}
}

func blendHex(a, b string, wa, wb uint32) string {
	ca, cb := colorRGBA(a), colorRGBA(b)
	total := wa + wb
	mix := func(x, y uint32) uint32 { return (wa*x + wb*y) / total >> 8 }
	return fmt.Sprintf("#%02x%02x%02x", mix(ca[0], cb[0]), mix(ca[1], cb[1]), mix(ca[2], cb[2]))
}

func foreground(color string) ansi.Style {
	if fg := lipgloss.Color(color); fg != (lipgloss.NoColor{}) {
		return ansi.Style{}.ForegroundColor(fg)
	}
	return nil
}

// Paint applies a foreground color using the fast ANSI path for single-line text.
func Paint(s, color string) string {
	if color == "" || s == "" {
		return s
	}
	return paint(s, color)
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

// Bold renders bold text with an optional foreground color.
func Bold(s, color string) string {
	if s == "" {
		return ""
	}
	if !strings.ContainsAny(s, "\t\n") {
		st := ansi.Style{}.Bold()
		if fg := lipgloss.Color(color); fg != (lipgloss.NoColor{}) {
			st = st.ForegroundColor(fg)
		}
		return st.Styled(s)
	}
	st := lipgloss.NewStyle().Bold(true)
	if color != "" {
		st = st.Foreground(lipgloss.Color(color))
	}
	return st.Render(s)
}

// OneLine strips unsafe escapes and collapses whitespace into single spaces.
func OneLine(s string) string {
	s = Clean(s)
	if !strings.ContainsFunc(s, unicode.IsSpace) {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}

func oneLine(s string) string        { return OneLine(s) }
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

func plainASCIIWidth(s string) (int, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return 0, false
		}
	}
	return len(s), true
}

func strippedWidth(s string) int {
	if w, ok := plainASCIIWidth(s); ok {
		return w
	}
	return ansi.StringWidth(s)
}

// measureRow returns the selectable content width (ignoring trailing ASCII
// spaces) and total terminal cell width. For plain or ASCII-only ANSI rows,
// ANSI codes cannot split grapheme clusters so one strip computes both.
func measureRow(row string) (spanWidth, totalCells int) {
	if row == "" {
		return 0, 0
	}
	hasANSI := strings.Contains(row, "\x1b")
	plain := row
	if hasANSI {
		plain = ansi.Strip(row)
	}
	trimmed := strings.TrimRight(plain, " ")
	if w, ok := plainASCIIWidth(plain); ok {
		return len(trimmed), w
	}
	spanWidth = ansi.StringWidth(trimmed)
	if !hasANSI {
		return spanWidth, spanWidth + (len(plain) - len(trimmed))
	}
	return spanWidth, ansi.StringWidth(row)
}

// compactRows trims section-owned rows in place and returns their widest content.
func compactRows(rows []string) int {
	width := 0
	for i, row := range rows {
		if row == "" {
			continue
		}
		hasANSI := strings.Contains(row, "\x1b")
		plain := row
		if hasANSI {
			plain = ansi.Strip(row)
		}
		visible := strings.TrimRight(plain, " \t")
		cells := strippedWidth(visible)
		if cells == 0 {
			rows[i] = ""
		} else if len(visible) < len(plain) {
			if !hasANSI {
				rows[i] = visible
			} else {
				rows[i] = ansi.Truncate(row, cells, "")
			}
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
	return framedContent(body, rowMetrics{}, title, width, kind, right, available, themes...)
}

func framedContent(body []string, measured rowMetrics, title string, width int, kind string, right bool, available int, themes ...config.Theme) ([]string, []ContentSpan) {
	width = max(4, width)
	title = fit(oneLine(title), width-6)
	out := make([]string, 1, len(body)+2)
	pads := make([]int, 1, len(body)+2)
	spans := make([]ContentSpan, 1, len(body)+2)
	align := 0
	if right {
		align = max(0, available-width)
	}
	left := 2 + align
	add := func(row string, s ContentSpan, cells int) {
		s.Start += left
		s.End += left
		spans = append(spans, s)
		out = append(out, row)
		pads = append(pads, max(1, width-3-cells))
	}
	for i, row := range body {
		if measured.cells != nil && measured.cells[i] <= width-4 && !strings.ContainsRune(row, '\n') {
			add(row, measured.spans[i], measured.cells[i])
			continue
		}
		// Preserve all rows even in very narrow frames.
		for _, part := range frameParts(row, width-4) {
			sw, cells := measureRow(part)
			add(part, ContentSpan{End: sw, Content: true}, cells)
		}
	}
	out = frames.OutlinePadded(kind, append(out, ""), append(pads, 0), align, width, true, title, themes...)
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
	tool := toolShortName(item.ToolName)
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
		}, nil)}
	})
	return doc
}

func contentSpan(row string, left int) ContentSpan {
	sw, _ := measureRow(row)
	return ContentSpan{Start: left, End: left + sw, Content: true}
}

// A section is a single message or one contiguous assistant/tool group.
// Its row offsets are local until assemble joins the transcript.
func renderSection(items []view.Item, theme config.Theme, opts Options, md markdownFunc, cache *turnCache) Document {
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
		rows, spans = doc.assistantSection(items, theme, opts, width, margin, md, &labels, cache)
	case it.Role == MarkdownRole:
		rendered := md(it.Text, width, theme, true).foldCode(it.ID, opts.Expanded)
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
		inner := userBodyWidth(bubbleWidth, theme)
		rendered := md(it.Text, inner, theme, true).foldCode(it.ID, opts.Expanded)
		body := rendered.rows
		if len(body) == 0 {
			return Document{}
		}
		doc.messageTargets = slices.Clone(rendered.targets)
		doc.decorateCode(body, rendered.labels, 0, 0, inner, "", true, theme)
		// Paint image references before framing, so they share the bubble's background.
		rows, doc.ImageLinks = imageRows(body, it.ID, len(it.Images), 0)
		row, cell := 0, margin
		if width >= 8 {
			title := Variant(minimalStyle(theme), "", " ") + tr(theme, "You", "你")
			rows, bubbleWidth = messageBubble(rows, title, bubbleWidth, theme)
			rows, spans = frameContent(rows, title, bubbleWidth, "user", true, width, theme)
			row, cell = 1, cell+spans[1].Start
		}
		doc.Blocks = append(doc.Blocks, Block{ID: it.ID, Role: it.Role, MessageIndex: it.MessageIndex, Start: 0, End: len(rows)})
		labels = rendered.appendLabels(labels, row)
		offsetMessageTargets(doc.messageTargets, row, cell)
		for i := range doc.ImageLinks {
			link := &doc.ImageLinks[i]
			link.Row += row
			link.Start += cell
			link.End += cell
		}
	case it.Role == "historyMarker":
		rows = []string{paint(fit(oneLine(it.Text), width), theme.Muted)}
		it.MessageIndex = 0
	case it.Role == "system" || it.Role == "compaction" || it.Role == "branch_summary":
		expanded := opts.Expanded[it.ID] // Summaries start folded, like the Web client.
		inner := Variant(width < 8, width, width-4)
		rows = systemHeading(it, inner, theme, expanded)
		if expanded && systemFoldable(it) {
			summary := md(systemSummary(it.Text), inner, theme, false).foldCode(it.ID, opts.Expanded)
			rows = append(rows, "")
			top := len(rows) + Variant(width >= 8, 1, 0)
			labels = summary.appendLabels(labels, top)
			doc.decorateCode(summary.rows, labels, top, margin, inner, "", true, theme)
			rows = append(rows, summary.rows...)
		}
		if width >= 8 {
			title := Variant(minimalStyle(theme), "", " ") + tr(theme, "system", "系统")
			body, bubbleWidth := compactBubble(rows, title, width)
			rows, spans = frameContent(body, title, bubbleWidth, "system", false, width, theme)
			offsetMessageTargets(doc.messageTargets, 0, spans[1].Start)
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
		end := label.end
		if label.foldID != "" {
			end--
			spans[end] = ContentSpan{}
		}
		// Keep the visual inset out of selections, preserving source indentation.
		for y := label.row + 1; y < end; y++ {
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

func appendWrapped(rows []string, text, color string, width int) []string {
	for _, part := range wrap(text, width) {
		rows = append(rows, paint(part, color))
	}
	return rows
}
