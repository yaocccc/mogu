package tui

import tea "charm.land/bubbletea/v2"

// The daemon already scoped the page by project. Show the execution
// directory when it differs, even if that checkout no longer exists.
func checkoutLabel(project, cwd string) string {
	if cwd == "" || sameFile(cwd, project) {
		return ""
	}
	return line(baseName(cwd))
}

func (m *Model) restartProjectResume() tea.Cmd {
	if p := m.findPopup("resume"); p != nil && !p.scopeAll {
		return m.resumeScope(false, false)
	}
	return nil
}
