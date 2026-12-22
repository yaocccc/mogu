package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Keep the warmer palette local to Home and new sessions.
func (m *Model) draftAccent() string {
	if m.opts.ThemeName == "" || m.opts.ThemeName == config.DefaultThemeName {
		return "#f4bc76"
	}
	return m.opts.Theme.Accent
}

func (m *Model) mushroom() []string {
	amber, cream := m.draftAccent(), "#f4e2c6"
	cap := func(s string) string { return paint(s, amber) }
	stem := func(s string) string { return paint(s, cream) }
	// Fill the opposite half of each spot with cap color, not terminal background.
	spot := lipgloss.NewStyle().Background(lipgloss.Color(amber)).Foreground(lipgloss.Color(cream)).Render
	return []string{
		cap("▄▄████▄▄"),
		cap("█") + spot("▄█") + cap("████") + spot("▀▄") + cap("█"),
		cap("███████") + spot("██") + cap("███"),
		cap("█") + spot("▀▀") + cap("█████████"),
		stem("▀██▀██▀██▀"),
		stem("██▄██▄██"),
		stem("▀▀▀▀▀▀"),
	}
}

func (m *Model) draftGit(t *tab, w int) string {
	branch := m.branchLabel(t, w)
	if branch == "" {
		return ""
	}
	g := m.headerGit(t)
	state := m.tr("Clean", "无改动")
	switch {
	case g.Conflicts > 0:
		state = m.tr("Conflicts", "有冲突")
	case g.Truncated || g.ChangedFiles > 0 || g.Modified > 0 || g.Staged > 0 || g.Untracked > 0 || g.AddedLines > 0 || g.DeletedLines > 0:
		state = m.tr("Changes", "有改动")
	}
	if ansi.StringWidth(branch)+3+ansi.StringWidth(state) <= w {
		branch += paint(" · "+state, m.opts.Theme.Muted)
	}
	return branch
}

// Retain the framed editor's two-cell inset and footer row for hit testing.
func (m *Model) draftFrame(body []string, footer string, w int) []string {
	rule := paint(strings.Repeat("─", w), m.opts.Theme.Border)
	rows := []string{rule}
	for i, row := range body {
		prefix := "  "
		if i == 0 {
			prefix = paint("❯ ", m.draftAccent())
		}
		rows = append(rows, prefix+row+"  ")
	}
	return append(rows, rule, "  "+footer, "")
}
