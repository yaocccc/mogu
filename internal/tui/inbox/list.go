// Package inbox projects sidebar sessions into searchable popup entries.
package inbox

import (
	"cmp"

	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render"
)

type Entry struct {
	Index               int // Original index in the sidebar rows.
	Label, Detail, Meta string
}

// List groups actionable sessions by priority, preserving sidebar order within each group.
func List(rows []render.SessionRow, lang i18n.Language) []Entry {
	var entries []Entry
	for _, group := range []struct{ status, label string }{
		{"input", lang.Text("Waiting for you", "待回复")},
		{"error", lang.Text("Error", "异常")},
		{"done", lang.Text("Unread", "未读")},
		{"working", lang.Text("In progress", "进行中")},
	} {
		for i, row := range rows {
			if row.Status != group.status {
				continue
			}
			// Put the status before the title so it survives terminal truncation.
			name := cmp.Or(render.OneLine(row.Name), lang.Text("Untitled session", "未命名会话"))
			entries = append(entries, Entry{
				Index:  i,
				Label:  join(group.label, name),
				Detail: join(render.OneLine(row.Host), render.OneLine(row.Project)),
				Meta:   render.OneLine(row.Elapsed),
			})
		}
	}
	return entries
}

func join(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + " · " + b
}
