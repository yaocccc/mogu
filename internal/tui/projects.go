package tui

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The project list opens as a dropdown anchored under
// the sidebar's project header or centred over the draft, with
// pinning and a "⋯" menu (置顶/重命名/删除). The Add Project form is centred
// in the main area. The list is the daemon user's (projects.*, kept by the
// daemon); the selection is ours. Coordinates here are screen cells.

const (
	actProjectPath   = "project-path"
	actProjectAdd    = "project-add"
	actProjectRename = "project-rename"
	actProjectSwitch = "project-switch"
	actProjectPin    = "project-pin"
	actProjectDelete = "project-delete"
)

const projectActionWidth = 11
const sidebarProjectLabelWidth = 8 // 取消置顶

// projectActions is the ⋯ menu; Pin reads Unpin on a pinned project.
var projectActions = [...]text{{"Pin", "置顶"}, {"Rename", "重命名"}, {"Delete", "删除"}}

// projectAddLabel and projectCloseLabel identify the form's action labels;
// formLabels gives their localized text.
const projectAddLabel = "+ Add"
const projectCloseLabel = "Close"

// Project and daemon menus have a final Add row and nested card actions.
type cardSelection struct {
	fromDraft   bool
	actionsOnly bool // opened directly on a sidebar project
	selected    int
	more        int // card whose ⋯ menu is open, -1 for none
	moreAction  int
}

type projectForm struct {
	name, path input.Editor
	pathActive bool
	startup    bool
	rename     *proto.ProjectRef
	message    string
	busy       bool
	candidate  string // fs.dirs completion for the path, display form
	version    uint64
}

// projBox is a project dropdown or form, in screen cells.
type projBox struct {
	x, y, width, height int
	inner, count, start int
	framed              bool
	headerRows          int // title rows above the cards
	morePadding         int // extra hit cells on each side of ⋯
	actionWidth         int // wider labels in the daemon menu
	actionsOnly         bool
	message             []string
}

func (b projBox) contains(x, y int) bool {
	return x >= b.x && x < b.x+b.width && y >= b.y && y < b.y+b.height
}

func refOf(p proto.Project) proto.ProjectRef { return proto.ProjectRef{Name: p.Name, Cwd: p.Cwd} }

// projectIndex is the selected project's index, or -1.
func (m *Model) projectIndex() int {
	if m.selected.Cwd == "" {
		return -1
	}
	return m.findProject(m.selected, false)
}

// Prefer the exact project. A renamed entry can still be followed by its
// directory, but a picker action must never transfer to a different name.
func (m *Model) findProject(ref proto.ProjectRef, byDirectory bool) int {
	return findProject(m.projects, ref, byDirectory)
}

func findProject(projects []proto.Project, ref proto.ProjectRef, byDirectory bool) int {
	cwd, fallback := filepath.Clean(ref.Cwd), -1
	for i, p := range projects {
		if filepath.Clean(p.Cwd) != cwd {
			continue
		}
		if p.Name == ref.Name {
			return i
		}
		if byDirectory && fallback < 0 {
			fallback = i
		}
	}
	return fallback
}

// workspaceProject is the project containing dir: the same directory, else
// its deepest ancestor. Paths are compared lexically by whole components
// (/a/foo never contains /a/foobar); nothing is resolved on either host.
// Projects of the same directory go by most recent use, then list order.
// -1 when none contains dir.
func workspaceProject(projects []proto.Project, dir string) int {
	if dir == "" {
		return -1
	}
	dir = filepath.Clean(dir)
	best, depth := -1, -1
	for i, p := range projects {
		if p.Cwd == "" {
			continue
		}
		root := filepath.Clean(p.Cwd)
		if !pathWithin(dir, root) {
			continue
		}
		if len(root) > depth || len(root) == depth && p.LastUsed > projects[best].LastUsed {
			best, depth = i, len(root)
		}
	}
	return best
}

// pathWithin reports whether the clean path dir is root or below it.
func pathWithin(dir, root string) bool {
	if dir == root {
		return true
	}
	if filepath.IsAbs(dir) != filepath.IsAbs(root) || root == "." {
		return false
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(dir, root)
}

// preferredProject picks the project for the first of dirs that one
// contains (workspaceProject), else the most recently used (ties keep list
// order); local reports a workspace match. -1 when the list is empty.
func preferredProject(projects []proto.Project, dirs ...string) (int, bool) {
	for _, dir := range dirs {
		if i := workspaceProject(projects, dir); i >= 0 {
			return i, true
		}
	}
	best := -1
	for i, p := range projects {
		if best < 0 || p.LastUsed > projects[best].LastUsed {
			best = i
		}
	}
	return best, false
}

// launchDirs are the directories a starting client looks for in the list:
// the client's own working directory when it talks to a daemon by address
// without --cwd, then the launch directory (--cwd, the local working
// directory, or the daemon's default).
func (m *Model) launchDirs() []string {
	return []string{m.localCwd, m.launchCwd}
}

// projectsReady applies a response or projects.changed without transferring
// the highlight or the ⋯ menu to a different project after a reorder.
func (m *Model) projectsReady(v proto.ProjectsResult) tea.Cmd {
	defer m.restoreSideFocus()()
	old := m.projects
	m.projects, m.projectsKnown = v.Projects, true
	if d := m.picker; d != nil {
		relocate := func(i, fallback int) int {
			if i >= 0 && i < len(old) {
				if index := m.findProject(refOf(old[i]), false); index >= 0 {
					return index
				}
			}
			return fallback
		}
		if d.selected == len(old) {
			d.selected = len(m.projects) // the Add row
		} else {
			d.selected = relocate(d.selected, min(max(0, d.selected), len(m.projects)))
		}
		d.more = relocate(d.more, -1)
		if d.actionsOnly && d.more < 0 {
			m.picker = nil
		}
	}
	if m.selected.Cwd != "" {
		if i := m.findProject(m.selected, true); i < 0 {
			m.selected = proto.ProjectRef{}
		} else if m.projects[i].Name != m.selected.Name {
			m.selected = refOf(m.projects[i])
		}
	}
	return m.projectsChanged(m.syncCurrentScope())
}

func (m *Model) projectsResponse(r request, v proto.ProjectsResult) tea.Cmd {
	return tea.Batch(m.projectsReady(v), m.applyProjectAction(r))
}

func (m *Model) applyProjectAction(r request) tea.Cmd {
	switch r.action {
	case "":
		if m.askedSetup {
			return nil
		}
		m.askedSetup = true
		// Select locally without changing the shared order via projects.use.
		if i, local := preferredProject(m.projects, m.launchDirs()...); local {
			m.selected = refOf(m.projects[i])
			return tea.Batch(m.setProject(m.selected.Cwd), m.settleStartup())
		} else {
			// Ask for a project name when the launch directory is unknown.
			m.openProjectForm(true, nil)
		}
		return m.settleStartup()
	case actProjectAdd:
		m.form = nil
		ref := proto.ProjectRef{Name: r.draft, Cwd: r.cwd}
		if i := m.findProject(ref, true); i >= 0 {
			ref = refOf(m.projects[i])
		}
		return m.switchProject(ref)
	case actProjectRename:
		m.form = nil
	case actProjectPin:
		if i := m.findProject(proto.ProjectRef{Name: r.draft, Cwd: r.cwd}, false); m.picker != nil && i >= 0 {
			m.picker.selected = i
		}
	case actProjectDelete:
		if m.projectIndex() < 0 {
			if i, _ := preferredProject(m.projects, m.launchDirs()...); i >= 0 {
				return m.switchProject(refOf(m.projects[i]))
			}
		}
	}
	return nil
}

// Settle startup even if the project list could not be loaded.
func (m *Model) projectsListFailed() tea.Cmd {
	m.projectsKnown = false
	m.askedSetup = true
	return m.settleStartup()
}

func (m *Model) projectsFailed(r request, e *proto.Error) tea.Cmd {
	msg := line(e.Message)
	if m.form != nil && (r.action == actProjectAdd || r.action == actProjectRename) {
		m.form.busy = false
		m.form.message = render.Variant(r.action == actProjectRename, m.tr("Cannot rename: ", "无法重命名：")+msg, m.tr("Cannot save project: ", "无法保存项目：")+msg)
		return nil
	}
	m.fail(fmt.Sprintf(m.tr("Project action failed (%s): ", "项目操作失败（%s）："), e.Code) + msg)
	// The list may have changed under us (another client or daemon edited it).
	return m.call(request{method: proto.MethodProjectsList, action: actProjectSwitch}, nil)
}

// switchProject also records the selection as most recently used.
func (m *Model) switchProject(ref proto.ProjectRef) tea.Cmd {
	m.selected = ref
	m.picker = nil
	use := m.call(request{method: proto.MethodProjectsUse, action: actProjectSwitch}, ref)
	return tea.Batch(use, m.setProject(ref.Cwd))
}

// Changing the composer directory never scopes workspace history.
func (m *Model) setProject(cwd string) tea.Cmd {
	if cwd == "" || cwd == m.opts.Cwd {
		return nil
	}
	m.setDraftCwd(cwd)
	var lookup tea.Cmd
	if m.startup && m.opts.Continue && (m.startupHistory || m.recentPages.busy) {
		// The exact lookup was for the launch directory, not this project.
		m.startupHistory = false
		m.recent, m.recentPages = nil, recentPager{}
		lookup = m.history()
	}
	return tea.Batch(m.refreshDraftContext(), lookup, m.restartProjectResume())
}

func (m *Model) setDraftCwd(cwd string) {
	if cwd == m.opts.Cwd {
		return
	}
	m.dismissWorktree()
	m.opts.Cwd = cwd
	// The composer can be behind a live session. Move only its
	// execution context; no pending operation or session follows the picker.
	if t := m.newEditor(); t != nil {
		t.setDraftTarget(cwd, cwd)
	}
}

// ---- dropdown ----

func (m *Model) openProjectPicker() tea.Cmd {
	return m.openProjectPickerAt(false)
}

func (m *Model) openProjectPickerAt(fromDraft bool) tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(true, func() tea.Cmd { return m.openProjectPickerAt(fromDraft) })
	}
	if !m.projectsKnown {
		return m.warn(m.tr("Project list unavailable · using the current directory ", "项目列表暂不可用 · 使用当前目录 ") + m.displayPath(m.opts.Cwd))
	}
	dismiss, ok := m.dismissModals()
	if !ok {
		return nil
	}
	m.sideFocus = false
	sel := max(m.projectIndex(), 0)
	m.picker = &cardSelection{selected: sel, more: -1, fromDraft: fromDraft}
	return tea.Batch(dismiss, m.call(request{method: proto.MethodProjectsList, action: actProjectSwitch}, nil))
}

func (m *Model) draftPicker() bool {
	return m.picker != nil && m.picker.fromDraft
}

func (m *Model) projectDialogWidth() (x, width int) {
	px, pw := 0, max(1, m.width)
	if m.draftPicker() && m.lay.mainW > 0 {
		px, pw = m.lay.mainX, m.lay.mainW
	} else if m.lay.sideW > 0 {
		px, pw = 0, m.lay.sideW
	}
	width = min(32, max(1, pw-2))
	return px + (pw-width)/2, width
}

func (m *Model) projectRow() int {
	_, _, layout := m.sidebarLayout(m.height)
	return layout.NewRow
}

func (m *Model) projectDialogY(height int) int {
	if m.draftPicker() && m.lay.bodyHeight >= height {
		return m.lay.bodyTop + (m.lay.bodyHeight-height)/2
	}
	if m.draftPicker() || m.lay.sideW <= 0 {
		return max(0, (m.height-height)/2)
	}
	return max(0, min(m.projectRow()+1, m.height-1-height))
}

func (m *Model) pickerBox() projBox {
	d := m.picker
	if d.actionsOnly {
		return m.sidebarActionBox(sidebarProjectLabelWidth, len(projectActions), d.moreAction)
	}
	x, width := m.projectDialogWidth()
	available := m.height
	if !m.draftPicker() && m.lay.sideW > 0 {
		available = max(4, m.height-m.projectRow()-2) // fit below the selector
	}
	count := min(len(m.projects), 8, max(0, (available-4)/2))
	height := min(available, 4+2*count)
	start := min(max(0, d.selected-count+1), len(m.projects)-count)
	return projBox{x: x, y: m.projectDialogY(height), width: width, height: height, inner: max(0, width-4), count: count, start: max(0, start), framed: true}
}

// cardAt resolves project and daemon cards. The daemon ⋯ target includes
// an extra cell on either side of the glyph.
func (b projBox) cardAt(x, y int) (index int, more bool) {
	row := y - b.y - 1 - b.headerRows
	if x < b.x || x >= b.x+b.width || row < 0 || row >= 2*b.count {
		return -1, false
	}
	end := b.x + 1 + b.inner
	start := end - render.ProjectMoreWidth(b.inner, true)
	more = row%2 == 0 && start < end && x >= start-b.morePadding && x < end+b.morePadding
	return b.start + row/2, more
}

// moreRect covers the clickable rows, excluding the sidebar menu frame.
func (b projBox) moreRect(index int) (x, y, width int) {
	if b.actionsOnly {
		return b.x + b.border(), b.y + b.border(), b.inner
	}
	if index < b.start || index >= b.start+b.count || render.ProjectMoreWidth(b.inner, true) == 0 {
		return 0, 0, 0
	}
	width = min(max(projectActionWidth, b.actionWidth), b.inner)
	return b.x + 2 + b.inner - width, b.y + b.headerRows + 2 + 2*(index-b.start), width
}

func (b projBox) moreActionAt(index, x, y int) int {
	return b.actionAt(index, x, y, len(projectActions))
}

func (b projBox) actionAt(index, x, y, count int) int {
	left, top, width := b.moreRect(index)
	first := 0
	if b.actionsOnly {
		first, count = b.start, b.count
	}
	if width == 0 || x < left || x >= left+width || y < top || y >= top+count {
		return -1
	}
	return first + y - top
}

func (m *Model) projectListRows(b projBox) []string {
	d := m.picker
	if b.width < 5 || b.height < 2 {
		return nil
	}
	th := m.opts.Theme
	hovered, moreHovered := -1, false
	if s := m.side; s.pointerKnown {
		hovered, moreHovered = b.cardAt(s.pointerX, s.pointerY)
	}
	if d.more >= b.start && d.more < b.start+b.count {
		hovered = d.more
	}
	current := m.projectIndex()
	var body []string
	for i := b.start; i < b.start+b.count; i++ {
		p := m.projects[i]
		body = append(body, render.ProjectCard(p.Name, render.DisplayPath(p.Cwd, m.info.Home), b.inner, i == current, i == d.selected, i == hovered, i == hovered && moreHovered, th)...)
	}
	return m.cardFrame(body, b, m.tr("  + Add Project…", "  + 添加项目…"), d.selected == len(m.projects))
}

func (m *Model) pickerRows(b projBox) []string {
	d := m.picker
	var rows []string
	if !b.actionsOnly {
		rows = m.projectListRows(b)
	}
	if d.more >= 0 && d.more < len(m.projects) {
		labels := make([]string, len(projectActions))
		for i, action := range projectActions {
			labels[i] = m.say(action)
		}
		if m.projects[d.more].Pinned {
			labels[0] = m.tr("Unpin", "取消置顶")
		}
		if b.actionsOnly {
			return m.sidebarProjectActionRows(b, labels, d.moreAction)
		}
		m.paintCardActions(b, rows, *d, labels)
	}
	return rows
}

func (m *Model) cardFrame(body []string, b projBox, add string, selected bool) []string {
	th := m.opts.Theme
	add = render.SidebarHoverText(add, th)
	add = render.Variant(selected, "\x1b[1m"+add+"\x1b[22m", add)
	return m.boxFrame(append(body, paint(strings.Repeat("─", b.inner), th.Border), add), b.width, b.height, true)
}

func (m *Model) paintCardActions(b projBox, rows []string, d cardSelection, labels []string) {
	x, y, width := b.moreRect(d.more)
	if width == 0 {
		return
	}
	x -= b.x
	for i, label := range labels {
		row := y - b.y + i
		if row >= len(rows) {
			break
		}
		color := render.Variant(i == d.moreAction, m.opts.Theme.Accent, m.opts.Theme.Text)
		l := paint("│"+fit(" "+label, width-1), color)
		rows[row] = backdrop(rows[row], 0, x) + l + backdrop(rows[row], x+width, b.width)
	}
}

func (m *Model) chooseProject(index int) tea.Cmd {
	if index >= len(m.projects) {
		m.picker = nil
		m.openProjectForm(false, nil)
		return nil
	}
	return m.switchProject(refOf(m.projects[index]))
}

func (m *Model) closeProjectActions() {
	if m.picker.actionsOnly {
		m.picker = nil
	} else {
		m.picker.more = -1
	}
}

func (m *Model) chooseProjectAction(action int) tea.Cmd {
	i := m.picker.more
	m.closeProjectActions()
	if i < 0 || i >= len(m.projects) {
		return nil
	}
	p := m.projects[i]
	switch action {
	case 0:
		return m.call(request{method: proto.MethodProjectsPin, action: actProjectPin, draft: p.Name, cwd: p.Cwd}, proto.ProjectPinParams{ProjectRef: refOf(p), Pinned: !p.Pinned})
	case 1:
		ref := refOf(p)
		m.openProjectForm(false, &ref)
		return nil
	}
	message := fmt.Sprintf(m.tr("Only removes %s from the list; no directory or session is deleted.", "仅从列表中移除 %s，不会删除目录或会话。"), line(p.Name))
	m.confirmRemoval("project-delete", m.tr("Delete project?", "删除项目？"), message, func(m *Model) tea.Cmd {
		return m.call(request{method: proto.MethodProjectsDelete, action: actProjectDelete}, refOf(p))
	})
	return nil
}

func (m *Model) pickerClick(x, y int) tea.Cmd {
	d := m.picker
	b := m.pickerBox()
	if d.more >= 0 {
		if action := b.moreActionAt(d.more, x, y); action >= 0 {
			return m.chooseProjectAction(action)
		}
		if !b.actionsOnly || !b.contains(x, y) {
			m.closeProjectActions()
		}
		return nil
	}
	i, more := b.cardAt(x, y)
	switch {
	case !b.contains(x, y):
		m.picker = nil
	case i >= 0:
		s := m.side
		hovered, _ := b.cardAt(s.pointerX, s.pointerY)
		if more && s.pointerKnown && hovered == i {
			d.more, d.moreAction = i, 0
			return nil
		}
		return m.chooseProject(i)
	case y-b.y == 2+2*b.count:
		return m.chooseProject(len(m.projects))
	}
	return nil
}

func (m *Model) pickerKey(ch string) tea.Cmd {
	d := m.picker
	match := m.opts.Keys.Matcher(ch)
	b := m.pickerBox()
	if d.more >= 0 {
		if _, _, w := b.moreRect(d.more); w == 0 {
			m.closeProjectActions()
			return nil
		}
		if action := d.actionKey(match, ch, len(projectActions)); action >= 0 {
			return m.chooseProjectAction(action)
		}
		if d.actionsOnly && d.more < 0 {
			m.picker = nil
		}
		return nil
	}
	switch {
	case ch == "right" && d.selected < len(m.projects):
		if _, _, w := b.moreRect(d.selected); w > 0 {
			d.more, d.moreAction = d.selected, 0
		}
	case match("tui.select.cancel"):
		m.picker = nil
	case match("tui.select.confirm"):
		return m.chooseProject(d.selected)
	default:
		if delta := selectionDelta(match, b.count); delta != 0 {
			d.selected = max(0, min(d.selected+delta, len(m.projects)))
		}
	}
	return nil
}

func (d *cardSelection) actionKey(match func(string) bool, ch string, n int) int {
	switch step := selectionStep(match); {
	case match("tui.select.cancel") || ch == "left":
		d.more = -1
	case step != 0:
		d.moreAction = (d.moreAction + step + n) % n
	case match("tui.select.confirm"):
		return d.moreAction
	}
	return -1
}

// ---- add / rename form ----

func (m *Model) newFieldEditor() input.Editor {
	e := input.New()
	e.Area.SetStyles(m.editorStyles())
	e.Area.Placeholder = ""
	return e
}

// openProjectForm opens Add Project (rename == nil) or the rename form.
// startup selects the setup prompt for an unknown launch directory.
func (m *Model) openProjectForm(startup bool, rename *proto.ProjectRef) {
	f := &projectForm{name: m.newFieldEditor(), path: m.newFieldEditor(), startup: startup, rename: rename}
	f.name.Area.Focus()
	switch {
	case rename != nil:
		f.name.SetValue(render.Clean(rename.Name))
	case startup:
		if base := filepath.Base(m.launchCwd); base != "." && base != string(filepath.Separator) {
			f.name.SetValue(render.Clean(base))
		}
	}
	f.path.SetValue(render.Clean(m.displayPath(m.opts.Cwd)))
	f.path.Area.Blur()
	m.form = f
	m.sideFocus = false
}

func (m *Model) formBox() projBox {
	f := m.form
	b := projBox{}
	paneHeight := m.height
	centred := f.startup || f.rename == nil
	if centred {
		x, w := 0, m.width
		switch {
		case f.startup:
			paneHeight = max(1, m.lay.bodyHeight)
			x, w = m.lay.paneX, max(1, m.width-m.lay.sideW)
			if paneHeight >= 11 {
				b.message = []string{m.tr("Set up a project", "设置项目"), m.tr("No project for this directory.", "此目录还没有项目。")}
			}
		case m.lay.mainW > 0:
			x, w = m.lay.mainX, m.lay.mainW
		}
		b.width = min(40, max(1, w-2))
		b.x = x + (w-b.width)/2
	} else {
		b.x, b.width = m.projectDialogWidth()
		b.message = []string{m.tr("Rename project", "重命名项目")}
	}
	b.framed = b.width >= 8 && paneHeight >= 9
	b.inner = b.width - 4*b.border()
	b.height = min(paneHeight, b.actionRow(f)+1+2*b.border())
	if centred {
		// Use the body for placement, not sizing: on short screens the
		// form can extend over the editor to keep its buttons visible.
		if !f.startup && m.lay.bodyHeight >= b.height {
			b.y = m.lay.bodyTop + (m.lay.bodyHeight-b.height)/2
		} else {
			b.y = max(0, (paneHeight-b.height)/2)
		}
	} else {
		b.y = m.projectDialogY(b.height)
	}
	return b
}

func (b projBox) contentWidth() int { return max(1, b.inner-4) }

func (m *Model) formLabels() (string, string) {
	switch {
	case m.form.rename != nil:
		return m.tr("Save", "保存"), m.tr("Cancel", "取消")
	case m.form.startup:
		return m.tr("Create project", "创建项目"), ""
	}
	return m.addFormLabels()
}

func (m *Model) addFormLabels() (string, string) {
	return m.tr("+ Add", "+ 添加"), m.tr("Close", "关闭")
}

func (f *projectForm) editor(path bool) *input.Editor {
	return render.Variant(path, &f.path, &f.name)
}

func (f *projectForm) editable() bool {
	return !f.busy && !(f.pathActive && (f.startup || f.rename != nil))
}

func (b projBox) border() int { return render.Variant(b.framed, 1, 0) }

// Field labels, editor cursors and button hits all use body-relative rows.
func (b projBox) fieldRow(path bool) int       { return len(b.message) + render.Variant(path, 3, 1) }
func (b projBox) actionRow(f *projectForm) int { return b.fieldRow(f.rename == nil) + 3 }
func (b projBox) fieldX() int                  { return b.x + 2*b.border() + 2 }

func (m *Model) formRows(b projBox) []string {
	f := m.form
	th := m.opts.Theme
	padded := func(s string) string { return formIndent + fit(s, b.contentWidth()) }
	var body []string
	for i, l := range b.message {
		color := render.Variant(i == 0, th.Accent, th.Muted)
		body = append(body, padded(paint(l, color)))
	}
	for i, label := range []string{m.tr("Name", "名称"), m.tr("Path", "路径")} {
		path := i == 1
		if path && f.rename != nil {
			break
		}
		color := render.Variant(path == f.pathActive, th.Text, th.Muted)
		if path && f.startup {
			body = append(body, padded(paint(label, color)), padded(paint(m.displayPath(m.launchCwd), th.Muted)))
			continue
		}
		e := f.editor(path)
		e.Resize(b.contentWidth(), 1)
		field, _, _ := strings.Cut(e.View(), "\n")
		labelRow, valueRow := formFieldRows(label, field, b.contentWidth(), color)
		body = append(body, labelRow, valueRow)
	}
	hint := f.message
	if hint == "" {
		cancel := m.keyLabel("tui.select.cancel")
		hint = render.Variant(f.pathActive && f.candidate != "", "tab "+f.candidate, m.tr("tab next · ", "tab 切换 · ")+cancel+m.tr(" close", " 关闭"))
		if f.rename != nil {
			hint = m.popupConfirmKey() + m.tr(" save · ", " 保存 · ") + cancel + m.tr(" cancel", " 取消")
		}
		if f.startup {
			hint = m.popupConfirmKey() + " / " + cancel + m.tr(" create project", " 创建项目")
		}
	}
	add, closeLabel := m.formLabels()
	body = append(body, paint(strings.Repeat("─", b.inner), th.Border), padded(paint(render.Clean(hint), th.Muted)), formActionRow(add, closeLabel, b.contentWidth(), th))
	if !b.framed {
		return fitRows(body, b.width, b.height)
	}
	return m.boxFrame(body, b.width, b.height, true)
}

// formActionAt maps a click to the action row's labels.
func (m *Model) formActionAt(b projBox, x, y int) string {
	if y < b.y || y >= b.y+b.height || y-b.y-b.border() != b.actionRow(m.form) {
		return ""
	}
	x -= b.fieldX()
	if x < 0 || x >= b.contentWidth() {
		return ""
	}
	add, closeLabel := m.formLabels()
	switch {
	case x < ansi.StringWidth(add):
		return projectAddLabel
	case closeLabel != "" && x >= ansi.StringWidth(add)+2 && x < ansi.StringWidth(add)+2+ansi.StringWidth(closeLabel):
		return projectCloseLabel
	}
	return ""
}

func (m *Model) focusField(path bool) {
	f := m.form
	if path && (f.startup || f.rename != nil) {
		return
	}
	f.editor(f.pathActive).Area.Blur()
	f.pathActive = path
	f.editor(path).Area.Focus()
}

func (m *Model) formClick(x, y int) tea.Cmd {
	if m.form.busy {
		return nil
	}
	b := m.formBox()
	switch m.formActionAt(b, x, y) {
	case projectAddLabel:
		return m.finishProject()
	case projectCloseLabel:
		m.form = nil
		return nil
	}
	if !b.contains(x, y) {
		return nil
	}
	// Both the label and editor focus a field. The first label is row zero
	// inside the form body.
	row := y - b.y - b.border() - len(b.message)
	if row >= 0 && row < 4 {
		m.focusField(row >= 2)
	}
	return nil
}

func (m *Model) formKey(k tea.KeyPressMsg, ch string) tea.Cmd {
	f := m.form
	match := m.opts.Keys.Matcher(ch)
	switch {
	case f.busy:
		if match("app.clear") || ch == "ctrl+c" {
			return m.confirmQuitOnClear()
		}
		return nil
	case match("tui.select.cancel"):
		if f.startup {
			return m.finishProject()
		}
		m.form = nil
		return nil
	case match("tui.input.submit") || match("tui.select.confirm"):
		return m.finishProject()
	case ch == "shift+tab" || match("tui.input.tab") || ch == "tab":
		if ch != "shift+tab" && f.pathActive && f.candidate != "" {
			f.path.SetValue(render.Clean(f.candidate))
			f.candidate = ""
			return m.pathQuery()
		}
		m.focusField(!f.pathActive)
		return nil
	}
	e := f.editor(f.pathActive)
	if !f.editable() {
		return nil
	}
	before := e.Value()
	action := m.opts.Keys.EditorAction(ch, false)
	if action == "" && match("tui.input.newLine") {
		return nil
	}
	cmd := e.Update(action, k)
	if e.Value() != before {
		f.message = ""
		if f.pathActive {
			return tea.Batch(cmd, m.pathQuery())
		}
	}
	return cmd
}

func (m *Model) formPaste(content string) tea.Cmd {
	f := m.form
	if !f.editable() {
		return nil
	}
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r", ""), "\n", " ")
	e := f.editor(f.pathActive)
	cmd := e.Update("", tea.PasteMsg{Content: content})
	if f.pathActive {
		return tea.Batch(cmd, m.pathQuery())
	}
	return cmd
}

// pathQuery completes the typed path on the daemon host (fs.dirs).
func (m *Model) pathQuery() tea.Cmd {
	f := m.form
	text := strings.TrimSpace(f.path.Value())
	m.popupVersion++
	f.version, f.candidate = m.popupVersion, ""
	if !typedPath(text) {
		return nil
	}
	return m.call(request{method: proto.MethodFSDirs, action: actProjectPath, version: f.version}, proto.FSDirsParams{Path: text})
}

func typedPath(s string) bool {
	return strings.HasPrefix(s, "/") || s == "~" || strings.HasPrefix(s, "~/")
}

func (m *Model) formDirsReady(r request, v proto.FSDirsResult) {
	f := m.form
	if f == nil || r.version != f.version {
		return
	}
	text := strings.TrimSpace(f.path.Value())
	prefix := render.Variant(!strings.HasSuffix(text, "/"), path.Base(text), "")
	for _, e := range v.Entries {
		if strings.HasPrefix(e, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		c := strings.TrimSuffix(m.displayPath(path.Join(v.Dir, e)), "/") + "/"
		if c != text {
			f.candidate = c
			return
		}
	}
}

// resolvePath makes a typed path absolute against the current project; "~"
// is expanded by the daemon.
func (m *Model) resolvePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || typedPath(p) {
		return strings.TrimSuffix(p, "/")
	}
	return path.Join(m.opts.Cwd, p)
}

func (m *Model) finishProject() tea.Cmd {
	f := m.form
	if f.busy {
		return nil
	}
	raw := f.name.Value()
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(raw, "\r\n") {
		f.message = m.tr("Name required (one line).", "需要名称（单行）。")
		m.focusField(false)
		return nil
	}
	if f.rename != nil {
		if m.conn != nil {
			f.busy = true
		}
		return m.call(request{method: proto.MethodProjectsRename, action: actProjectRename}, proto.ProjectRenameParams{ProjectRef: *f.rename, NewName: name})
	}
	cwd := m.launchCwd
	if !f.startup {
		cwd = m.resolvePath(f.path.Value())
	}
	if cwd == "" {
		f.message = m.tr("Root directory required.", "需要根目录。")
		m.focusField(true)
		return nil
	}
	if m.conn != nil {
		f.busy = true
	}
	return m.call(request{method: proto.MethodProjectsAdd, action: actProjectAdd, draft: name, cwd: cwd}, proto.ProjectAddParams{Name: name, Cwd: cwd})
}

// formCursor places the terminal cursor in the active field.
func (m *Model) formCursor(b projBox) *tea.Cursor {
	f := m.form
	if !f.editable() {
		return nil
	}
	c := f.editor(f.pathActive).Area.Cursor()
	if c == nil {
		return nil
	}
	c.X += b.fieldX()
	c.Y = b.y + b.border() + b.fieldRow(f.pathActive)
	if c.X >= m.width || c.Y < 0 || c.Y >= m.height {
		return nil
	}
	return c
}

// overlayProjects draws the dropdown and the form over the screen rows.
func (m *Model) overlayProjects(rows []string) *tea.Cursor {
	if m.picker != nil {
		b := m.pickerBox()
		overlayAtWidth(rows, m.pickerRows(b), b.x, b.y, m.width, b.width)
	}
	if m.form != nil {
		b := m.formBox()
		overlayAtWidth(rows, m.formRows(b), b.x, b.y, m.width, b.width)
		return m.formCursor(b)
	}
	return nil
}
