package render

import (
	"bytes"

	"github.com/yuin/goldmark/ast"
)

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
