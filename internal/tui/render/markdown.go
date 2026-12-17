package render

import (
	"fmt"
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

	// Cached framed assistant prose is compacted except for the last row:
	// its original whitespace determines the gap before a following tool.
	compactWidth int // width (including frame) of that prefix, or zero if unprepared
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
	if preserveLines { // user and contract Markdown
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
	prefix        *markdownPrefix
	preserveLines bool
}

func markdown(source string, width int, theme config.Theme, preserveLines bool) markdownBody {
	r := markdownRenderer{width: width, theme: theme, preserveLines: preserveLines}
	return r.render(source)
}

func (r *markdownRenderer) render(input string) markdownBody {
	// Keep tabs until code indentation can be expanded at the right column.
	input = strings.Map(func(c rune) rune {
		if c == '\t' {
			return c
		}
		return cleanRune(c)
	}, stripCommands(input))
	if strings.TrimSpace(input) == "" {
		return markdownBody{}
	}
	if r.term == nil {
		r.term = newMarkdownRenderer(r.width, r.theme, r.preserveLines)
	}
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
		rows, err := r.renderProse(source, section, len(body.rows) == 0)
		if err != nil {
			r.term = nil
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
	if r.width >= 6 {
		label := "···"
		if lang != "" {
			label += " " + ansi.Truncate(lang, min(20, r.width-4), "…")
		}
		body.rows = append(body.rows, paint(label, r.theme.Muted))
	}
	rows := highlightedLines(code, "", lang, r.theme)
	wrapWidth := r.width
	if !r.preserveLines && r.width >= 6 {
		wrapWidth-- // right padding inside the assistant code background
	}
	// Some lexers append a newline. Retain only the original source lines.
	for _, line := range rows[:min(len(rows), strings.Count(code, "\n")+1)] {
		body.rows = append(body.rows, visualWrap(line, wrapWidth)...)
	}
	if r.width >= 6 {
		body.labels = append(body.labels, codeLabel{start, len(body.rows), code})
	}
}
