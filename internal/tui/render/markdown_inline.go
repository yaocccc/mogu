package render

import (
	"fmt"
	"html"
	"net/url"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"
)

func proseRows(s string, width int) []string {
	// Close styles and links at line breaks before adding margins or table cells.
	return visualWrap(lipgloss.Wrap(cleanRendered(s), width, ""), width)
}

func (r *markdownRenderer) inline(parent ast.Node, style ansi.Style) string {
	var out strings.Builder
	for node := parent.FirstChild(); node != nil; node = node.NextSibling() {
		switch n := node.(type) {
		case *ast.Text:
			value := string(util.UnescapePunctuations(n.Value(r.source)))
			out.WriteString(style.Styled(Clean(html.UnescapeString(value))))
			if n.HardLineBreak() || n.SoftLineBreak() && r.preserveLines {
				out.WriteByte('\n')
			} else if n.SoftLineBreak() {
				out.WriteByte(' ')
			}
		case *ast.String:
			out.WriteString(style.Styled(string(n.Value)))
		case *ast.Emphasis:
			if n.Level == 2 {
				out.WriteString(r.inline(n, style.Bold()))
			} else {
				out.WriteString(r.inline(n, style.Italic(true)))
			}
		case *ext.Strikethrough:
			out.WriteString(r.inline(n, style.Strikethrough(true)))
		case *ast.CodeSpan:
			bg := cardColor(r.theme)
			if r.preserveLines {
				c := surfaceColor("code", r.theme)
				bg = fmt.Sprintf("#%02x%02x%02x", c[0], c[1], c[2])
			}
			code := foreground(r.theme.Accent).BackgroundColor(lipgloss.Color(bg))
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				value := string(c.(*ast.Text).Value(r.source))
				out.WriteString(code.Styled(strings.ReplaceAll(value, "\n", " ")))
			}
		case *ext.TaskCheckBox:
			out.WriteString(paint(Variant(n.IsChecked, "[✓] ", "[ ] "), r.theme.Accent))
		case *ast.Link:
			out.WriteString(r.link(r.inline(n, foreground(r.theme.Accent)), string(n.Destination)))
		case *ast.Image:
			alt := r.inline(n, foreground(r.theme.Accent))
			if _, linked := parent.(*ast.Link); linked {
				out.WriteString(alt)
			} else {
				out.WriteString(r.link(alt, string(n.Destination)))
			}
		case *ast.AutoLink:
			if n.AutoLinkType == ast.AutoLinkEmail {
				out.WriteString(r.link(style.Styled(string(n.Label(r.source))), ""))
			} else {
				out.WriteString(r.link("", string(n.URL(r.source))))
			}
		case *ast.RawHTML:
			out.WriteString(style.Styled(string(n.Segments.Value(r.source))))
		}
	}
	return out.String()
}

// OSC 8 is an internal marker. messageRows consumes it to map both label and
// displayed destination back to the original URL or relative file path.
func (r *markdownRenderer) link(label, dest string) string {
	if markdownDestination(dest) == "" {
		// Suppress plain-path detection inside an unsupported link's label.
		// A fragment has no actionable destination in messageRows.
		if label == "" {
			label = foreground(r.theme.Muted).Styled(dest)
		}
		return ansi.SetHyperlink("#") + label + ansi.ResetHyperlink()
	}
	open, close := ansi.SetHyperlink(dest), ansi.ResetHyperlink()
	if label != "" {
		label = open + label + close + " "
	}
	display := dest
	if u, err := url.Parse(dest); err == nil && !u.IsAbs() {
		display = new(url.URL).ResolveReference(u).String()
	}
	return label + open + foreground(r.theme.Muted).Underline(true).Styled(display) + close
}
