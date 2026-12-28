package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/yaocccc/mogu/internal/tui/render"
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

func (m *Model) draftWorktreeLabel(t *tab, w int) string {
	if w < 5 || !t.idleDraft() || m.workspace != nil || t.draftProject() != m.opts.Cwd {
		return ""
	}
	// A linked checkout can be missing. Keep the picker available to go back.
	if t.projectCwd == "" && m.headerGit(t) == nil {
		return ""
	}
	name := m.worktreeName(t.draftProject(), t.cwd)
	if t.treeNameClash {
		name += " (" + line(t.cwd) + ")"
	}
	return " " + render.Truncate(name, w-4, "…") + " ⌄"
}

func (m *Model) projectTitle(t *tab) string {
	project := t.draftProject()
	if i := m.projectIndex(); i >= 0 && m.projects[i].Cwd == project && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if i := workspaceProject(m.projects, project); i >= 0 && m.projects[i].Name != "" {
		return line(m.projects[i].Name)
	}
	if project != "" {
		return line(baseName(project))
	}
	return m.tr("New session", "新会话")
}
