package tui

import (
	"fmt"
	"path"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// fit truncates without a marker and pads to exactly w cells.
func fit(s string, w int) string {
	if w < 1 {
		return ""
	}
	s = ansi.Truncate(s, w, "")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// clip truncates with an ellipsis and pads to exactly w cells.
func clip(s string, w int) string {
	if w < 1 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// line makes untrusted backend text safe for a single terminal row.
func line(s string) string { return strings.Join(strings.Fields(render.Clean(s)), " ") }

// wrapText cleans untrusted text and wraps it to w cells, keeping paragraphs.
func wrapText(s string, w int) []string {
	var out []string
	for _, p := range strings.Split(render.Clean(s), "\n") {
		p = strings.TrimRight(p, " \t")
		out = append(out, strings.Split(ansi.Hardwrap(ansi.Wordwrap(p, max(1, w), ""), max(1, w), true), "\n")...)
	}
	return out
}

func paint(s, c string) string {
	if c == "" || s == "" {
		return s
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(s)
}

func bold(s, c string) string {
	st := lipgloss.NewStyle().Bold(true)
	if c != "" {
		st = st.Foreground(lipgloss.Color(c))
	}
	return st.Render(s)
}

// fitRows returns exactly h rows, each exactly w cells wide.
func fitRows(rows []string, w, h int) []string {
	out := make([]string, max(0, h))
	for i := range out {
		if i < len(rows) {
			out[i] = fit(rows[i], w)
		} else {
			out[i] = strings.Repeat(" ", max(0, w))
		}
	}
	return out
}

// backdrop keeps screen columns [left,right) of a styled row. A wide glyph
// split by the edge is replaced by spaces so nothing shifts.
func backdrop(s string, left, right int) string {
	if right <= left {
		return ""
	}
	start := left
	for start < right && ansi.StringWidth(ansi.Truncate(s, start, "")) < start && start < ansi.StringWidth(s) {
		start++
	}
	out := strings.Repeat(" ", start-left) + ansi.Cut(s, start, right)
	return out + strings.Repeat(" ", max(0, right-left-ansi.StringWidth(out)))
}

// overlay draws box rows over rows at (x, y); rows are width w.
func overlay(rows, box []string, x, y, w int) {
	for i, b := range box {
		r := y + i
		if r < 0 || r >= len(rows) {
			continue
		}
		bw := ansi.StringWidth(b)
		rows[r] = backdrop(rows[r], 0, x) + b + backdrop(rows[r], x+bw, w)
	}
}

// relTime renders a compact age for lists.
func relTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	d := now.Sub(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	return time.UnixMilli(ms).Format("2006-01-02")
}

// displayPath abbreviates paths under the daemon user's home. Paths belong
// to the daemon host, so the client's own home is irrelevant.
func (m *Model) displayPath(p string) string {
	home := strings.TrimSuffix(m.info.Home, "/")
	if home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func baseName(p string) string {
	if p == "" || p == "/" {
		return p
	}
	return path.Base(strings.TrimSuffix(p, "/"))
}

func tokens(v float64) string {
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1000:
		return fmt.Sprintf("%.0fk", v/1000)
	case v > 0:
		return fmt.Sprintf("%.0f", v)
	}
	return "0"
}

func duration(d time.Duration) string {
	s := max(0, int(d/time.Second))
	if s >= 60 {
		return fmt.Sprintf("%dm%ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func spin(frame int) string { return spinner[(frame%len(spinner)+len(spinner))%len(spinner)] }

func itoa(n int) string { return fmt.Sprint(n) }

// splitRows splits a rendered block into exactly h rows.
func splitRows(s string, h int) []string {
	rows := strings.Split(s, "\n")
	for len(rows) < h {
		rows = append(rows, "")
	}
	return rows[:h]
}
