package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func (g popupGeom) contains(x, y int) bool {
	return g.active && x >= g.x && x < g.x+g.w && y >= g.y && y < g.y+g.h
}

func (g popupGeom) inOptionColumn(x int) bool {
	return x-g.x >= g.optionLeft && (g.optionRight == 0 || x-g.x < g.optionRight)
}

// click checks targets in order: tooltip, popup, sidebar, footer
// and status targets, completion, then transcript folds.
func (m *Model) click(v tea.Mouse) tea.Cmd {
	m.toolFocus = toolCardFocus{}
	if v.Button != tea.MouseLeft {
		return nil
	}
	m.sel = mouseSelection{} // every press starts a new gesture
	l := m.lay
	x, y := v.X-l.mainX, v.Y
	if m.top() == nil && m.form != nil {
		return m.formClick(v.X, v.Y)
	}
	if m.top() == nil && m.picker != nil {
		return m.pickerClick(v.X, v.Y)
	}
	if m.clickUsage(v.X, v.Y) {
		return nil
	}
	// The model panel: its rows and dropdowns; a click elsewhere closes it.
	if cmd, handled := m.footerMouse(m.cur, v.X-l.mainX, v.Y, 0); handled {
		return cmd
	}
	if cmd, handled := m.tooltipClick(v.X, v.Y); handled {
		return cmd
	}
	if p := m.top(); p != nil {
		if l.popup.screen {
			return m.popupClick(p, l.popup, v.X, v.Y)
		}
		return m.popupClick(p, l.popup, x, y)
	}
	// Dividers come before the panes they border (panel_resize.go).
	if m.beginResize(v) {
		return nil
	}
	if btn, ok := m.pluginButtonAt(v.X, v.Y); ok {
		return m.clickPluginButton(btn)
	}
	if l.fullSide || m.inSide(v.X) {
		return m.sidebarClick(v.X, v.Y)
	}
	if cmd, ok := m.inspectorClick(v); ok {
		return cmd
	}
	if p := m.inspector.plugin; p != nil {
		p.panel.focused = false
	}
	m.sideFocus = false
	t := m.cur
	switch {
	case m.summary != nil && l.summary.contains(x, y):
		g := l.summary
		if b, _, ok := m.summary.popup.panel.controlAt(g, x-g.x, y-g.y); ok && b.ChildID != "" {
			return m.openSummaryTask(b.ChildID)
		}
		return m.popupClick(m.summary.popup, g, x, y)
	case l.parentSession.contains(x, y):
		return m.openRecent(recentTarget{logicalID: t.parentID()})
	case m.askHit(x, y):
		t.focusAsk()
		return m.popupClick(t.ask, l.ask, x, y)
	case l.draftProject.contains(x, y):
		return m.openProjectPickerAt(true)
	case l.draftWorktree.contains(x, y):
		return m.startDraftTree("", false)
	case l.sideToggle.contains(x, y):
		m.sideHidden = l.sideW > 0
		if width, _ := m.sideWidth(m.width, m.height); !m.sideHidden && width == 0 {
			m.sideFocus = true
			m.choice = m.activeChoice()
		}
		return nil
	case l.sessionActions.contains(x, y):
		return m.openSessionActions(t)
	case l.summaryStat.contains(x, y):
		if m.summary != nil {
			m.summary.prefs.open = false
			m.summary = nil
			return nil
		}
		return m.openSummary()
	case l.model.contains(x, y) && !t.meta().ReadOnly:
		return m.openFooter(t)
	case l.latest.contains(x, y):
		t.follow = true
		t.noteScroll()
		return nil
	case l.compRows > 0 && y >= l.compY && y < l.compY+l.compRows:
		t.comp.index = l.compFirst + y - l.compY
		return m.acceptCompletion(t)
	}
	if y >= l.editorTop {
		t.askFocus = false
	}
	if id, rect, ok := m.forkTarget(v.X, v.Y); ok && rect.contains(v.X, v.Y) {
		return m.requestFork(t, id)
	}
	if b, rect, ok := m.toolInspectBlock(v.X, v.Y); ok && rect.contains(v.X, v.Y) {
		return m.openInspector(t, b)
	}
	// Text starts a selection; a press that never moves acts on release,
	// so a drag never folds a card or opens a task first.
	if m.beginSelection(v, selTranscript) || m.beginSelection(v, selEditor) {
		return nil
	}
	return m.transcriptTap(v.X, v.Y, false)
}

// transcriptTap is a click on the transcript: a child session row opens its
// page, a file or link opens or is copied (only on the release of a press
// that did not move: never on a Shift press), a foldable block folds or
// unfolds.
func (m *Model) transcriptTap(x, y int, released bool) tea.Cmd {
	t := m.cur
	if b, ok := m.taskRowAt(x, y); ok {
		return m.openInspector(t, b)
	}
	if released {
		if raw, ok := m.transcriptTargetAt(x, y); ok {
			if raw.FoldID != "" {
				// Keep the header on screen instead of following a newly exposed tail.
				t.follow, t.dirty = false, true
				if t.folds[raw.FoldID] {
					// A collapse from the end of a long block would otherwise
					// leave the preview above the viewport.
					header := t.offset + y - m.lay.bodyTop - raw.FoldOffset
					t.offset = min(t.offset, header)
				}
				t.folds[raw.FoldID] = !t.folds[raw.FoldID]
				return nil
			}
			return m.clickTarget(raw, t.cwd)
		}
	}
	if b, ok := m.transcriptFold(y); ok {
		t.folds[b.ID], t.dirty = !b.Expanded, true
		if !b.Expanded && render.IsTool(b.Role) && !t.projectedCard(b.ID) {
			return m.loadToolDetails(t, b.ID)
		}
	}
	return nil
}

// Both the inspector and the main transcript use the innermost foldable
// block at a row. Blocks overlap when a tool contains child sessions.
func foldBlockAt(blocks []render.Block, row int) (render.Block, bool) {
	for _, b := range slices.Backward(blocks) {
		if b.Foldable && row >= b.Start && row < b.End {
			return b, true
		}
	}
	return render.Block{}, false
}

func (m *Model) transcriptFold(y int) (render.Block, bool) {
	l, t := m.lay, m.cur
	if y < l.bodyTop || y >= l.bodyTop+l.bodyHeight {
		return render.Block{}, false
	}
	return foldBlockAt(t.doc.Blocks, t.offset+y-l.bodyTop)
}

// transcriptCell maps screen coordinates to a document cell. Card buttons
// additionally require an interactive pane free of toast and footer overlays.
func (m *Model) transcriptCell(x, y int, card bool) (int, int, bool) {
	t, l := m.cur, m.lay
	col := x - l.mainX
	if t == nil || col < 0 || col >= l.mainW || y < l.bodyTop || y >= l.bodyTop+l.bodyHeight {
		return 0, 0, false
	}
	if l.summary.contains(col, y) || card && (!m.pointerInteractive() || l.fullSide || m.inspectorFullscreen() || l.toast.contains(col, y) || m.footerPointer(t, col, y)) {
		return 0, 0, false
	}
	row := t.offset + y - l.bodyTop
	return col, row, row < t.doc.LineCount()
}

func (m *Model) wheel(v tea.Mouse) tea.Cmd {
	m.toolFocus = toolCardFocus{}
	delta := render.Variant(v.Button == tea.MouseWheelUp, -3, 3)
	m.side.tooltip = nil
	m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, v.X, v.Y
	if m.top() == nil && m.form != nil {
		return nil
	}
	if m.top() == nil && m.picker != nil {
		if m.picker.actionsOnly {
			m.picker.moreAction = max(0, min(len(projectActions)-1, m.picker.moreAction+delta/3))
			return nil
		}
		m.picker.selected = max(0, min(len(m.projects), m.picker.selected+delta/3))
		m.picker.more = -1
		return nil
	}
	if m.scrollUsagePopup(delta / 3) {
		return nil
	}
	if cmd, handled := m.footerMouse(m.cur, v.X-m.lay.mainX, v.Y, delta/3); handled {
		return cmd
	}
	if p := m.top(); p != nil {
		if p.panel != nil {
			g := m.lay.popup
			p.panelWheel(g, v.X-m.lay.mainX-g.x, v.Y-g.y, delta)
			return nil
		}
		if _, ok := p.stash.(*daemonSettingsPage); ok {
			g := m.lay.popup
			x := v.X - m.lay.mainX
			if !g.contains(x, v.Y) || !g.inOptionColumn(x) {
				return nil // wheel navigation follows the focused column
			}
		}
		if st, ok := p.stash.(*daemonMenu); ok && p.tag == "daemon" {
			st.wheel(delta)
		} else if p.kind == kindText {
			p.top = max(0, p.top+delta)
		} else if p.tag == "tool-hook" {
			p.messageTop = max(0, p.messageTop+delta/3)
		} else if n := len(p.visible()); n > 0 {
			p.moveTo(m, p.selected+delta/3)
		}
		return m.resumeScrolled(p, delta/3)
	}
	if g, x := m.lay.summary, v.X-m.lay.mainX; m.summary != nil && g.contains(x, v.Y) {
		if !m.lay.toast.contains(x, v.Y) {
			m.summary.popup.panelWheel(g, x-g.x, v.Y-g.y, delta)
		}
		return nil
	}
	if m.inspectorWheel(v.X, v.Y, delta) {
		return nil
	}
	if m.lay.fullSide || m.inSide(v.X) {
		cmd := m.sidebarWheel(v.Y, delta)
		m.trackPointer(v.X, v.Y) // anchor the newly visible row
		return cmd
	}
	if t := m.cur; m.lay.editorTop > 0 && v.Y >= m.lay.editorTop {
		row, col := t.editor.Area.Line(), t.editor.Area.Column()
		t.editor.Scroll(delta)
		if t.comp.kind != 0 && (row != t.editor.Area.Line() || col != t.editor.Area.Column()) {
			return m.updateCompletion(t)
		}
		return nil
	}
	return m.scrollTranscript(delta)
}

// optionAt resolves wrapped rows, blank gaps and the form's paired actions.
// Hover and click use the same cells.
func (g popupGeom) optionAt(x, y int) int {
	row := y - g.y - g.optionY
	if !g.inOptionColumn(x) || row < 0 || row >= render.Variant(g.optionLines != nil, len(g.optionLines), g.rows) {
		return -1
	}
	i := g.first + row
	if g.optionLines != nil {
		i = g.optionLines[row]
	}
	if a := g.actionButtons; a[0].w > 0 && a[0].y == y-g.y {
		switch {
		case a[1].contains(x-g.x, y-g.y):
			i++
		case !a[0].contains(x-g.x, y-g.y):
			return -1
		}
	}
	return i
}

func (g popupGeom) settingNavAt(x, y int) (string, *option) {
	if y == g.y+1 {
		id, _ := filterTabAt(g.settingTabs, x-g.x-3)
		return id, nil
	}
	row := y - g.y - g.optionY
	if x-g.x >= 3 && x-g.x < g.optionLeft-3 && row >= 0 && row < len(g.catalogRows) {
		return "", g.catalogRows[row]
	}
	return "", nil
}

func (g popupGeom) inSettingPreview(x int) bool {
	return g.previewEntry != nil && x-g.x >= g.previewLeft && x-g.x < g.w-3
}

// popupClick handles a click at (x, y) in the coordinates of popup p's
// geometry g: outside closes a picker, an option row chooses it.
func (m *Model) popupClick(p *popup, g popupGeom, x, y int) tea.Cmd {
	if st, ok := p.stash.(*daemonMenu); ok && p.tag == "daemon" {
		return m.daemonMenuClick(p, st, g, x, y)
	}
	if f, ok := p.stash.(*daemonPairForm); ok && p.tag == pairTag {
		return m.daemonPairClick(p, f, g, x, y)
	}
	if !g.contains(x, y) {
		if p.settings != nil && settingDetail(p) {
			return m.backSettings(p, nil)
		}
		return m.closePopup(p)
	}
	if p.panel != nil {
		p.panelClick(g, x-g.x, y-g.y)
		return nil
	}
	if len(g.settingTabs) != 0 {
		if p.settings == nil || m.top() != p {
			return nil
		}
		if id, entry := g.settingNavAt(x, y); id != "" || entry != nil {
			if id != "" && id != p.settings.group {
				return m.switchSettings(p, id)
			}
			return m.backSettings(p, entry)
		}
	}
	if p.tag == "resume" && y == g.y+1 {
		if id, ok := filterTabAt(g.filters, x-g.x-2); ok {
			return m.selectResumeFilter(p, id)
		}
	}
	if p.tag == "resume" && p.hidden && g.archiveSelection != nil {
		remove := g.remove.contains(x-g.x, y-g.y)
		if remove || g.restore.contains(x-g.x, y-g.y) {
			// Never act on a different selection after an asynchronous refresh.
			vis := p.visible()
			if p.selected < len(vis) && &p.options[vis[p.selected]] == g.archiveSelection {
				return m.editArchived(*g.archiveSelection, remove)
			}
			return nil
		}
	}
	row := y - g.y - g.optionY
	preview := g.inSettingPreview(x)
	// A refresh or selection change may precede the next frame. Reject
	// stale instance clicks too: the catalog may have been reordered.
	d, remote := p.stash.(*daemonSettingsPage)
	if g.previewEntry != nil && (preview || remote && !d.isPlugins()) && g.previewEntry != &p.options[p.selected] {
		return nil
	}
	if preview {
		if row < 0 || row >= len(g.pluginRows) || !remote || d.list != nil {
			return nil
		}
		o := g.pluginRows[row]
		if d.read == proto.MethodDelegatesList && !d.busy && o.value != "" {
			cmd := m.chooseDelegate(p, d, *g.previewEntry)
			if d.delegate != nil {
				p.selectValue(o.value)
			}
			return cmd
		}
		if d.isPlugins() {
			return m.togglePluginSwitch(p, d, o)
		}
		if tool, ok := o.data.(backendToolRow); ok && !o.disabled && !d.busy {
			if tool.hook != nil {
				// Anchor the confirmation to the same row as keyboard navigation.
				m.backendToolDetail(p, d, g.previewEntry.data.(proto.BackendToolSettings), g.previewEntry.label)
				p.selectValue(o.value)
			}
			return m.chooseBackendTool(p, d, tool)
		}
		return nil
	}
	if i := g.optionAt(x, y); i >= 0 {
		vis := p.visible()
		if i < len(vis) {
			if g.previewEntry == nil && len(g.pluginRows) > 0 && &p.options[vis[i]] != &g.pluginRows[i-g.first] {
				return nil // the plugin editor was rebuilt since this frame
			}
			p.moveTo(m, i)
			if p.delegateInput() != nil {
				return nil // focus is enough to start typing
			}
			if _, preview := p.stash.(*themePage); preview {
				return nil // clicking a swatch previews; only confirmation saves
			}
			if p.quest != nil {
				if p.quest.multi() && p.selected != p.quest.skipRow() {
					m.questToggle(p)
					return nil
				}
				return m.questSubmit(p)
			}
			if p.choose != nil {
				return m.chooseOption(p, p.options[vis[i]])
			}
		}
	}
	return nil
}
