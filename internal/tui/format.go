package tui

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// fit truncates without a marker and pads to exactly w cells.
func fit(s string, w int) string { return padded(s, w, "") }

const formIndent = "  "

func formFieldRows(label, value string, width int, color string) (string, string) {
	// Strip editor styling so an internal SGR reset cannot end the underline.
	return formIndent + fit(paint(label, color), width),
		formIndent + "\x1b[4m" + paint(ansi.Strip(fit(value, width)), color) + "\x1b[24m"
}

func formActionRow(primary, secondary string, width int, th config.Theme) string {
	return formIndent + fit(render.SidebarHoverText(strings.TrimSpace(primary+"  "+secondary), th), width)
}

// clip truncates with an ellipsis and pads to exactly w cells.
func clip(s string, w int) string { return padded(s, w, "…") }

func padded(s string, w int, marker string) string {
	if w < 1 {
		return ""
	}
	n := ansi.StringWidth(s)
	if n > w {
		s = render.Truncate(s, w, marker)
		n = ansi.StringWidth(s)
	}
	return s + strings.Repeat(" ", max(0, w-n))
}

// line makes untrusted backend text safe for a single terminal row.
func line(s string) string { return render.OneLine(s) }

// wrapText cleans untrusted text and wraps it to w cells, keeping paragraphs.
func wrapText(s string, w int) []string {
	var out []string
	for p := range strings.SplitSeq(render.Clean(s), "\n") {
		p = strings.TrimRight(p, " \t")
		out = append(out, strings.Split(ansi.Hardwrap(ansi.Wordwrap(p, max(1, w), ""), max(1, w), true), "\n")...)
	}
	return out
}

func paintWrapped(rows []string, text string, width int, color string) []string {
	for _, row := range wrapText(text, width) {
		rows = append(rows, paint(row, color))
	}
	return rows
}

func paint(s, c string) string { return render.Paint(s, c) }
func bold(s, c string) string  { return render.Bold(s, c) }

// fitRows returns exactly h rows, each exactly w cells wide.
func fitRows(rows []string, w, h int) []string {
	out := make([]string, max(0, h))
	for i := range out {
		out[i] = fit(render.At(rows, i), w)
	}
	return out
}

// plainBox frames styled lines in a single-color rounded border of outer width w.
func plainBox(lines []string, w int, pad, borderColor string) []string {
	rule, edge := strings.Repeat("─", w-2), paint("│", borderColor)
	inner := w - 2 - 2*len(pad)
	box := make([]string, len(lines)+2)
	box[0], box[len(box)-1] = paint("╭"+rule+"╮", borderColor), paint("╰"+rule+"╯", borderColor)
	for i, s := range lines {
		box[i+1] = edge + pad + fit(s, inner) + pad + edge
	}
	return box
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
	overlayAtWidth(rows, box, x, y, w, 0)
}

// Fixed-width dialogs restore the backdrop at their geometry's right
// edge. Other overlays use the rendered width of each line.
func overlayAtWidth(rows, box []string, x, y, w, width int) {
	for i, b := range box {
		r := y + i
		if r < 0 || r >= len(rows) {
			continue
		}
		bw := width
		if bw == 0 {
			bw = ansi.StringWidth(b)
		}
		// A summary can extend into the right margin of the reading column.
		// Preserve that margin when a narrower popup covers part of it.
		right := max(w, ansi.StringWidth(rows[r]))
		rows[r] = backdrop(rows[r], 0, x) + b + backdrop(rows[r], x+bw, right)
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
