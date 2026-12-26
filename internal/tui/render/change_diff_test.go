package render

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestChangeContentWidthAndSingleLine(t *testing.T) {
	t.Parallel()
	repeats := 12
	if os.Getenv("MOGU_STRESS") == "1" {
		repeats = 60
	}
	long := strings.Repeat("中文👩‍💻 abc ", repeats) + "HIDDEN-END"
	for _, width := range []int{1, 4, 20, 70, 100, 240} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			t.Parallel()
			rows := writtenGrid(long, "file.txt", width, testTheme())
			require.Thatf(t, len(rows) == 2, "one source line wrapped into %d rows", len(rows))
			checkWidth(t, strings.Join(rows, "\n"), min(width, 100))
			require.That(t, !strings.Contains(strings.Join(rows, "\n"), "HIDDEN-END"), "long line tail was not truncated")
			sizes := []int{width}
			if width < 72 {
				sizes = append(sizes, 72)
			}
			for _, size := range sizes {
				short := changeGrid("-1 short\n+1 new", "file.go", size, testTheme(), true)
				longRows := changeGrid("-1 "+long+"\n+1 "+long, "file.go", size, testTheme(), true)
				require.That(t, len(longRows) == len(short), "diff source lines wrapped")
				checkWidth(t, strings.Join(longRows, "\n"), min(size, 100))
			}
			for _, name := range []string{"write", "edit"} {
				item := visualItem(name, map[string]any{"path": strings.Repeat("directory/", 40) + "file.go", "content": long, "oldText": long, "newText": long}, nil, "done")
				body := toolBody(item, testTheme(), Options{ExpandTools: true}, width)
				checkWidth(t, strings.Join(body, "\n"), min(width, 104))
				detail := toolDetailRows(item, testTheme(), width)
				checkWidth(t, strings.Join(detail, "\n"), min(width, 100))
			}
		})
	}
	styled := &changeLine{kind: '+', styled: paint(long, testTheme().Success)}
	row := changeCell(styled, 1, 40, 1, testTheme())
	require.That(t, !strings.Contains(row, "\n") && ansi.StringWidth(row) <= 40, "styled wide-character code must truncate safely")
}

func TestWriteTailFold(t *testing.T) {
	t.Parallel()
	var lines []string
	for i := 1; i <= 15; i++ {
		lines = append(lines, fmt.Sprintf("unique-line-%02d", i))
	}
	item := visualItem("write", map[string]any{"path": "file.txt", "content": strings.Join(lines, "\n") + "\n"}, nil, "done")
	for _, width := range []int{1, 4, 20, 100} {
		opts := Options{Width: width, ExpandTools: true}
		rows := strings.Join(toolBody(item, testTheme(), opts, width), "\n")
		checkWidth(t, rows, width)
		if width == 100 {
			mustContainVisual(t, rows, "5 earlier lines hidden", "6 │ unique-line-06", "15 │ unique-line-15", "╭─ write")
			require.That(t, !strings.Contains(rows, "unique-line-01"), "head not folded")
		}
		doc := Transcript([]view.Item{item}, testTheme(), opts)
		found := false
		for _, b := range doc.Blocks {
			if b.ID == item.ID && b.Foldable && b.Expanded {
				found = true
			}
			require.That(t, b.Role != "writeContent" && b.ID != item.ID+":write-content", "unexpected nested content fold")
		}
		require.That(t, found, "missing expanded tool block")
	}
	collapsed := strings.Join(toolBody(item, testTheme(), Options{}, 100), "\n")
	require.That(t, !strings.Contains(collapsed, "unique-line-15"), "collapsed tool displays content")
}

func TestChangeGridLayouts(t *testing.T) {
	t.Parallel()
	item := visualItem("edit", map[string]any{"path": "file.ts"}, map[string]any{"diff": "@@ -10,2 +10,3 @@\n-old value\n+new value\n+extra value\n context"}, "done")
	wide := strings.Join(toolDetailRows(item, testTheme(), 100), "\n")
	mustContainVisual(t, wide, "split", "old", "new", "10 │ old value", "10 │ new value", "11 │ extra value", "12 │ context")
	require.That(t, strings.Contains(wide, paint("▌ 10", testTheme().Error)) && strings.Contains(wide, paint("▌ 10", testTheme().Success)), "missing change rail colors")
	narrow := strings.Join(toolDetailRows(item, testTheme(), 40), "\n")
	mustContainVisual(t, narrow, "unified", "10 │ old value", "10 │ new value")
	for _, width := range []int{1, 2, 4, 8, 20, 71, 72, 100} {
		checkWidth(t, strings.Join(toolDetailRows(item, testTheme(), width), "\n"), width)
	}
	preview := visualItem("edit", map[string]any{"oldText": "123 old\n-- marker", "newText": "456 new\n++ marker"}, nil, "done")
	mustContainVisual(t, strings.Join(toolDetailRows(preview, testTheme(), 100), "\n"), "123 old", "456 new", "-- marker", "++ marker", "not a recorded diff")
}

func TestWrittenGridWrappingAndSafety(t *testing.T) {
	t.Parallel()
	item := visualItem("write", map[string]any{"path": "file.ts", "content": "const value = `中文👩‍💻long value`;\n\x1b[2Jtail\n"}, nil, "done")
	for _, width := range []int{1, 2, 4, 8, 20, 80} {
		rows := strings.Join(toolDetailRows(item, testTheme(), width), "\n")
		checkWidth(t, rows, width)
		require.That(t, !strings.Contains(rows, "\x1b[2J"), "unsafe control sequence")
	}
	wide := strings.Join(toolDetailRows(item, testTheme(), 80), "\n")
	mustContainVisual(t, wide, "↳ written", "1 │ const value", "2 │ tail")
	require.That(t, strings.Contains(wide, paint("▌ 1", testTheme().Success)), "missing addition rail")
	item.Error = true
	item.Text = "Permission denied"
	failed := strings.Join(toolDetailRows(item, testTheme(), 80), "\n")
	mustContainVisual(t, failed, "Change failed", "Permission denied")
	require.That(t, !strings.Contains(failed, "written") && !strings.Contains(failed, "const value"), "failed write shown as applied")
}

func TestChangeCardsShowOnlyRecordedDiff(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"edit", "write"} {
		item := visualItem(name, map[string]any{"path": "file.go", "content": "not authoritative", "oldText": "before", "newText": "after"}, map[string]any{"diff": "-old\n+new", "firstChangedLine": 1}, "Operation completed")
		plain := ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
		require.Thatf(t, strings.Contains(plain, "│ old") && strings.Contains(plain, "│ new") && !strings.Contains(plain, "not authoritative") && !strings.Contains(plain, "before"), "%s card ignored recorded diff: %s", name, plain)
		for _, width := range []int{1, 2, 4, 8, 20, 80} {
			checkWidth(t, strings.Join(toolBody(item, testTheme(), Options{ExpandTools: true}, width), "\n"), width)
		}
		item.Error = true
		item.Text = "Permission denied"
		plain = ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
		require.That(t, strings.Contains(plain, "Permission denied") && !strings.Contains(plain, "+new"), "failed operation shown as applied diff")
	}
}

// The daemon normalizes both Pi's partial JSON and full-message events into
// ItemsPatch on the wire. The preview must update without stale cache hits.
func TestWriteStreamingPreview(t *testing.T) {
	t.Parallel()
	var state proto.Snapshot
	var cache TranscriptCache
	opts := Options{Width: 100, ExpandTools: true}
	render := func(path, source string, done bool) string {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"path": path, "content": source})
		item := view.Item{ID: "stream", Role: "tool", ToolName: "write", Running: !done, HasResult: done, Arguments: args}
		require.NoError(t, state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{item}}}))
		return ansi.Strip(assertCachedTranscript(t, &cache, state.Items, testTheme(), opts).FullText())
	}
	mustContainVisual(t, render("", "", false), "writing (awaiting path)", "╭─ write")
	source := ""
	for i := 1; i <= 15; i++ {
		source += fmt.Sprintf("stream-line-%02d\n", i)
		text := render("stream.txt", source, false)
		mustContainVisual(t, text, "writing stream.txt", fmt.Sprintf("%d │ stream-line-%02d", i, i))
		require.That(t, !strings.Contains(text, "written") && (i <= 10 || !strings.Contains(text, "stream-line-01")), text)
	}
	mustContainVisual(t, render("stream.txt", source, false), "5 earlier lines hidden", "6 │ stream-line-06")
	mustContainVisual(t, render("final.txt", "final authoritative content", false), "writing final.txt", "final authoritative content")
	text := render("final.txt", "final authoritative content", true)
	mustContainVisual(t, text, "written final.txt")
	require.That(t, !strings.Contains(text, "writing "), text)
}
