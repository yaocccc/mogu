package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

const bashOutputRows = 8

func bashDetailRows(item view.Item, theme config.Theme, width int) []string {
	width = max(1, width)
	v := toolVisual{theme: theme, width: width}
	args := visualMap(item.Arguments)
	gap := func() {
		if len(v.rows) > 0 && v.rows[len(v.rows)-1] != "" {
			v.rows = append(v.rows, "")
		}
	}
	var parameters []string
	for _, key := range tooldata.Keys(args) {
		if key != "command" && key != "cmd" && key != "script" {
			parameters = append(parameters, visualLabel(key)+": "+oneLine(visualScalar(args[key])))
		}
	}
	var commandRows []string
	if command := visualString(args, "command", "cmd", "script"); command != "" {
		commandRows = highlightedLines(command, "", "bash", theme)
	}
	if len(parameters) > 0 {
		if len(commandRows) == 0 {
			commandRows = []string{""}
		}
		last := len(commandRows) - 1
		separator := Variant(commandRows[last] != "", " ", "")
		commandRows[last] += separator + paint("("+strings.Join(parameters, ", ")+")", visualDim(theme))
	}
	for _, line := range commandRows {
		v.rows = append(v.rows, visualWrap(line, width)...)
	}
	if len(item.Arguments) > 0 {
		if _, ok := visualJSON(item.Arguments); !ok {
			gap()
			v.line("Parameters unavailable · incomplete or invalid payload", theme.Warning)
		}
	}
	gap()
	output := cleanCode(item.Text)
	if strings.TrimSpace(output) == "" {
		v.line(tr(theme, "(no output)", "（无输出）"), visualDim(theme))
	} else {
		color := Variant(item.Error, theme.Error, theme.Text)
		lines := strings.SplitN(strings.TrimSuffix(output, "\n"), "\n", bashOutputRows+1)
		used, truncated := 0, false
		for i, line := range lines {
			remaining := bashOutputRows - used
			// Bound wrapping of long single-line output as well as multiline output.
			head := ansi.Truncate(line, width*remaining+1, "")
			wrapped := visualWrap(head, width)
			take := min(remaining, len(wrapped))
			for _, row := range wrapped[:take] {
				v.rows = append(v.rows, paint(row, color))
			}
			used += take
			if take < len(wrapped) || len(head) < len(line) || (used == bashOutputRows && i < len(lines)-1) {
				truncated = true
				break
			}
		}
		if truncated {
			v.line(tr(theme, "… (truncated)", "…（已截断）"), theme.Muted)
		}
	}
	// Preserve useful saved exit/truncation metadata without a section heading.
	details := visualMap(item.Details)
	if len(details) > 0 {
		gap()
		for _, key := range tooldata.Keys(details) {
			v.structured(details[key], 0, key)
		}
	}
	return v.rows
}
