package render

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	gansi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Keep decoration offsets with the cached rows, never inferred from user text.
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

// Markdown rows and their link targets are cached by source, independently of
// message identity. Apply each message's folds without modifying that cache.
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

func newMarkdownRenderer(width int, theme config.Theme, preserveLines bool) goldmark.Markdown {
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
	style.H1 = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Underline: new(true)}}
	style.H2 = gansi.StyleBlock{}
	style.H3 = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: &theme.Text}}
	style.H4 = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: &theme.Muted}}
	style.H5, style.H6 = style.H4, style.H4
	codeBG := cardColor(theme)
	if preserveLines { // user Markdown
		c := surfaceColor("code", theme)
		codeBG = fmt.Sprintf("#%02x%02x%02x", c[0], c[1], c[2])
	}
	style.Code = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: &theme.Accent, BackgroundColor: &codeBG}}
	style.HorizontalRule.Color = &theme.Muted
	style.HorizontalRule.Format = "\n" + strings.Repeat("·", min(8, max(1, width))) + "\n"

	// Access parsed blocks before Glamour wraps the entire document. Skip
	// automatic HTML IDs: ANSI never reads them, and each duplicate heading
	// would probe all earlier IDs on every streamed revision.
	ar := gansi.NewRenderer(gansi.Options{
		Styles: style, WordWrap: max(1, width), TableWrap: new(true), PreserveNewLines: preserveLines,
	})
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithRenderer(renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(ar, 100)))),
	)
}

type markdownRenderer struct {
	width         int
	theme         config.Theme
	term          goldmark.Markdown
	preserveLines bool
}

func markdown(source string, width int, theme config.Theme, preserveLines bool) markdownBody {
	r := markdownRenderer{width: width, theme: theme, preserveLines: preserveLines}
	return r.render(source)
}

func (r *markdownRenderer) render(input string) markdownBody {
	input = strings.Map(sourceRune, stripCommands(input))
	if strings.TrimSpace(input) == "" {
		return markdownBody{}
	}
	r.term = newMarkdownRenderer(r.width, r.theme, r.preserveLines)
	source := []byte(guardEntities(input))
	doc := r.term.Parser().Parse(text.NewReader(source))
	var body markdownBody
	// Parse once so reference links resolve even across code blocks. For user
	// input, lay out each top-level block separately: Glamour otherwise replaces
	// the author's paragraph breaks with its own fixed spacing.
	for doc.HasChildren() {
		first := doc.FirstChild()
		gap := 1
		if r.preserveLines {
			gap = blankLinesBefore(first, source)
		}
		if len(body.rows) > 0 {
			body.rows = append(body.rows, make([]string, gap)...)
		}
		if isCodeBlock(first) {
			r.appendCode(&body, first, source)
			doc.RemoveChild(doc, first)
			continue
		}
		section := ast.NewDocument()
		for n := doc.FirstChild(); n != nil && !isCodeBlock(n); n = doc.FirstChild() {
			section.AppendChild(section, n)
			if r.preserveLines {
				preserveListSpacing(n, source)
				break
			}
		}
		rows, err := r.proseRows(source, section)
		if err != nil {
			return markdownBody{rows: visualWrap(Clean(input), r.width)}
		}
		if r.preserveLines {
			// Lists and quotes can include padded, ANSI-styled margins.
			for len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[0])) == "" {
				rows = rows[1:]
			}
			for len(rows) > 0 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) == "" {
				rows = rows[:len(rows)-1]
			}
		}
		body.rows = append(body.rows, rows...)
	}
	return body
}

func (r *markdownRenderer) proseRows(source []byte, section ast.Node) ([]string, error) {
	var buf strings.Builder
	if err := r.term.Renderer().Render(&buf, source, section); err != nil {
		return nil, err
	}
	rendered := cleanRendered(strings.Trim(buf.String(), "\n"))
	if rendered == "" {
		return nil, nil
	}
	return visualWrap(rendered, r.width), nil
}

func isCodeBlock(n ast.Node) bool {
	return n.Kind() == ast.KindFencedCodeBlock || n.Kind() == ast.KindCodeBlock
}

func (r *markdownRenderer) appendCode(body *markdownBody, block ast.Node, source []byte) {
	var lang string
	if fence, ok := block.(*ast.FencedCodeBlock); ok {
		lang, _, _ = strings.Cut(string(fence.Language(source)), "\t")
		lang = cleanRendered(lang)
	}
	code := strings.ReplaceAll(string(block.Lines().Value(source)), string(entityMark), "&")
	code = strings.TrimSuffix(code, "\n")
	start := len(body.rows)
	wrapWidth := r.width
	decorated := r.width >= 6
	if decorated {
		label := "···"
		if lang != "" {
			label += " " + fit(lang, min(20, r.width-4))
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

// Keep lists intact for numbering, nesting and task markers. Glamour supplies
// one newline between items, but drops the blank lines in loose lists.
func preserveListSpacing(n ast.Node, source []byte) {
	if n.Kind() != ast.KindList {
		return
	}
	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		if prev := item.PreviousSibling(); prev != nil {
			appendBreaks(prev, blankLinesBefore(item, source))
		}
		for child := item.FirstChild(); child != nil; child = child.NextSibling() {
			// Inside one item, adjacent paragraphs get no separator at all.
			if prev := child.PreviousSibling(); prev != nil && prev.Kind() == ast.KindParagraph && child.Kind() == ast.KindParagraph {
				appendBreaks(prev, 1+blankLinesBefore(child, source))
			}
			preserveListSpacing(child, source)
		}
	}
}

func appendBreaks(n ast.Node, count int) {
	for range count {
		br := ast.NewText()
		br.SetHardLineBreak(true)
		n.AppendChild(n, br)
	}
}
