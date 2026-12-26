package render

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func plainDetail(item view.Item, theme config.Theme, width int) string {
	return ansi.Strip(strings.Join(nativeToolRows(item, theme, width), "\n"))
}

func TestDedicatedDispatchAndAliases(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, args, details, text, want string
	}{
		{"functions.READ", `{"path":"a.go","offset":7}`, `{}`, "source", "7 │ source"},
		{"write", `{"path":"b.go","content":"saved source"}`, `{}`, "", "written b.go"},
		{"edit", `{"path":"c.go"}`, `{"diff":"-old\n+new"}`, "", "Diff · +1 −1"},
		{"bash", `{"command":"pwd"}`, `{"exitCode":0}`, "output", "$ Command"},
		{"shell", `{"cmd":"pwd"}`, `{}`, "output", "$ Command"},
		{"powershell", `{"script":"Get-Location"}`, `{}`, "output", "PS> Command"},
		{"codemode", `{"code":"await tools.read({})"}`, `{}`, "", "› Script"},
		{"future_tool", `{}`, `{"unknown":["retained"]}`, `{"answer":42}`, "Result\nanswer: 42"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := view.Item{ToolName: tt.name, Arguments: json.RawMessage(tt.args), Details: json.RawMessage(tt.details), Text: tt.text, HasResult: true}
			rows := nativeToolRows(item, config.Theme{}, 40)
			text := ansi.Strip(strings.Join(rows, "\n"))
			require.Thatf(t, strings.Contains(text, tt.want), "missing %q in %s", tt.want, text)
			require.That(t, reflect.DeepEqual(rows, nativeToolRows(item, config.Theme{}, 40)) && string(item.Arguments) == tt.args && string(item.Details) == tt.details, "rendering mutated input or retained per-call state")
			require.That(t, tt.name != "future_tool" || strings.Contains(text, "retained"), "unknown detail lost")
		})
	}
}

func TestDetailPlaceholders(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		item          view.Item
		want, without string
	}{
		{view.Item{ToolName: "read"}, "waiting for result", ""},
		{view.Item{ToolName: "read", HasResult: true}, "empty result", "waiting"},
		{view.Item{ToolName: "edit"}, "waiting for changes", ""},
		{view.Item{ToolName: "write", Arguments: json.RawMessage(`{"content":""}`)}, "0 lines · 0 B", ""},
		{view.Item{ToolName: "write", Arguments: json.RawMessage(`{}`)}, "waiting for content", ""},
	} {
		text := plainDetail(tt.item, config.Theme{}, 40)
		require.Thatf(t, strings.Contains(text, tt.want) && (tt.without == "" || !strings.Contains(text, tt.without)), "%+v: %s", tt.item, text)
	}
}

func TestSharedFailureAndMetadataFallback(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "write", Error: true, Arguments: json.RawMessage(`{"path":"a.go","content":"not written"}`), Text: "permission denied", Details: json.RawMessage(`["future metadata"]`)}
	text := plainDetail(item, config.Theme{}, 60)
	require.That(t, strings.HasPrefix(text, "Tool failed\npermission denied") && !(strings.Contains(text, "not written")) && strings.Contains(text, "future metadata"), text)
	for _, raw := range []string{`{"a":`, `{} {}`, `not json`} {
		_, ok := decodeToolJSON([]byte(raw))
		require.Thatf(t, !ok, "accepted invalid result JSON: %s", raw)
	}
}

func TestCommandStatusAndExitColors(t *testing.T) {
	t.Parallel()
	theme := config.Theme{Success: "#00ff00", Error: "#ff0000", Muted: "#888888"}
	for _, tc := range []struct{ exit, color, suffix string }{
		{"0", theme.Success, "Exit code · 0"},
		{"2", theme.Error, "Exit code · 2"},
		{"null", theme.Muted, "Exit code · —"},
	} {
		item := view.Item{ToolName: "bash", HasResult: true, Arguments: json.RawMessage(`{"command":"printf output"}`), Details: json.RawMessage(`{"exitCode":` + tc.exit + `,"future":"kept"}`), Text: "first\n\n  last  "}
		rows := nativeToolRows(item, theme, 30)
		wantSeq := foreground(tc.color).String()
		colored := false
		for _, row := range rows {
			if strings.HasSuffix(ansi.Strip(row), tc.suffix) && strings.Contains(row, wantSeq) {
				colored = true
			}
		}
		text := ansi.Strip(strings.Join(rows, "\n"))
		require.That(t, colored && strings.HasPrefix(text, "$ Command\n") && strings.Contains(text, "■ Finished") && strings.Contains(text, "Output\nfirst\n\n  last  ") && strings.Contains(text, "future: kept"), text)
	}
}

func TestExecutionDetailsWidthAndFullContent(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("中文🙂result ", 25) + "END"
	for _, name := range []string{"bash", "shell", "powershell", "codemode"} {
		for _, width := range []int{20, 30, 40, 60} {
			args, _ := json.Marshal(map[string]any{"command": long, "code": long, "timeout": 10, "cwd": "中文目录", "future": "FUTURE"})
			item := view.Item{ToolName: name, HasResult: true, Arguments: args, Text: long + "\n\n  REAL BLANK LINE\n", Details: json.RawMessage(`{"futureDetails":"DETAIL_END"}`)}
			rows := nativeToolRows(item, config.Theme{}, width)
			var plain []string
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "%s width %d: %q", name, width, row)
				plain = append(plain, ansi.Strip(row))
			}
			text := strings.Join(plain, "\n")
			joined := strings.Join(plain, "")
			require.Thatf(t, strings.Contains(text, "\n\n  REAL BLANK LINE\n") && strings.Contains(joined, "REAL BLANK LINE") && strings.Contains(text, "FUTURE") && strings.Contains(joined, "DETAIL_END"), "%s width %d lost content: %s", name, width, text)
		}
	}
}

func TestCommandStreamingAndFailure(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "powershell", Running: true, Arguments: json.RawMessage(`{"script":"Get-Location"}`), Text: "partial"}
	text := plainDetail(item, config.Theme{}, 30)
	require.That(t, strings.Contains(text, "Running") && !strings.Contains(text, "Finished") && strings.Contains(text, "PS> Command") && strings.Contains(text, "Get-Location"), text)
	item.Error, item.HasResult, item.Running = true, true, false
	item.Details = json.RawMessage(`{"exitCode":7}`)
	text = plainDetail(item, config.Theme{}, 30)
	require.That(t, strings.HasPrefix(text, "Tool failed\npartial") && !strings.Contains(text, "Finished") && strings.Contains(text, "✗ Exit code · 7") && strings.Contains(text, "PS> Command"), text)
}

func TestReadDetailContentHierarchy(t *testing.T) {
	t.Parallel()
	source := "第一行\n\n末行🙂\n"
	args, _ := json.Marshal(map[string]any{"path": "目录/文件.go", "offset": 7})
	details, _ := json.Marshal(map[string]any{"truncation": map[string]any{"content": source, "truncated": true}, "future": "KEEP"})
	item := view.Item{ToolName: "read", Arguments: args, Details: details, Text: source + "\n[Showing lines 7–9. Use offset=10 to continue.]", HasResult: true}
	for _, width := range []int{1, 20, 60} {
		rows := nativeToolRows(item, config.Theme{}, width)
		for _, row := range rows {
			require.Thatf(t, ansi.StringWidth(row) <= width, "width %d overflow: %q", width, row)
		}
		joined := ansi.Strip(strings.Join(rows, ""))
		text := ansi.Strip(strings.Join(rows, "\n"))
		if width >= 40 {
			for _, want := range []string{"File · 目录/文件.go · from line 7", "Content", "Lines 7–9", "7 │ 第一行", "9 │ 末行🙂", "Read notice", "Use offset=10", "future: KEEP"} {
				require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
			}
			require.Thatf(t, strings.Count(text, "第一行") == 1, "source duplicated: %s", text)
		} else {
			require.That(t, strings.Contains(joined, "KEEP") && strings.Contains(joined, "offset=10"), text)
		}
	}
}

func TestReadDetailImageMatchesTranscript(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"[image]", "Read image file [image/png]"} {
		text := plainDetail(view.Item{ToolName: "read", Text: source, HasResult: true, Details: json.RawMessage(`{"future":"KEEP"}`)}, config.Theme{}, 40)
		require.That(t, strings.Contains(text, "Image attachment") && strings.Contains(text, source) && strings.Contains(text, "future: KEEP") && !strings.Contains(text, "1 │"), text)
	}
}

func TestWriteDetailPreviewAndCompletion(t *testing.T) {
	t.Parallel()
	content := "中文🙂\n\n" + strings.Repeat("long source ", 20) + "END\n"
	args, _ := json.Marshal(map[string]any{"path": "长路径/source.go", "content": content})
	theme := config.Theme{Muted: "#888888", Warning: "#ffaa00", Success: "#00ff00"}
	item := view.Item{ToolName: "write", Arguments: args, Details: json.RawMessage(`{"unknown":"PRESERVED"}`), Running: true}
	for _, done := range []bool{false, true} {
		item.Running = !done
		item.HasResult = done
		rows := nativeToolRows(item, theme, 40)
		text := ansi.Strip(strings.Join(rows, "\n"))
		joined := ansi.Strip(strings.Join(rows, ""))
		require.That(t, strings.Contains(joined, "END") && strings.Contains(text, "3 lines") && strings.Contains(text, "Content") && strings.Contains(text, "unknown: PRESERVED"), text)
		wantColor := theme.Warning
		if done {
			wantColor = theme.Success
			require.That(t, strings.Contains(text, "✓ written 长路径/source.go") && !strings.Contains(text, "preview"), text)
		} else {
			require.That(t, strings.Contains(text, "◌ writing 长路径/source.go") && strings.Contains(text, "preview"), text)
		}
		require.That(t, strings.Contains(rows[0], foreground(wantColor).String()), "wrong status color")
	}
}

func TestWriteDetailGridWrapsWithoutTranscriptTailLimit(t *testing.T) {
	t.Parallel()
	source := strings.Repeat("中文🙂 retained\n", 35) + "LAST"
	args, _ := json.Marshal(map[string]any{"path": "source.go", "content": source})
	theme := config.Theme{Warning: "#ffaa00", Success: "#00ff00"}
	for _, width := range []int{1, 9, 10, 20, 60} {
		for _, complete := range []bool{false, true} {
			rows := nativeToolRows(view.Item{ToolName: "write", Arguments: args, HasResult: complete, Running: !complete}, theme, width)
			for _, row := range rows {
				require.Thatf(t, ansi.StringWidth(row) <= width, "width %d overflow: %q", width, row)
			}
			text := ansi.Strip(strings.Join(rows, "\n"))
			var stripped strings.Builder
			for _, row := range rows {
				plain := ansi.Strip(row)
				if _, after, ok := strings.Cut(plain, "│ "); ok {
					plain = after
				}
				stripped.WriteString(plain)
			}
			require.Thatf(t, strings.Contains(stripped.String(), "LAST"), "width %d dropped tail:\n%s", width, text)
			if width >= 10 {
				wantSeq := foreground(Variant(complete, theme.Success, theme.Warning)).String()
				hasRail := false
				for _, row := range rows {
					if strings.HasPrefix(ansi.Strip(row), "▌ ") && strings.Contains(row, wantSeq) {
						hasRail = true
					}
				}
				require.Thatf(t, hasRail, "missing colored rail at width %d", width)
			} else {
				require.That(t, !strings.Contains(text, "▌ "), "narrow viewport spent source cells on rail")
			}
		}
	}
}

func TestEditDetailRecordedAndPreviewHierarchy(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "edit", HasResult: true, Arguments: json.RawMessage(`{"path":"file.go","edits":[{"oldText":"before\n\n","newText":"after\n"},{"oldText":"","newText":"插入🙂"}]}`)}
	text := plainDetail(item, config.Theme{}, 50)
	for _, want := range []string{"File · file.go", "Replacement preview · not a recorded diff", "Replacement 1", "− old · 2 source lines", "+ new · 1 source lines", "Replacement 2", "− old · 0 source lines", "插入🙂"} {
		require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
	}
	item.Details = json.RawMessage(`{"diff":"-10 before\n+10 after","firstChangedLine":10,"future":{"note":"KEEP"}}`)
	text = plainDetail(item, config.Theme{}, 50)
	for _, want := range []string{"✓ Changes recorded", "Diff · +1 −1", "firstChangedLine: 10", "note: KEEP"} {
		require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
	}
	require.That(t, !strings.Contains(text, "Replacement preview") && strings.Count(text, "-10 before") == 1, text)
	item.Running = true
	text = plainDetail(item, config.Theme{}, 50)
	require.That(t, strings.Contains(text, "completion not confirmed") && !strings.Contains(text, "Changes recorded"), text)
}

func TestEditDetailUnifiedRailsAndHunkColors(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n--- removed source\n+++ 中文🙂 added source\n unchanged\n\n\\ No newline at end of file"
	theme := config.Theme{Text: "#dddddd", Muted: "#888888", Accent: "#5599ff", Success: "#00ff00", Error: "#ff0000"}
	for _, width := range []int{10, 20, 60} {
		v := toolDetailRenderer{theme: theme, width: width}
		v.editDiff(diff)
		var content strings.Builder
		var plainRows []string
		for _, row := range v.rows {
			require.Thatf(t, ansi.StringWidth(row) <= width, "width=%d overflow=%q", width, row)
			plain := ansi.Strip(row)
			plainRows = append(plainRows, plain)
			require.Thatf(t, strings.HasPrefix(plain, "│ "), "missing continuation rail: %q", plain)
			content.WriteString(ansi.Cut(plain, 2, ansi.StringWidth(plain)))
			if width >= 40 {
				switch plain[len("│ "):] {
				case "--- a/x", "+++ b/x":
					require.That(t, strings.Contains(row, foreground(theme.Accent).String()), row)
				case "--- removed source":
					require.That(t, strings.Contains(row, foreground(theme.Error).String()), row)
				case "+++ 中文🙂 added source":
					require.That(t, strings.Contains(row, foreground(theme.Success).String()), row)
				}
			}
		}
		require.Thatf(t, content.String() == strings.ReplaceAll(diff, "\n", ""), "source changed during wrapping: %q", content.String())
		require.That(t, strings.Contains(strings.Join(plainRows, "\n"), "\n│ \n"), "real empty line disappeared")
	}
}

func TestEditDetailPreviewRailsPreserveFullSource(t *testing.T) {
	t.Parallel()
	oldSource, newSource := "old\n\n"+strings.Repeat("old tail\n", 30), "中文🙂 new\n"
	args, _ := json.Marshal(map[string]any{"path": "source.go", "oldText": oldSource, "newText": newSource})
	text := plainDetail(view.Item{ToolName: "edit", Arguments: args}, config.Theme{}, 50)
	require.That(t, strings.Contains(text, "▌ ") && strings.Contains(text, "中文🙂 new") && strings.Contains(text, "32 │ old tail") && strings.Contains(text, "relative to each replacement"), text)
}

func TestCodemodeCallHierarchyAndUnknownFields(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "codemode", Running: true, Arguments: json.RawMessage(`{"code":"await tools.read({path: '中文.go'})"}`), Details: json.RawMessage(`{"calls":[{"id":9,"name":"read","status":"running","durationMs":12.5,"args":"{\"path\":\"中文.go\",\"offset\":3}","result":{"text":"COMPLETE_RESULT"},"future":{"deep":["retained"]}},{"name":"bash","status":"error","error":"first\nsecond","args":"plain text"}],"other":"kept"}`), Text: "partial\n\n  output"}
	theme := config.Theme{Warning: "#ffaa00", Error: "#ff0000"}
	rows := nativeToolRows(item, theme, 60)
	text := ansi.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{"Running script", "Script", "Tool calls", "#1 · read · ⋯ running", "durationMs: 12.5 ms", "Arguments\noffset: 3\npath: 中文.go", "COMPLETE_RESULT", "deep", "retained", "id: 9", "#2 · bash · ✗ error", "Error\nfirst\nsecond", "plain text", "other: kept", "partial\n\n  output"} {
		require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
	}
	require.That(t, !strings.Contains(text, "Script finished"), text)
}

func TestCodemodeEnvelopePreservesOutputAndExactCallMetadata(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "codemode", HasResult: true,
		Arguments: json.RawMessage(`{"code":"console.log('x')","future":{"full":"kept"}}`),
		Details:   json.RawMessage(`{"calls":[{"name":"read","status":"ok","cost":0.000000000000123456789,"durationMs":123.456789,"args":"{\"id\":9007199254740993}"}]}`),
		Text:      "Script completed\nWall time 1.234 seconds\nOutput:\n\n  FIRST\n\nLAST  \n"}
	text := plainDetail(item, config.Theme{}, 60)
	for _, want := range []string{"› Script", "Parameters", "full: kept", "✓ Script completed", "Wall time · 1.234 seconds", "Tool calls · 1", "cost: $0.000000000000123456789", "durationMs: 123.456789 ms", "id: 9007199254740993", "Output\n\n  FIRST\n\nLAST  \n"} {
		require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
	}
	require.Thatf(t, !strings.Contains(text, "Output:") && strings.Count(text, "Script completed") == 1, "executor envelope duplicated: %s", text)
	item.Text = "Script completed\nWall time unknown seconds\nOutput:\nkept"
	got := plainDetail(item, config.Theme{}, 60)
	require.That(t, strings.Contains(got, item.Text), got)
}

func TestCodemodePreservesUnexpectedCallValues(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "codemode", HasResult: true, Details: json.RawMessage(`{"calls":[null,{"name":"future","status":{"new":"state"},"durationMs":{"unknown":true},"args":"001","result":"{not json}","error":{"code":99}}]}`)}
	text := plainDetail(item, config.Theme{}, 60)
	for _, want := range []string{"Script finished", "—", "new: state", "durationMs", "unknown: yes", "Arguments\n001", "Result\n{not json}", "Error\ncode: 99"} {
		require.Thatf(t, strings.Contains(text, want), "missing %q: %s", want, text)
	}
}

func TestGenericStructuredResultsAndDetails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, details, want string }{
		{`42`, `{"extra":"retained"}`, "Result\n42\nDetails\nextra: retained"},
		{`"hello"`, `{}`, "Result\nhello"},
		{`[1,"two",{"nested":"three"}]`, `{}`, "• 1\n• two\n#3\n  nested: three"},
		{`{"x":{"y":"value"}}`, `{}`, "x\n  y: value"},
	} {
		got := plainDetail(view.Item{ToolName: "plugin", Text: tc.input, Details: json.RawMessage(tc.details)}, config.Theme{}, 80)
		require.Thatf(t, strings.Contains(got, tc.want), "%s: got %q; want %q", tc.input, got, tc.want)
	}
	item := view.Item{ToolName: "plugin", Text: `{"answer":42,"nested":{"x":"keep"}}`, Details: json.RawMessage(`{"answer":42,"nested":{"x":"keep"}}`)}
	got := plainDetail(item, config.Theme{}, 80)
	require.That(t, strings.Count(got, "answer: 42") == 1 && !strings.Contains(got, "Details") && strings.Contains(got, "x: keep"), got)
	item.Details = json.RawMessage(`{"answer":42,"extra":"keep"}`)
	got = plainDetail(item, config.Theme{}, 80)
	require.That(t, strings.Contains(got, "extra: keep") && strings.Contains(got, "x: keep"), got)
}

func TestGenericHierarchyAndPrecision(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "future_tool", Running: true,
		Arguments: json.RawMessage(`{"query":"中文查询","limit":900719925474099312345,"options":[true,null]}`),
		Text:      `{"count":900719925474099312345,"ratio":1.234567890123456789e-300,"ok":false,"empty":null,"body":"first\n\n  last \n","records":[{"name":"中文😀","unknown":[true,null,{}]}]}`,
		Details:   json.RawMessage(`{"extra":"retained"}`),
	}
	originalArgs, originalDetails := string(item.Arguments), string(item.Details)
	theme := config.Theme{Muted: "#888888", Accent: "#5599ff", Text: "#dddddd", Warning: "#ffaa00"}
	rows := nativeToolRows(item, theme, 60)
	got := ansi.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{"Parameters", "query: 中文查询", "limit: 900719925474099312345", "● Running", "Object · 6 fields\nResult", "count: 900719925474099312345", "ratio: 1.234567890123456789e-300", "ok: false", "empty: null", "body\nfirst\n\n  last \n", "name: 中文😀", "• true", "• null", "{}", "extra: retained"} {
		require.Thatf(t, strings.Contains(got, want), "missing %q in %s", want, got)
	}
	require.That(t, string(item.Arguments) == originalArgs && string(item.Details) == originalDetails, "mutated inputs")
}

func TestGenericEmptyAndPendingStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		item view.Item
		want string
	}{
		{view.Item{ToolName: "unknown"}, "No result recorded"},
		{view.Item{ToolName: "unknown", Running: true}, "● Running\nWaiting for output…"},
		{view.Item{ToolName: "unknown", HasResult: true}, "(empty result)"},
		{view.Item{ToolName: "unknown", HasResult: true, Details: json.RawMessage(`{ }`)}, "(empty result)"},
		{view.Item{ToolName: "unknown", HasResult: true, Details: json.RawMessage(`null`)}, "(empty result)"},
		{view.Item{ToolName: "unknown", Text: "null"}, "Result\nnull"},
		{view.Item{ToolName: "unknown", Text: "false"}, "Result\nfalse"},
		{view.Item{ToolName: "unknown", Text: "{}"}, "Object · 0 fields\nResult\n{}"},
		{view.Item{ToolName: "unknown", Text: "[]"}, "List · 0 items\nResult\n[]"},
		{view.Item{ToolName: "plugin", Text: "first\n\n  last \n"}, "Output\nfirst\n\n  last \n"},
		{view.Item{ToolName: "plugin", Text: " \n\n"}, "Output\n \n\n"},
		{view.Item{ToolName: "plugin", Text: "{broken\n\ntext"}, "Output\n{broken\n\ntext"},
	} {
		got := plainDetail(tc.item, config.Theme{}, 40)
		require.Thatf(t, got == tc.want, "got %q, want %q", got, tc.want)
	}
	item := view.Item{ToolName: "unknown", Arguments: json.RawMessage(`{"partial":"value`), Text: "stream"}
	got := plainDetail(item, config.Theme{}, 60)
	require.That(t, strings.Contains(got, "Parameters unavailable") && strings.Contains(got, string(item.Arguments)) && strings.HasSuffix(got, "Output\nstream"), got)
	item.Error = true
	got = plainDetail(item, config.Theme{}, 60)
	require.That(t, strings.HasPrefix(got, "Tool failed\nstream") && !strings.Contains(got, "Parameters"), "error priority lost: "+got)
}

func TestGenericWrapsWithoutTruncatingAndCleansANSI(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "plugin", Text: `{"nested":[{"long":"` + strings.Repeat("中文😀", 40) + `END","value":98765432109876543210}],"body":"start\n\n  finish "}`}
	for _, width := range []int{1, 2, 5, 20, 40, 60} {
		rows := nativeToolRows(item, config.Theme{}, width)
		for _, row := range rows {
			require.Thatf(t, ansi.StringWidth(row) <= width, "row exceeds width %d: %q", width, row)
		}
		if width >= 2 {
			joined := ansi.Strip(strings.Join(rows, ""))
			for _, want := range []string{strings.Repeat("中文😀", 40) + "END", "98765432109876543210", "  finish "} {
				require.Thatf(t, strings.Contains(joined, want), "width %d lost %q", width, want)
			}
		}
	}
	got := strings.Join(nativeToolRows(view.Item{ToolName: "plugin", Text: `{"value":"\u001b[31mtext"}`}, config.Theme{}, 80), "\n")
	require.That(t, !strings.Contains(got, "\x1b[31m") && strings.Contains(got, "text"), got)
}

func TestInspectorCopyFollowsThemeLanguage(t *testing.T) {
	t.Parallel()
	items := []view.Item{
		{ToolName: "bash", Running: true, Arguments: json.RawMessage(`{"command":"echo hi","timeout":5}`)},
		{ToolName: "read", HasResult: true, Arguments: json.RawMessage(`{"path":"a.go"}`), Text: "package a"},
		{ToolName: "write", Running: true, Arguments: json.RawMessage(`{"path":"b.go","content":"x"}`)},
		{ToolName: "edit", HasResult: true, Arguments: json.RawMessage(`{"path":"c.go"}`), Details: json.RawMessage(`{"diff":"-a\n+b"}`)},
		{ToolName: "custom_tool", HasResult: true, Arguments: json.RawMessage(`{"k":1}`), Text: `{"ok":true}`},
	}
	var en, zh []string
	for _, item := range items {
		en = append(en, plainDetail(item, config.Theme{Language: i18n.English}, 80))
		zh = append(zh, plainDetail(item, config.Theme{Language: i18n.Chinese}, 80))
	}
	enText, zhText := strings.Join(en, "\n"), strings.Join(zh, "\n")
	for _, want := range []string{"⋯ Running…", "$ Command", "Parameters", "File · a.go · from line 1", "◌ writing b.go", "Content · 1 lines", "✓ Changes recorded", "Object · 1 fields", "Result"} {
		require.Thatf(t, strings.Contains(enText, want), "English inspector lacks %q:\n%s", want, enText)
	}
	for _, want := range []string{"⋯ 运行中…", "$ 命令", "参数", "文件 · a.go · 从第 1 行", "◌ 写入中 b.go", "内容 · 1 行", "✓ 已记录修改", "对象 · 1 个字段", "结果", "echo hi", "package a", "ok: true"} {
		require.Thatf(t, strings.Contains(zhText, want), "Chinese inspector lacks %q:\n%s", want, zhText)
	}
	for _, leftover := range []string{"Running", "Command", "Parameters", "from line", "writing", "Changes recorded", "fields", "Result"} {
		require.Thatf(t, !strings.Contains(zhText, leftover), "Chinese inspector keeps English %q:\n%s", leftover, zhText)
	}
}
