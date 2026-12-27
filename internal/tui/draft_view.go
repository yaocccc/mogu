package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *Model) mushroom() []string {
	th := m.opts.Theme
	// Blend the large solid cap toward the background so the project stays prominent.
	ar, ag, ab, _ := lipgloss.Color(th.Accent).RGBA()
	br, bg, bb, _ := lipgloss.Color(th.Background).RGBA()
	mix := func(a, b uint32) uint8 { return uint8((7*(a>>8) + 3*(b>>8) + 5) / 10) }
	tint := color.RGBA{R: mix(ar, br), G: mix(ag, bg), B: mix(ab, bb), A: 255}
	cap := lipgloss.NewStyle().Foreground(tint).Render
	stemStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(th.Muted))
	stem := stemStyle.Render
	onCap := stemStyle.Background(tint).Render
	return []string{
		cap("▄▄▄████▄▄▄"),
		cap("▄██") + onCap("▄█") + cap("█████") + onCap("▀▄") + cap("█▄"),
		cap("█") + onCap("▀▀") + cap("████") + onCap("██") + cap("████") + onCap("▄▄") + cap("█"),
		cap("▀██") + onCap("▄▄▄▄▄▄▄▄▄▄") + cap("██▀"),
		stem("███ ██ ███"),
		stem("▀▀▀▀▀▀▀▀"),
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

func (m *Model) projectTitle(t *tab) string {
	if t.projectCwd != "" {
		return line(m.displayPath(t.cwd))
	}
	if i := m.projectIndex(); i >= 0 && m.projects[i].Cwd == t.cwd && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if i := workspaceProject(m.projects, t.cwd); i >= 0 && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if t.cwd != "" {
		return line(baseName(t.cwd))
	}
	return m.tr("New session", "新会话")
}
