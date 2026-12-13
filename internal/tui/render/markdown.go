package render

import (
	"strings"

	gansi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Keep decoration offsets with the cached rows, never inferred from user text.
type markdownBody struct {
	rows    []string
	labels  []int
	targets []messageTarget
}

// Target coordinates are relative to the Markdown body, so a changing
// assistant bubble can reuse them together with the rendered rows.
func (m markdownBody) withTargets(source string) markdownBody {
	m.rows, m.targets = messageRows(source, m.rows)
	return m
}

func (m markdownBody) appendLabels(dst []int, offset int) []int {
	for _, y := range m.labels {
		dst = append(dst, offset+y)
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
	style.Code = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: &theme.Accent}}
	style.HorizontalRule.Color = &theme.Muted
	style.HorizontalRule.Format = "\n" + strings.Repeat("·", min(8, max(1, width))) + "\n"

	// Match Glamour's parser and renderer, with access to the parsed blocks
	// before the ANSI renderer applies prose wrapping to the entire document.
	ar := gansi.NewRenderer(gansi.Options{
		Styles: style, WordWrap: max(1, width), TableWrap: new(true), PreserveNewLines: preserveLines,
	})
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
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
	prose := func(node ast.Node) error {
		if !node.HasChildren() {
			return nil
		}
		var buf strings.Builder
		if err := r.term.Renderer().Render(&buf, source, node); err != nil {
			return err
		}
		rendered := cleanRendered(strings.Trim(buf.String(), "\n"))
		if rendered != "" {
			if len(body.rows) > 0 {
				body.rows = append(body.rows, "")
			}
			body.rows = append(body.rows, visualWrap(rendered, r.width)...)
		}
		return nil
	}
	// Parse once so references still resolve across fences. Lists and quotes
	// retain their native nested layout, including any fences within them.
	for doc.HasChildren() {
		var block *ast.FencedCodeBlock
		for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
			if block, _ = n.(*ast.FencedCodeBlock); block != nil {
				break
			}
		}
		section := doc
		if block != nil {
			section = ast.NewDocument()
			for doc.FirstChild() != block {
				section.AppendChild(section, doc.FirstChild())
			}
		}
		if err := prose(section); err != nil {
			r.term = nil
			return markdownBody{rows: visualWrap(Clean(input), r.width)}
		}
		if block == nil {
			break
		}
		r.appendCode(&body, block, source)
		doc.RemoveChild(doc, block)
	}
	return body
}

func (r *markdownRenderer) appendCode(body *markdownBody, block *ast.FencedCodeBlock, source []byte) {
	lang, _, _ := strings.Cut(string(block.Language(source)), "\t")
	lang = cleanRendered(lang)
	if len(body.rows) > 0 {
		body.rows = append(body.rows, "")
	}
	if r.width >= 6 {
		label := "···"
		if lang != "" {
			label += " " + ansi.Truncate(lang, min(20, r.width-4), "…")
		}
		body.labels = append(body.labels, len(body.rows))
		body.rows = append(body.rows, paint(label, r.theme.Muted))
	}
	code := strings.ReplaceAll(string(block.Lines().Value(source)), string(entityMark), "&")
	code = strings.TrimSuffix(code, "\n")
	rows := highlightedLines(code, "", lang, r.theme)
	// Some lexers append a newline. Retain only the original source lines.
	for _, line := range rows[:min(len(rows), strings.Count(code, "\n")+1)] {
		body.rows = append(body.rows, visualWrap(line, r.width)...)
	}
}
