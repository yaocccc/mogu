package render

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func visualItem(name string, args, details any, text string) view.Item {
	a, _ := json.Marshal(args)
	d, _ := json.Marshal(details)
	return view.Item{Role: "tool", ToolName: name, Arguments: a, Details: d, Text: text, HasResult: true}
}
func visualText(item view.Item, width int) string {
	return strings.Join(toolDetailRows(item, testTheme(), width), "\n")
}
func mustContainVisual(t *testing.T, text string, parts ...string) {
	t.Helper()
	text = ansi.Strip(text)
	for _, part := range parts {
		require.Thatf(t, strings.Contains(text, part), "missing %q in:\n%s", part, text)
	}
}
func TestSemanticReadNumberingAndSavedCode(t *testing.T) {
	item := visualItem("read", map[string]any{"path": "/does/not/exist/source.go", "offset": 12, "limit": 3}, nil, "package demo\n\tfunc main() { println(42) }\n// saved")
	before := item.Text
	rendered := visualText(item, 80)
	mustContainVisual(t, rendered, "/does/not/exist/source.go", "Offset: 12, Limit: 3", "12 │ package demo", "13 │     func main()", "14 │ // saved")
	require.That(t, strings.Contains(rendered, "\x1b["), "code was not styled")
	require.That(t, item.Text == before, "source changed")
	require.That(t, !strings.Contains(ansi.Strip(rendered), `"offset":`), "protocol JSON leaked")
	source := "alpha\nbeta"
	item.Text = source + "\n\n[Showing lines 12-13 of 400. Use offset=14 to continue.]"
	item.Details = json.RawMessage(`{"truncation":{"content":"alpha\nbeta","truncated":true,"outputLines":2,"totalLines":400}}`)
	rendered = visualText(item, 100)
	mustContainVisual(t, rendered, "12 │ alpha", "13 │ beta", "Use offset=14")
	require.That(t, strings.Count(ansi.Strip(rendered), "alpha") == 1, "truncation metadata duplicated source")
	item.Text = "Read image file [image/png]\n[image]"
	item.Details = nil
	mustContainVisual(t, visualText(item, 80), "Image attachment", "image/png")
	item.Error = true
	item.Text = "Permission denied"
	rendered = visualText(item, 80)
	mustContainVisual(t, rendered, "Error", "Permission denied")
	require.That(t, !strings.Contains(ansi.Strip(rendered), "Read preview"), "error rendered as file contents")
}
func TestSemanticEditNativeAndUnifiedDiff(t *testing.T) {
	for _, diff := range []string{" 10 before\n-11 old()\n+11 new()\n 12 after", "--- a/a.go\n+++ b/a.go\n@@ -10,3 +10,3 @@\n before\n-old()\n+new()\n after"} {
		item := visualItem("edit", map[string]any{"path": "a.go", "oldText": "wrong guessed old", "newText": "wrong guessed new"}, map[string]any{"diff": diff, "firstChangedLine": 11}, "Successfully replaced text")
		text := visualText(item, 100)
		mustContainVisual(t, text, "old()", "new()")
		require.That(t, !strings.Contains(text, "wrong guessed"), "ignored authoritative diff")
		require.That(t, strings.Contains(text, paint(strings.Split(diff, "\n")[len(strings.Split(diff, "\n"))-2], testTheme().Success)) || strings.Contains(text, "\x1b["), "missing diff styles")
		item.Error = true
		text = visualText(item, 100)
		mustContainVisual(t, text, "Change failed")
	}
	added, removed := diffCounts("--- a/test\n+++ b/test\n@@ -1 +1 @@\n--- removed code\n+++ added code")
	require.Thatf(t, added == 1 && removed == 1, "hunk text confused with file headers: +%d -%d", added, removed)
	patch := visualItem("edit", map[string]any{"path": "a.go"}, map[string]any{"patch": "@@ -1 +1 @@\n-old\n+new"}, "changed")
	mustContainVisual(t, visualText(patch, 80), "split", "1 │ old", "1 │ new")
}
func TestSemanticMultipleReplacementFallback(t *testing.T) {
	item := visualItem("edit", map[string]any{"path": "a.ts", "edits": []any{map[string]any{"oldText": "const a = 1;", "newText": "const a = 2;"}, map[string]any{"oldText": "old\nlast", "newText": "new\nlast"}}}, nil, "Done")
	text := visualText(item, 120)
	mustContainVisual(t, text, "Replacement preview · not a recorded diff", "│ const a = 1;", "│ const a = 2;", "│ old", "│ new")
	item.Error = true
	item.Text = "No unique match"
	text = visualText(item, 120)
	mustContainVisual(t, text, "Change failed", "No unique match")
	require.That(t, !strings.Contains(text, "Applied"), "failed operation presented as applied")
	legacy := visualItem("edit", map[string]any{"path": "a.py", "oldText": "old", "newText": "new"}, nil, "done")
	mustContainVisual(t, visualText(legacy, 120), "Replacement preview · not a recorded diff", "│ old", "│ new")
}
func TestSemanticWriteOutcomeAndContent(t *testing.T) {
	item := visualItem("write", map[string]any{"path": "file.ts", "content": "const n = 42;\nconsole.log(n);"}, nil, "Successfully wrote to file.ts")
	mustContainVisual(t, visualText(item, 80), "↳ written file.ts", "1 │ const n = 42;", "2 │ console.log(n);")
	item.Error = true
	mustContainVisual(t, visualText(item, 80), "Change failed")
	item.Error = false
	item.HasResult = false
	mustContainVisual(t, visualText(item, 80), "↳ writing file.ts")
	item.Running = true
	mustContainVisual(t, visualText(item, 80), "↳ writing file.ts")
}
func TestSemanticCommonAndUnknownTools(t *testing.T) {
	fixtures := []struct {
		item   view.Item
		wanted []string
	}{
		{visualItem("bash", map[string]any{"command": "printf hello", "timeout": 10}, map[string]any{"exitCode": 0}, "hello"), []string{"printf hello", "Timeout: 10", "Exit code: 0", "hello"}},
		{visualItem("grep", map[string]any{"pattern": "needle", "path": "src"}, nil, "src/a.go:4: needle"), []string{"Path: src", "Pattern: needle", "src/a.go:4: needle"}},
		{visualItem("find", map[string]any{"pattern": "*.go", "path": "src"}, nil, "a.go\nb.go"), []string{"Pattern: *.go", "a.go", "b.go"}},
		{visualItem("ls", map[string]any{"path": "src"}, nil, "a.go\nsubdir/"), []string{"Path: src", "subdir/"}},
		{visualItem("codemode", map[string]any{"code": "const result = await tools.read({path: 'a.go'});"}, nil, "done"), []string{"const result", "done"}},
		{visualItem("custom_extension", map[string]any{"enabled": true, "rules": []any{map[string]any{"scope": "src", "checks": []string{"lint", "test"}}}, "nullable": nil}, map[string]any{"durationMs": 12}, `{"matches":[{"path":"src/main.go","line":3}],"message":"Found one"}`), []string{"Enabled: yes", "Nullable: —", "Scope: src", "1: lint", "2: test", "Path: src/main.go", "Line: 3", "Message: Found one"}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.item.ToolName, func(t *testing.T) {
			text := visualText(fixture.item, 120)
			mustContainVisual(t, text, fixture.wanted...)
			plain := ansi.Strip(text)
			require.Thatf(t, fixture.item.ToolName == "codemode" || !strings.ContainsAny(plain, "{}[]"), "protocol object dumped: %s", plain)
		})
	}
}
func TestSemanticGenericRetainsNestedFieldsAndText(t *testing.T) {
	item := visualItem("plugin", map[string]any{"nested": map[string]any{"a": []any{1, false, nil}, "multiline": "line one\nline two"}}, nil, `{"output":"{\"answer\":42}","items":[]}`)
	text := visualText(item, 80)
	mustContainVisual(t, text, "Nested", "1: 1", "2: no", "3: —", "line one", "line two", "Answer: 42", "empty list")
	item.Arguments = json.RawMessage(`{"still`)
	item.Running = true
	item.Text = ""
	mustContainVisual(t, visualText(item, 80), "Parameters unavailable", "Waiting for output")
	item.Arguments = json.RawMessage("null")
	item.Running = false
	item.HasResult = true
	mustContainVisual(t, visualText(item, 80), "empty result")
	image := visualItem("plugin", nil, nil, `{"mimeType":"image/png","data":"SECRET_BASE64","width":100}`)
	text = visualText(image, 80)
	mustContainVisual(t, text, "Image attachment", "Width: 100")
	require.That(t, !strings.Contains(text, "SECRET_BASE64"), "binary dumped as text")
	// JSON documents are legitimate file contents, not protocol wrappers.
	doc := visualItem("read", map[string]any{"path": "settings.json"}, nil, `{"enabled":true}`)
	mustContainVisual(t, visualText(doc, 80), `{"enabled":true}`)
}
func TestSemanticPreviewNeverDumpsObjectJSON(t *testing.T) {
	fixtures := []view.Item{visualItem("read", map[string]any{"path": "a.go", "offset": 14}, nil, "package main"), visualItem("edit", map[string]any{"path": "a.go"}, map[string]any{"diff": "-1 old\n+1 new"}, "done"), visualItem("write", map[string]any{"path": "a.go", "content": "a\nb"}, nil, "done"), visualItem("plugin", nil, nil, `{"result":{"items":[1,2]}}`), visualItem("plugin", nil, nil, `[{"a":1}]`)}
	for _, item := range fixtures {
		p := toolPreview(item)
		require.Thatf(t, !strings.ContainsAny(p, "{}[]\n\x1b"), "raw protocol preview: %q", p)
	}
	if p := toolPreview(fixtures[1]); !strings.Contains(p, "+1 / −1") {
		t.Fatal(p)
	}
	if p := toolPreview(fixtures[2]); !strings.Contains(p, "2 lines") {
		t.Fatal(p)
	}
}
func TestSemanticWidthsControlSafetyAndTransparency(t *testing.T) {
	hostile := "\x1b[41mred\x1b[0m\x1b]52;c;ZXZpbA==\a\x1b[2J\r\t中文 é 👩‍💻\n" + strings.Repeat("wide", 70)
	fixtures := []view.Item{visualItem("read", map[string]any{"path": "file.go"}, nil, hostile), visualItem("write", map[string]any{"path": "a.ts", "content": hostile}, nil, "done"), visualItem("edit", map[string]any{"path": "a.go"}, map[string]any{"diff": "+1 " + hostile}, "done"), visualItem("plugin", map[string]any{hostile: []string{hostile}}, map[string]any{"extra": hostile}, hostile), visualItem("codemode", map[string]any{"code": hostile}, nil, hostile)}
	sgr := regexp.MustCompile("\x1b\\[([0-9;:]*)m")
	for _, width := range []int{1, 2, 4, 7, 12, 20, 60, 80, 132} {
		for _, item := range fixtures {
			t.Run(fmt.Sprintf("%s-%d", item.ToolName, width), func(t *testing.T) {
				text := visualText(item, width)
				checkWidth(t, text, width)
				require.That(t, !strings.Contains(text, "\x1b]") && !strings.Contains(text, "\x1b[2J") && !strings.Contains(text, "ZXZpbA=="), "terminal command survived")
				for _, m := range sgr.FindAllStringSubmatch(text, -1) {
					parts := strings.FieldsFunc(m[1], func(r rune) bool { return r == ';' || r == ':' })
					for i := 0; i < len(parts); i++ {
						n := parts[i]
						if n == "38" {
							if i+1 < len(parts) && parts[i+1] == "2" {
								i += 4
							} else {
								i += 2
							}
							continue
						}
						require.Thatf(t, n != "48" && n != "40" && n != "41" && n != "42" && n != "43" && n != "44" && n != "45" && n != "46" && n != "47" && n != "100" && n != "101" && n != "102" && n != "103" && n != "104" && n != "105" && n != "106" && n != "107", "background SGR: %s", m[0])
					}
				}
			})
		}
	}
}
func TestSemanticConcurrentHighlightAndCompleteLargeOutput(t *testing.T) {
	source := strings.Repeat("const retained = '中文';\n", 12000) + "FINAL_CONTENT_MARKER"
	item := visualItem("write", map[string]any{"path": "large.ts", "content": source}, nil, "done")
	text := ansi.Strip(strings.Join(toolBody(item, testTheme(), Options{ExpandTools: true}, 80), "\n"))
	require.That(t, strings.Count(text, "const retained") == 9 && strings.Contains(text, "FINAL_CONTENT_MARKER") && strings.Contains(text, "11991 earlier lines hidden"), "large saved output tail was not rendered correctly")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for n := 0; n < 8; n++ {
				rendered := visualText(visualItem("read", map[string]any{"path": "a.go"}, nil, "package main\nfunc main() {}"), 50)
				if !strings.Contains(ansi.Strip(rendered), "package main") {
					t.Error("lost code")
				}
			}
		})
	}
	wg.Wait()
}

func TestBashCompactCard(t *testing.T) {
	command := "git -C .worker-question-demo status --short"
	item := visualItem("bash", map[string]any{"command": command, "timeout": 10}, nil, "")
	for _, width := range []int{80, 160} {
		rows := toolBody(item, testTheme(), Options{ExpandTools: true}, width)
		plain := ansi.Strip(strings.Join(rows, "\n"))
		mustHave(t, plain, command+" (Timeout: 10)", "(no output)")
		for _, bad := range []string{"1 │", "Parameters", "Result"} {
			require.Thatf(t, !strings.Contains(plain, bad), "unwanted %q: %s", bad, plain)
		}
		require.That(t, ansi.StringWidth(rows[1]) == ansi.StringWidth(command+" (Timeout: 10)")+4, "bash frame did not shrink to command width")
	}
	detail := bashDetailRows(item, testTheme(), 100)
	require.That(t, strings.Contains(detail[0], paint("(Timeout: 10)", visualDim(testTheme()))), "parameters are not dim-colored on the command row")
	for _, width := range []int{1, 8, 20, 40} {
		checkWidth(t, strings.Join(bashDetailRows(item, testTheme(), width), "\n"), width)
	}
	item = visualItem("bash", map[string]any{"command": "pwd"}, nil, "")
	plain := ansi.Strip(strings.Join(bashDetailRows(item, testTheme(), 80), "\n"))
	require.That(t, plain == "pwd\n\n(no output)", plain)
}

func TestBashOutputHeadLimit(t *testing.T) {
	for _, output := range []string{strings.Repeat("line\n", 20) + "HIDDEN_TAIL", strings.Repeat("界", 300) + "HIDDEN_TAIL"} {
		item := visualItem("bash", map[string]any{"command": "echo test"}, nil, output)
		rows := bashDetailRows(item, testTheme(), 30)
		plain := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, !strings.Contains(plain, "HIDDEN_TAIL") && strings.Contains(plain, "… (truncated)"), plain)
		require.Thatf(t, len(rows) <= 2+bashOutputRows+1, "too many output rows: %d", len(rows))
		require.That(t, item.Text == output, "saved output was changed")
	}
	item := visualItem("bash", map[string]any{"command": "echo test"}, nil, strings.Repeat("line\n", bashOutputRows))
	require.That(t, !strings.Contains(strings.Join(bashDetailRows(item, testTheme(), 30), "\n"), "truncated"), "exactly eight lines marked truncated")
	for _, width := range []int{1, 2, 4, 8, 20, 40} {
		checkWidth(t, strings.Join(toolBody(item, testTheme(), Options{ExpandTools: true}, width), "\n"), width)
	}
}

func codemodeFixture() view.Item {
	return view.Item{ID: "cm1", Role: "tool", ToolName: "codemode", HasResult: true, EstimatedTokens: 5400,
		Arguments: json.RawMessage(`{"code":"const r = await tools.read({path: \"src/main.go\"});\ntext(r);"}`),
		Details:   json.RawMessage(`{"calls":[{"id":0,"name":"read","args":"{\"path\":\"src/main.go\",\"offset\":1}","status":"ok","durationMs":409},{"id":1,"name":"bash","args":"{\"command\":\"pwd\"}","status":"running"}],"execution":{"internal":"not a display dump"}}`),
		Text:      "Script completed\nWall time 0.5 seconds\nOutput:\n\nUSER_RETURNED_TEXT"}
}
func TestCodemodeScreenshotTraceAndTitle(t *testing.T) {
	item := codemodeFixture()
	theme := testTheme()
	rows := toolBody(item, theme, Options{ExpandTools: true}, 100)
	raw := strings.Join(rows, "\n")
	plain := ansi.Strip(raw)
	mustHave(t, plain, "┌─ codemode ≈5.4k tok", "const r = await tools.read", "text(r);", "✓ read", "path: src/main.go", "offset: 1", "409ms", "○ bash", "USER_RETURNED_TEXT")
	for _, bad := range []string{"JavaScript", "Metadata", "\nResult\n", "Script completed", "1 │", "\"calls\":", "not a display dump", "codemode · result"} {
		require.Thatf(t, !strings.Contains(plain, bad), "generic/protocol presentation leaked %q", bad)
	}
	require.That(t, strings.Contains(rows[1], tokenBadge(5400, theme)), "token title lost deliberate badge color")
	require.That(t, strings.Contains(raw, paint("read", theme.Accent)) && strings.Contains(raw, paint("✓", theme.Success)), "call name/status colors missing")
	require.That(t, len(toolBody(item, theme, Options{}, 100)) == 1, "collapsed invocation changed")
	ordinary := item
	ordinary.ToolName = "read"
	ordinary.Text = "hello"
	require.That(t, strings.Contains(ansi.Strip(strings.Join(toolBody(ordinary, theme, Options{ExpandTools: true}, 100), "\n")), "╭─ read "), "non-codemode frame changed")
}
func TestCodemodeErrorsPartialAndReturnedStructures(t *testing.T) {
	item := codemodeFixture()
	item.Running = true
	item.Error = true
	item.Details = json.RawMessage(`{"calls":[{"name":"edit","args":"{\"path\":\"x.go\"}","status":"error","durationMs":1200,"error":"missing old text\nsecond line"},{"name":"model","args":"small","status":"cancelled","cost":0.00012}],"fullOutputPath":"/tmp/saved-output.txt"}`)
	item.Text = "Script failed\nWall time 1.2 seconds\nOutput:\n{\"records\":[{\"name\":\"kept-value\"}]}"
	plain := ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
	mustHave(t, plain, "✗ edit", "1.2s", "missing old text", "second line", "⊘ model", "$0.00012", "kept-value", "Script failed", "/tmp/saved-output.txt")
	require.That(t, !strings.Contains(plain, `{"records":`), "returned JSON was dumped instead of structured")
	item.Details = nil
	item.Text = "partial explicit output"
	item.Error = false
	plain = ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
	require.That(t, strings.Contains(plain, "partial explicit output") && strings.Contains(plain, "○ Running"), "partial output hidden")
	item.Arguments = json.RawMessage(`{"code":"await tools.read({path:'not-a-trace'});"}`)
	item.Running = false
	item.Text = ""
	plain = ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
	require.That(t, !strings.Contains(plain, "✓ read"), "invented internal call from source")
	item.Details = json.RawMessage(`{"calls":[{"name":"read","args":"{\"path\":...","status":"running"},null]}`)
	plain = ansi.Strip(strings.Join(toolDetailRows(item, testTheme(), 80), "\n"))
	require.That(t, strings.Contains(plain, "incomplete preview") && strings.Contains(plain, "entry unavailable"), "malformed trace not explained")
}
func TestCodemodeWidthsAndTerminalSafety(t *testing.T) {
	item := codemodeFixture()
	source := "const 界 = '👩‍💻';\n\ttext(界);\x1b]52;c;ATTACK\x07"
	item.Arguments, _ = json.Marshal(map[string]string{"code": source})
	item.Details, _ = json.Marshal(map[string]any{"calls": []any{map[string]any{"name": "read\x1b[2J", "args": "{\"path\":\"中文.go\"}", "status": "error", "durationMs": 409, "error": "bad\x1b]0;ATTACK\x07"}}})
	for width := 1; width <= 132; width++ {
		body := strings.Join(toolBody(item, testTheme(), Options{ExpandTools: true}, width), "\n")
		checkWidth(t, body, width)
		require.Thatf(t, !strings.Contains(body, "ATTACK") && !strings.Contains(body, "\x1b]") && !strings.Contains(body, "\x1b[2J"), "hostile terminal command leaked at width %d", width)
		require.That(t, !strings.Contains(body, "\x1b[48;"), "background fill")
	}
}

func TestFileChangeResults(t *testing.T) {
	theme := testTheme()
	item := view.Item{ID: "f", Role: "tool", ToolName: "fileChange", HasResult: true, Text: "Completed · 3 files", Details: json.RawMessage(`{"status":"completed","summary":true,"future":"kept"}`), Arguments: json.RawMessage(`[
		{"path":"new.md","kind":{"type":"add"},"diff":"+ real content\n12 words\n"},
		{"path":"old.go","kind":{"type":"update","move_path":"new.go"},"diff":"@@ -5 +5 @@\n-old\n+new\n\nMoved to: new.go"},
		{"path":"gone","kind":{"type":"delete"},"diff":"- real content\n\u001b]52;c;payload\u0007safe"}
	]`)}
	require.That(t, toolActivityDefaultExpanded(item) && changeTool(toolShortName(item.ToolName)) && strings.Contains(toolPreview(item), "new.md"), "fileChange folding")
	rows := func(full bool, width int) string {
		t.Helper()
		var got []string
		if full {
			got = ToolResultRows(item, theme, width)
		} else {
			got = toolBody(item, theme, Options{ExpandTools: true}, width)
		}
		checkRowsWidth(t, got, width)
		text := ansi.Strip(strings.Join(got, "\n"))
		require.That(t, !strings.Contains(text, "payload") && !strings.Contains(text, "Moved to:") && !strings.Contains(text, "Completed · 3 files"), text)
		return text
	}
	for _, full := range []bool{false, true} {
		for _, w := range []int{1, 9, 27, 80} {
			text := rows(full, w)
			if w != 80 {
				continue
			}
			mustHave(t, text, "Changes applied", "Add · new.md", "+2 −0", "+ real content", "12 words", "Move · old.go → new.go", "+1 −1", "Delete · gone", "- real content", "safe")
			require.That(t, strings.Contains(text, "kept") == full, "unrecognized metadata should survive in the inspector")
		}
	}
	item.Error = true
	item.Details = json.RawMessage(`{"status":"declined"}`)
	item.Text = "explicit error"
	theme.Language = i18n.Chinese
	for _, full := range []bool{false, true} {
		text := rows(full, 80)
		require.That(t, strings.Contains(text, "已拒绝") && strings.Contains(text, "explicit error") && !strings.Contains(text, "已应用") && strings.Contains(text, "12 words") == full, text)
	}
	item.Arguments = json.RawMessage(`[{"path":"legacy","diff":"-before\n+after"}]`)
	item.Details = nil
	item.Text, item.Error = "", false
	require.That(t, strings.Contains(rows(true, 80), "legacy  +1 −1") && strings.Contains(rows(false, 80), "after"), "legacy path + diff")
	item.Running, item.HasResult = true, false
	item.Arguments = json.RawMessage("[]")
	item.Details = json.RawMessage(`{"deferred":true}`)
	require.That(t, strings.Contains(rows(true, 80), "大补丁") && strings.Contains(rows(false, 80), "预览"), "large live patch")
}

func TestResultTablesAndNarrowFallback(t *testing.T) {
	for _, name := range []string{"unknown", "mcp.inventory.list"} {
		item := visualItem(name, nil, nil, `[{"name":"東京","count":2},{"name":"Paris","count":3}]`)
		wide := ansi.Strip(visualText(item, 80))
		mustContainVisual(t, wide, "Count", "Name", "東京", "Paris", "─┼─")
		for _, width := range []int{1, 5, 12, 20, 80} {
			rendered := visualText(item, width)
			checkWidth(t, rendered, width)
		}
		narrow := ansi.Strip(visualText(item, 12))
		require.Thatf(t, !strings.Contains(narrow, "─┼─"), "table did not fall back: %s", narrow)
		mustContainVisual(t, strings.Join(strings.Fields(narrow), ""), "Paris", "東京")
	}
}

func TestResultTableLosslessFallbacks(t *testing.T) {
	for _, payload := range []string{
		`[{"a":1,"b":"line\nbreak"},{"a":2,"b":"plain"}]`,
		`[{"a":1,"b":{"nested":true}},{"a":2,"b":{}}]`,
		`[{"a":1,"b":2},{"a":3,"c":4}]`,
		`[{"data":"SECRET","mimeType":"image/png"},{"data":"SECRET","mimeType":"image/png"}]`,
	} {
		text := ansi.Strip(visualText(visualItem("mcp.any", nil, nil, payload), 100))
		require.Thatf(t, !strings.Contains(text, "─┼─") && !strings.Contains(text, "SECRET"), "unsafe table: %s", text)
	}
	item := visualItem("mcp.any", nil, nil, `[{"name":"\u001b]52;c;SECRET\u0007safe","ok":true},{"name":"normal","ok":false}]`)
	text := visualText(item, 100)
	require.That(t, !strings.Contains(text, "\x1b]52"), "untrusted terminal control retained")
	malformed := visualItem("unknown", nil, nil, `{"unfinished":`)
	mustContainVisual(t, visualText(malformed, 80), `{"unfinished":`)
}

func TestUsefulResultSynopsis(t *testing.T) {
	cases := []struct {
		item view.Item
		want string
	}{
		{visualItem("mcp.any", nil, nil, `{"count":12,"items":[1,2]}`), "Count: 12 · Items: 2 items"},
		{visualItem("mcp.any", nil, nil, "first\nsecond\nthird"), "first · 3 lines"},
		{visualItem("mcp.any", nil, nil, ""), "Empty result"},
		{view.Item{ToolName: "unknown", Running: true}, "Waiting for output"},
		{view.Item{ToolName: "unknown", Error: true}, "Failed · no error output"},
		{visualItem("mcp.any", nil, nil, `{"data":"SECRET","mimeType":"image/png"}`), "Image attachment · image/png"},
	}
	for _, tc := range cases {
		preview := toolPreview(tc.item)
		require.Thatf(t, strings.Contains(preview, tc.want) && !strings.Contains(preview, "SECRET"), "preview %q, want %q", preview, tc.want)
	}
	failed := visualItem("edit", map[string]any{"path": "x.go", "oldText": "a", "newText": "b"}, nil, `{"error":"denied","status":"failed"}`)
	failed.Error = true
	mustContainVisual(t, toolPreview(failed), "denied")
	failed.Text = ""
	mustContainVisual(t, toolPreview(failed), "Failed · no error output")
}

// Keep the previous concatenating implementation as a small-input oracle for
// exact ANSI, blank-line and trailing-newline behavior, not as production code.
func concatenatedHighlight(source, path, language string, theme config.Theme) []string {
	source = cleanCode(source)
	lexer := lexers.Get(language)
	if language == "" {
		lexer = lexers.Match(filepath.Base(path))
	}
	if lexer == nil || len(source) > 256<<10 {
		return strings.Split(source, "\n")
	}
	iterator, err := chroma.Coalesce(lexer).Tokenise(nil, source)
	if err != nil {
		return strings.Split(source, "\n")
	}
	rows := []string{""}
	for token := iterator(); token != chroma.EOF; token = iterator() {
		for i, part := range strings.Split(token.Value, "\n") {
			if i > 0 {
				rows = append(rows, "")
			}
			rows[len(rows)-1] += paint(part, visualTokenColor(token.Type, theme))
		}
	}
	return rows
}

func visualTokenColor(t chroma.TokenType, theme config.Theme) string {
	switch {
	case t.InCategory(chroma.Comment):
		return visualDim(theme)
	case t.InCategory(chroma.Keyword):
		return theme.Warning
	case t.InSubCategory(chroma.LiteralString):
		return theme.Success
	case t.InSubCategory(chroma.LiteralNumber), t == chroma.NameFunction, t == chroma.NameClass, t == chroma.NameBuiltin:
		return theme.Accent
	default:
		return theme.Text
	}
}

func TestHighlightBuilderPreservesOutput(t *testing.T) {
	for _, tc := range []struct{ source, path, language string }{
		{"", "empty.go", ""},
		{"\n\n", "empty.js", ""},
		{"const x = 1;\n\n// 中文 e\u0301 👩‍💻\nconsole.log(x);\n", "code.js", ""},
		{"def f(x):\r\n\treturn x + 1\r\n", "", "python"},
		{strings.Repeat("x+=1;", 400), "code.js", ""},
		{"plain\n\ntext\n", "unknown.extension", ""},
		{strings.Repeat("a", 256<<10+1), "large.js", ""},
	} {
		got := highlightedLines(tc.source, tc.path, tc.language, testTheme())
		want := concatenatedHighlight(tc.source, tc.path, tc.language, testTheme())
		require.Thatf(t, reflect.DeepEqual(got, want), "highlight output changed for path=%q language=%q length=%d", tc.path, tc.language, len(tc.source))
	}
}

func BenchmarkHighlightSingleLine(b *testing.B) {
	for _, size := range []int{2048, 8192, 32768} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			source := strings.Repeat("x+=1;", size/5)
			b.SetBytes(int64(len(source)))
			b.ReportAllocs()
			for b.Loop() {
				require.That(b, len(highlightedLines(source, "code.js", "", testTheme())) == 1, "unexpected line break")
			}
		})
	}
}

func BenchmarkWrittenGridLarge(b *testing.B) {
	source := strings.Repeat("export function compute(x: number): number { return x * 2 + 1; }\n", 2500)
	theme := testTheme()
	b.SetBytes(int64(len(source)))
	b.ReportAllocs()
	for b.Loop() {
		rows := writtenGrid(source, "src/large.ts", 100, theme)
		require.That(b, len(rows) > 0, "empty writtenGrid")
	}
}

func BenchmarkGenericToolRowsLarge(b *testing.B) {
	var records []map[string]any
	for i := range 4000 {
		records = append(records, map[string]any{"id": i, "path": fmt.Sprintf("src/pkg/file_%d.go", i), "status": "ok"})
	}
	payload, _ := json.Marshal(records)
	args, _ := json.Marshal(map[string]any{"query": "needle", "content": strings.Repeat("line of input text\n", 4000)})
	b.Run("json_table", func(b *testing.B) {
		item := view.Item{Role: "tool", ToolName: "mcp.search", Arguments: args, Text: string(payload), HasResult: true}
		theme := testTheme()
		b.ReportAllocs()
		for b.Loop() {
			rows := genericToolRows(item, theme, 100)
			require.That(b, len(rows) > 0, "empty genericToolRows")
		}
	})
	b.Run("plain_text", func(b *testing.B) {
		text := strings.Repeat("matching line of output with details\n", 10000)
		item := view.Item{Role: "tool", ToolName: "mcp.grep", Arguments: args, Text: text, HasResult: true}
		theme := testTheme()
		b.ReportAllocs()
		for b.Loop() {
			rows := genericToolRows(item, theme, 100)
			require.That(b, len(rows) > 0, "empty genericToolRows")
		}
	})
}

func TestCodeTabStopsIgnoreControlSequences(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"\x1b[31mA\x1b[0m\tB", "A   B"},
		{"中\t界\tX\r\n\te\u0301\t", "中  界  X\n    e\u0301   "},
		{"\x1b]8;;https://example.test\aabc\x1b]8;;\a\tX", "abc X"},
	} {
		got := cleanCode(tc.source)
		require.Thatf(t, got == tc.want, "cleanCode(%q) = %q, want %q", tc.source, got, tc.want)
	}
}

func TestWrittenGridBoundedSuffixPreservesCountAndNumbers(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&b, "func line%d() int { return %d }\n", i, i)
	}
	rows := writtenGrid(b.String(), "big.go", 100, testTheme())
	require.That(t, len(rows) == 12, len(rows))
	require.That(t, strings.Contains(ansi.Strip(rows[1]), "490 earlier lines hidden"), rows[1])
	require.That(t, strings.Contains(ansi.Strip(rows[2]), "491") && strings.Contains(ansi.Strip(rows[2]), "line491"), rows[2])
	require.That(t, strings.Contains(ansi.Strip(rows[11]), "500") && strings.Contains(ansi.Strip(rows[11]), "line500"), rows[11])

	// Oversized tail lines (>32 KiB within last 10 lines) still render without panicking.
	hugeTail := strings.Repeat("a", 40<<10) + "\n" + strings.Repeat("b", 40<<10)
	hugeRows := writtenGrid(hugeTail, "min.js", 80, testTheme())
	require.That(t, len(hugeRows) == 3, len(hugeRows))
}

func TestGenericToolRowsRowBudgetBoundary(t *testing.T) {
	th := testTheme()
	// Exact 8 lines: not truncated.
	eight := strings.Join([]string{"1", "2", "3", "4", "5", "6", "7", "8"}, "\n")
	rows := genericToolRows(view.Item{Role: "tool", ToolName: "custom", Text: eight, HasResult: true}, th, 80)
	require.That(t, len(rows) == 8 && !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "truncated"), rows)

	// 9 lines: truncated.
	nine := eight + "\n9"
	rows = genericToolRows(view.Item{Role: "tool", ToolName: "custom", Text: nine, HasResult: true}, th, 80)
	require.That(t, len(rows) == 9 && strings.Contains(ansi.Strip(rows[8]), "truncated"), rows)

	// Table exact 6 data rows (+ header + separator = 8): not truncated; 7 data rows: truncated.
	makeTable := func(n int) string {
		recs := make([]map[string]any, n)
		for i := range n {
			recs[i] = map[string]any{"id": i + 1, "name": fmt.Sprintf("item-%d", i+1)}
		}
		b, _ := json.Marshal(recs)
		return string(b)
	}
	rows = genericToolRows(view.Item{Role: "tool", ToolName: "custom", Text: makeTable(6), HasResult: true}, th, 80)
	require.That(t, len(rows) == 8 && !strings.Contains(ansi.Strip(strings.Join(rows, "\n")), "truncated"), rows)
	rows = genericToolRows(view.Item{Role: "tool", ToolName: "custom", Text: makeTable(7), HasResult: true}, th, 80)
	require.That(t, len(rows) == 9 && strings.Contains(ansi.Strip(rows[8]), "truncated"), rows)
}
