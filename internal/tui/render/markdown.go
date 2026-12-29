package render

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// Keep decoration offsets with the rendered rows, never inferred from user text.
type markdownBody struct {
	rows    []string
	labels  []codeLabel
	targets []messageTarget
}

// Target coordinates are relative to the Markdown body, so a changing
// assistant bubble can reuse them together with the rendered rows.
func (m markdownBody) withTargets(source string) markdownBody {
	m.rows, m.targets = messageRows(source, m.rows, m.labels)
	return m
}

type codeLabel struct {
	row, end int // header and exclusive end of the block
	code     string
	foldID   string
	hidden   int // wrapped rows omitted from the preview
}

const codePreviewRows = 18

func (l codeLabel) foldable() bool { return l.end-l.row-1 > codePreviewRows }

// foldCode collapses long code blocks to a preview window.
// Count visual rows so one very long wrapped line cannot fill the terminal.
func (m markdownBody) foldCode(id string, expanded map[string]bool) markdownBody {
	if !slices.ContainsFunc(m.labels, codeLabel.foldable) {
		return m
	}
	out := markdownBody{labels: slices.Clone(m.labels)}
	start := 0
	keep := func(end int) {
		shift := len(out.rows) - start
		out.rows = append(out.rows, m.rows[start:end]...)
		for len(m.targets) > 0 && m.targets[0].row < end {
			t := m.targets[0]
			m.targets = m.targets[1:]
			if t.row >= start {
				t.row += shift
				out.targets = append(out.targets, t)
			}
		}
	}
	for i, label := range m.labels {
		l := &out.labels[i]
		shift := len(out.rows) - start
		l.row += shift
		l.end += shift
		if !label.foldable() {
			continue
		}
		l.foldID = fmt.Sprintf("code:%s:%d", id, i)
		if !expanded[l.foldID] {
			l.hidden = label.end - label.row - 1 - codePreviewRows
		}
		keep(label.end - l.hidden)
		start = label.end
		// Reserve a control row outside the selectable code. Its width and
		// click bounds depend on the final size of the code surface.
		out.rows = append(out.rows, "")
		l.end = len(out.rows)
	}
	keep(len(m.rows))
	return out
}

func (m markdownBody) appendLabels(dst []codeLabel, offset int) []codeLabel {
	for _, label := range m.labels {
		label.row += offset
		label.end += offset
		dst = append(dst, label)
	}
	return dst
}

// Parse the full message once so references can resolve across code blocks.
// The parser shares its rules, not the per-document parse context.
var markdownParser = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList)).Parser()

type markdownRenderer struct {
	source        []byte
	theme         config.Theme
	preserveLines bool
}

func markdown(input string, width int, theme config.Theme, preserveLines bool) markdownBody {
	input = strings.Map(sourceRune, stripCommands(input))
	if strings.TrimSpace(input) == "" {
		return markdownBody{}
	}
	r := markdownRenderer{source: []byte(guardEntities(input)), theme: theme, preserveLines: preserveLines}
	return r.blocks(markdownParser.Parse(text.NewReader(r.source)), max(1, width))
}

func (r *markdownRenderer) blocks(parent ast.Node, width int) markdownBody {
	var body markdownBody
	list, _ := parent.(*ast.List)
	for n, i := parent.FirstChild(), 0; n != nil; n, i = n.NextSibling(), i+1 {
		if len(body.rows) > 0 {
			gap := 0
			if r.preserveLines {
				gap = blankLinesBefore(n, r.source)
			} else if parent.Kind() == ast.KindDocument || list == nil && n.HasBlankPreviousLines() {
				gap = 1
			}
			body.rows = append(body.rows, make([]string, gap)...)
		}

		var rows []string
		switch b := n.(type) {
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			r.appendCode(&body, n, width)
		case *ast.Blockquote:
			rows = r.prefixed(n, width, "│ ", "│ ")
		case *ast.List, *ext.DefinitionList:
			rows = r.blocks(n, width).rows
		case *ast.ListItem:
			marker := "• "
			if list.IsOrdered() {
				marker = fmt.Sprintf("%d. ", list.Start+i)
			} else if first := b.FirstChild(); first != nil {
				if _, task := first.FirstChild().(*ext.TaskCheckBox); task {
					marker = "" // The checkbox replaces the bullet.
				}
			}
			rows = r.prefixed(n, width, marker, strings.Repeat(" ", ansi.StringWidth(marker)))
		case *ext.DefinitionDescription:
			rows = r.prefixed(n, width, "→ ", "  ")
		case *ast.ThematicBreak:
			rows = []string{paint(strings.Repeat("·", min(8, width)), r.theme.Muted)}
		case *ext.Table:
			rows = r.table(b, width)
		case *ast.HTMLBlock:
			// HTML is literal text in the terminal, never markup or commands.
			raw := string(b.Lines().Value(r.source))
			if b.HasClosure() {
				raw += string(b.ClosureLine.Value(r.source))
			}
			rows = proseRows(strings.TrimSuffix(raw, "\n"), width)
		case *ast.Heading, *ext.DefinitionTerm:
			style := foreground(r.theme.Accent).Bold()
			if h, ok := n.(*ast.Heading); ok && h.Level == 1 {
				style = style.Underline(true)
			}
			rows = proseRows(r.inline(n, style), width)
		default:
			rows = proseRows(r.inline(n, foreground(r.theme.Text)), width)
		}
		body.rows = append(body.rows, rows...)
	}
	return body
}

func (r *markdownRenderer) table(n *ext.Table, width int) []string {
	var table [][]string
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		style := foreground(r.theme.Text)
		if row.Kind() == ext.KindTableHeader {
			style = foreground(r.theme.Accent).Bold()
		}
		var cells []string
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, r.inline(cell, style))
		}
		table = append(table, cells)
	}
	return layoutTable(table, width, r.theme, proseRows)
}

// Reserve the marker before wrapping, but always leave room for content.
func (r *markdownRenderer) prefixed(n ast.Node, width int, marker, indent string) []string {
	space := ansi.StringWidth(marker)
	if space == 0 || space >= width {
		return r.blocks(n, width).rows
	}
	rows := r.blocks(n, width-space).rows
	indent = paint(indent, r.theme.Muted)
	for i, line := range rows {
		switch {
		case i == 0:
			rows[i] = paint(marker, r.theme.Muted) + line
		case r.preserveLines && n.Kind() == ast.KindListItem && rows[i-1] == "":
			// Start subsequent user paragraphs at the original left margin.
		case line != "":
			rows[i] = indent + line
		}
	}
	return rows
}

func (r *markdownRenderer) appendCode(body *markdownBody, block ast.Node, width int) {
	source := r.source
	var lang string
	if fence, ok := block.(*ast.FencedCodeBlock); ok {
		lang, _, _ = strings.Cut(string(fence.Language(source)), "\t")
		lang = cleanRendered(lang)
	}
	code := strings.ReplaceAll(string(block.Lines().Value(source)), string(entityMark), "&")
	code = strings.TrimSuffix(code, "\n")
	start := len(body.rows)
	wrapWidth := width
	decorated := width >= 6 && block.Parent().Kind() == ast.KindDocument
	if decorated {
		label := "···"
		if lang != "" {
			label += " " + fit(lang, min(20, width-4))
		}
		body.rows = append(body.rows, paint(label, r.theme.Muted))
		// Inset the code, leaving the language label at its original column.
		// Assistant blocks also have a right padding cell.
		wrapWidth -= Variant(r.preserveLines, 1, 2)
	}
	for _, line := range highlightCleanExact(cleanCode(code), "", lang, r.theme) {
		for _, part := range visualWrap(line, wrapWidth) {
			if decorated && part != "" {
				part = " " + part
			}
			body.rows = append(body.rows, part)
		}
	}
	if decorated {
		body.labels = append(body.labels, codeLabel{row: start, end: len(body.rows), code: code})
	}
}

// Goldmark records whether there was a blank line, not how many. Find the
// first source line (containers such as lists store it on their children).
func blankLinesBefore(n ast.Node, source []byte) int {
	for n.Lines().Len() == 0 && n.FirstChild() != nil && n.FirstChild().Type() == ast.TypeBlock {
		n = n.FirstChild()
	}
	var start int
	if fence, ok := n.(*ast.FencedCodeBlock); ok && fence.Info != nil {
		start = fence.Info.Segment.Start
	} else if n.Lines().Len() > 0 {
		start = n.Lines().At(0).Start
		if n.Kind() == ast.KindFencedCodeBlock {
			// No info string: the first segment follows the opening fence.
			start = max(0, bytes.LastIndexByte(source[:start], '\n'))
		}
	} else {
		return Variant(n.HasBlankPreviousLines(), 1, 0)
	}
	count := 0
	for end := bytes.LastIndexByte(source[:start], '\n'); end >= 0; {
		prev := bytes.LastIndexByte(source[:end], '\n')
		if len(bytes.TrimSpace(source[prev+1:end])) != 0 {
			break
		}
		count++
		end = prev
	}
	return count
}
