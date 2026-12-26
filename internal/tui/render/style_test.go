package render

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestTransparentBackgroundsOutsideCode(t *testing.T) {
	t.Parallel()
	items := []view.Item{
		{ID: "u", Role: "user", Text: "# Heading\n\nParagraph with `inline code`, **bold**, ~~strike~~ and [link](https://example.com).\n\n> quoted\n\n---\n\n```go\nfunc main() { println(42) }\n```"},
		{ID: "a", Role: "assistant", Text: "# Answer\n\n```text\ncode output\n```\n\n| Table | Value |\n|---|---|\n| a | b |", Thinking: "thinking"},
		{ID: "t", Role: "tool", ToolName: "bash", Text: "output", Arguments: json.RawMessage(`{"command":"pwd"}`)},
	}
	doc := Transcript(items, testTheme(), Options{Width: 80, ExpandTools: true, ShowThinking: true})
	// Only code may paint a background; prose, tools and frames stay transparent.
	sgr := regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	require.That(t, len(sgr.FindAllStringSubmatch(doc.FullText(), -1)) != 0, "transparency assertion requires ANSI-colored Markdown output")
	for rendered := range strings.SplitSeq(doc.FullText(), "\n") {
		plain := ansi.Strip(rendered)
		if strings.Contains(plain, "inline code") || strings.Contains(plain, "Copy") || strings.Contains(plain, "code output") {
			continue
		}
		for _, match := range sgr.FindAllStringSubmatch(rendered, -1) {
			params := strings.FieldsFunc(match[1], func(r rune) bool { return r == ';' || r == ':' })
			for i := 0; i < len(params); i++ {
				n, _ := strconv.Atoi(params[i])
				if n == 38 { // Skip RGB/index parameters, which may numerically equal an SGR code.
					if i+1 < len(params) && params[i+1] == "2" {
						i += 4
					} else if i+1 < len(params) && params[i+1] == "5" {
						i += 2
					}
					continue
				}
				require.Thatf(t, n != 48 && !(n >= 40 && n <= 47) && !(n >= 100 && n <= 107), "explicit background: %q", match[0])
			}
		}
	}
}
func toolFixture() []view.Item {
	return []view.Item{{ID: "t1", Role: "tool", ToolName: "read", Text: "first preview\nFIRST_OUTPUT"}, {ID: "t2", Role: "toolResult", ToolName: "read", Text: "second preview\nSECOND_OUTPUT"}, {ID: "t3", Role: "tool", ToolName: "bash", Text: "third preview\nTHIRD_OUTPUT"}}
}
func blockByID(t *testing.T, d Document, id string) Block {
	t.Helper()
	for _, b := range d.Blocks {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("missing block %s: %+v", id, d.Blocks)
	return Block{}
}
func TestConsecutiveToolGroupsAndEffectiveState(t *testing.T) {
	t.Parallel()
	items := toolFixture()
	id := "tool-group:t1"
	closed := Transcript(items, testTheme(), Options{Width: 80})
	require.Thatf(t, len(closed.Blocks) == 1 && strings.Contains(ansi.Strip(closed.FullText()), "3 calls · 2read  1bash"), "not grouped: %+v %s", closed.Blocks, closed.FullText())
	b := blockByID(t, closed, id)
	require.Thatf(t, b.Role == "toolGroup" && b.Foldable && !b.Expanded && b.End-b.Start == 1, "header contract: %+v", b)
	opened := Transcript(items, testTheme(), Options{Width: 80, Expanded: map[string]bool{id: true, "t2": true}})
	require.Thatf(t, len(opened.Blocks) == 4 && strings.Contains(opened.FullText(), "SECOND_OUTPUT") && !strings.Contains(opened.FullText(), "FIRST_OUTPUT"), "independent children: %+v %s", opened.Blocks, opened.FullText())
	require.That(t, blockByID(t, opened, id).Expanded && blockByID(t, opened, "t2").Expanded && !blockByID(t, opened, "t1").Expanded, "incorrect effective expansion")
	rows := strings.Split(ansi.Strip(opened.FullText()), "\n")
	for i, b := range opened.Blocks {
		require.Thatf(t, b.Start >= 0 && b.End <= len(rows) && b.End > b.Start, "bad offset: %+v", b)
		require.That(t, i <= 0 || opened.Blocks[i-1].End <= b.Start, "overlapping hit targets")
	}
	global := Transcript(items, testTheme(), Options{Width: 80, ExpandTools: true, Expanded: map[string]bool{"t2": false}})
	require.That(t, strings.Contains(global.FullText(), "FIRST_OUTPUT") && !strings.Contains(global.FullText(), "SECOND_OUTPUT") && strings.Contains(global.FullText(), "THIRD_OUTPUT"), "global/child overrides")
	hidden := Transcript(items, testTheme(), Options{Width: 80, ExpandTools: true, Expanded: map[string]bool{id: false}})
	require.That(t, len(hidden.Blocks) == 1 && !blockByID(t, hidden, id).Expanded && !strings.Contains(hidden.FullText(), "OUTPUT"), "group false must override global")
	more := append(items, view.Item{ID: "t4", Role: "tool", ToolName: "bash", Running: true})
	streaming := Transcript(more, testTheme(), Options{Width: 80, Expanded: map[string]bool{id: true}})
	require.That(t, blockByID(t, streaming, id).Expanded && strings.Contains(ansi.Strip(streaming.FullText()), "4 calls") && !strings.Contains(ansi.Strip(streaming.FullText()), "1 running"), "appended tool lost group state")
	more[1].Error = true
	failed := Transcript(more, testTheme(), Options{Width: 80})
	require.That(t, strings.Contains(ansi.Strip(failed.FullText()), "4 calls") && !strings.Contains(ansi.Strip(failed.FullText()), "1 running") && strings.Contains(ansi.Strip(failed.FullText()), "1❌"), "group must hide running count and retain error summary")
}
func TestGroupsRespectVisibleBoundaries(t *testing.T) {
	t.Parallel()
	for _, sep := range []view.Item{{ID: "a", Role: "assistant", Text: "prose"}, {ID: "u", Role: "user", Text: "prompt"}, {ID: "s", Role: "system", Text: "summary"}, {ID: "th", Role: "thinking", Text: "thought"}} {
		items := []view.Item{toolFixture()[0], sep, toolFixture()[1]}
		d := Transcript(items, testTheme(), Options{Width: 60, ShowThinking: true})
		groups := 0
		for _, b := range d.Blocks {
			if b.Role == "toolGroup" {
				groups++
			}
		}
		require.Thatf(t, groups == 2 && strings.Count(ansi.Strip(d.FullText()), "1 calls") == 2, "group crossed %s: %+v", sep.Role, d.Blocks)
	}
	for _, sep := range []view.Item{{ID: "th", Role: "thinking", Text: "hidden"}, {ID: "a", Role: "assistant", Thinking: "hidden"}} {
		items := []view.Item{toolFixture()[0], sep, toolFixture()[1]}
		d := Transcript(items, testTheme(), Options{Width: 60})
		require.Thatf(t, len(d.Blocks) == 1 && d.Blocks[0].Role == "toolGroup", "hidden thinking split group: %+v", d.Blocks)
	}
}
func TestSummaryOneContentRowPreservesSource(t *testing.T) {
	t.Parallel()
	original := view.Item{ID: "c", Role: "system", Text: "Context compacted — earlier messages retained\n# Summary\nKeep the current design.\n" + strings.Repeat("VERY_LONG_FULL_SUMMARY\n", 100)}
	for _, width := range []int{1, 8, 16, 40, 80, 132} {
		items := []view.Item{original}
		d := Transcript(items, testTheme(), Options{Width: width, ExpandTools: true})
		wantRows := 1
		if width >= 8 {
			wantRows = 3
		}
		require.Thatf(t, len(strings.Split(d.FullText(), "\n")) == wantRows && len(d.Blocks) == 1 && d.Blocks[0].End-d.Blocks[0].Start == wantRows, "summary not one framed content row: %q %+v", d.FullText(), d.Blocks)
		require.That(t, width < 16 || strings.HasPrefix(ansi.Strip(d.FullText()), "╭─  system "), "missing left-aligned System title")
		checkWidth(t, d.FullText(), width)
		require.That(t, reflect.DeepEqual(items[0], original), "summary source mutated")
		require.That(t, width < 80 || strings.Contains(ansi.Strip(d.FullText()), "Context compacted · Keep the current design."), "missing synopsis")
	}
	for _, width := range []int{8, 16, 40, 80} {
		d := Transcript(toolFixture(), testTheme(), Options{Width: width, ExpandTools: true})
		checkWidth(t, d.FullText(), width)
	}
}
