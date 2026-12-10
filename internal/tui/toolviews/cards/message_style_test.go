package cards_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

const boxRunes = "╭╮╰╯─┌┐└┘├┤"

func minimalTheme(style string) config.Theme {
	theme := testTheme()
	theme.MessageStyle = style
	return theme
}

func leading(row string) int { return len(row) - len(strings.TrimLeft(row, " ")) }

func TestMinimalWorkerCardIsFlat(t *testing.T) {
	worker := view.Item{ID: "w", Role: "tool", ToolName: "worker", HasResult: true, Details: json.RawMessage(`{"kind":"worker-ui","tasks":[` +
		`{"index":0,"mode":"executor","title":"First task","status":"completed","activities":[{"type":"tool","status":"completed","label":"read","detail":"a.go"}],"result":{"summary":["RESULT_ONE"]}},` +
		`{"index":1,"mode":"scout","title":"Second task","status":"completed","result":{"summary":["RESULT_TWO"]}}]}`)}
	items := []view.Item{{ID: "a", Role: "assistant", Text: "Start"}, worker}
	opts := render.Options{Tools: toolviews.New(), Width: 80, AssistantTitle: "M", Expanded: map[string]bool{"tool-group:w": true, "w": true}}
	for _, style := range []string{config.MessageStyle2, config.MessageStyle3} {
		doc := render.Transcript(items, minimalTheme(style), opts)
		plain := ansi.Strip(doc.FullText())
		lines := plain
		if style == config.MessageStyle3 {
			// style3 results carry the dim "│ … └ " guide; only it may draw lines.
			if strings.Count(plain, "└ ") != 1 || !strings.Contains(plain, "  └ • RESULT_TWO") || !strings.Contains(plain, "  │ ✓ executor") {
				t.Fatalf("style3 worker guide:\n%s", plain)
			}
			lines = strings.Replace(plain, "  └ • RESULT_TWO", "    • RESULT_TWO", 1)
		}
		if strings.ContainsAny(lines, boxRunes) {
			t.Fatalf("%s worker drew lines:\n%s", style, plain)
		}
		rows := strings.Split(plain, "\n")
		left, right, _ := render.MessageColumns(opts.Width, minimalTheme(style))
		for i, row := range rows {
			rows[i] = ansi.Cut(row, left, right)
		}
		tasks := 0
		for _, b := range doc.Blocks {
			switch b.Role {
			case "workerTask":
				tasks++
				want := map[string]string{"First task": "RESULT_ONE", "Second task": "RESULT_TWO"}
				body := strings.Join(rows[b.Start:b.End], "\n")
				found := false
				for title, result := range want {
					if strings.Contains(rows[b.Start], "executor") || strings.Contains(rows[b.Start], "scout") {
						found = found || strings.Contains(body, title) && strings.Contains(body, result)
					}
				}
				if !found {
					t.Fatalf("%s task block %+v maps to %q", style, b, rows[b.Start:b.End])
				}
				for _, row := range rows[b.Start:b.End] {
					if strings.TrimSpace(row) != "" && leading(row) > 4 {
						t.Fatalf("%s worker row indented past two levels: %q", style, row)
					}
				}
			case "tool":
				if b.ID == "w" && b.Start+1 < len(rows) && strings.TrimSpace(rows[b.Start+1]) == "" {
					t.Fatalf("%s blank row under worker call:\n%s", style, plain)
				}
			}
		}
		if tasks != 2 {
			t.Fatalf("%s task blocks %d", style, tasks)
		}
	}
}

// style1 keeps the assistant frame; the Worker result is one gutter with
// no nested card frame, and task blocks still map onto their rows.
func TestStyle1WorkerCardUsesGutter(t *testing.T) {
	worker := view.Item{ID: "w", Role: "tool", ToolName: "worker", HasResult: true, Details: json.RawMessage(`{"kind":"worker-ui","tasks":[` +
		`{"index":0,"mode":"executor","title":"First task","status":"completed","result":{"summary":["RESULT_ONE"]}},` +
		`{"index":1,"mode":"scout","title":"Second task","status":"completed","result":{"summary":["RESULT_TWO"]}}]}`)}
	items := []view.Item{{ID: "a", Role: "assistant", Text: "Start"}, worker}
	opts := render.Options{Tools: toolviews.New(), Width: 80, AssistantTitle: "M", Expanded: map[string]bool{"tool-group:w": true, "w": true}}
	doc := render.Transcript(items, minimalTheme(config.MessageStyle1), opts)
	rows := strings.Split(ansi.Strip(doc.FullText()), "\n")
	tasks := 0
	for _, b := range doc.Blocks {
		switch {
		case b.ID == "w":
			for _, row := range rows[b.Start+1 : b.End] {
				inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(row), "│"))
				inner = strings.TrimSpace(strings.TrimPrefix(inner, "│")) + " " // blank rows keep only the guide
				guide := ""
				for _, g := range []string{"│ ", "└ "} {
					if strings.HasPrefix(inner, g) {
						guide = g
					}
				}
				if guide == "" || strings.ContainsAny(inner[len(guide):], boxRunes) {
					t.Fatalf("worker result row %q", row)
				}
			}
		case b.Role == "workerTask":
			tasks++
			if body := strings.Join(rows[b.Start:b.End], "\n"); !strings.Contains(body, "RESULT_ONE") && !strings.Contains(body, "RESULT_TWO") {
				t.Fatalf("task block %+v maps to %q", b, rows[b.Start:b.End])
			}
		}
	}
	if tasks != 2 || !strings.Contains(strings.Join(rows, "\n"), "╭") {
		t.Fatalf("tasks %d or lost message frame:\n%s", tasks, strings.Join(rows, "\n"))
	}
}
