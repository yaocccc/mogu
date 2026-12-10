package tui

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Named projects, ported from pi-goui internal/core/ui/{project_picker.go,
// projects.go,project_more.go}: the list opens as a dropdown anchored under
// the sidebar's project header (centred only when no sidebar is shown), with
// pinning, a "⋯" menu (置顶/重命名/删除) and an Add Project form. The list is
// the daemon user's (projects.*, kept by the daemon); the selection is
// ours. Coordinates here are screen cells.

const (
	actProjectPath   = "project-path"
	actProjectAdd    = "project-add"
	actProjectRename = "project-rename"
	actProjectSwitch = "project-switch"
	actProjectPin    = "project-pin"
	actProjectDelete = "project-delete"
)

// projectActions is the ⋯ menu; Pin reads Unpin on a pinned project.
var projectActions = [...]text{{"Pin", "置顶"}, {"Rename", "重命名"}, {"Delete", "删除"}}

// projectAddLabel and projectCloseLabel identify the form's action labels;
// formLabels gives their localized text.
const projectAddLabel = "+ Add"
const projectCloseLabel = "Close"

type projectPicker struct {
	selected   int // len(projects) is the "+ Add Project…" row
	more       int // project whose ⋯ menu is open, -1 for none
	moreAction int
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
	return slices.IndexFunc(m.projects, func(p proto.Project) bool {
		return p.Name == m.selected.Name && filepath.Clean(p.Cwd) == filepath.Clean(m.selected.Cwd)
	})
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
	if m.localCwd != "" && m.localCwd != m.launchCwd {
		return []string{m.localCwd, m.launchCwd}
	}
	return []string{m.launchCwd}
}

// pickerRef identifies the dropdown row: a project, or the Add row.
type pickerRef struct {
	ref proto.ProjectRef
	add bool
	ok  bool
}

func (m *Model) pickerRef(i int) pickerRef {
	switch {
	case i == len(m.projects):
		return pickerRef{add: true, ok: true}
	case i >= 0 && i < len(m.projects):
		return pickerRef{ref: refOf(m.projects[i]), ok: true}
	}
	return pickerRef{}
}

// pickerIndex finds r in the current list, or -1.
func (m *Model) pickerIndex(r pickerRef) int {
	switch {
	case !r.ok:
		return -1
	case r.add:
		return len(m.projects)
	}
	return slices.IndexFunc(m.projects, func(p proto.Project) bool {
		return p.Name == r.ref.Name && filepath.Clean(p.Cwd) == filepath.Clean(r.ref.Cwd)
	})
}

// projectsReady applies a new list (response or projects.changed), keeping
// the selection by name and directory.
func (m *Model) projectsReady(v proto.ProjectsResult) tea.Cmd {
	m.projectsKnown = true
	var selected, more pickerRef
	if d := m.picker; d != nil {
		selected, more = m.pickerRef(d.selected), m.pickerRef(d.more)
	}
	m.projects = v.Projects
	if d := m.picker; d != nil {
		// The list may be reordered or edited: keep the highlighted row and
		// the ⋯ menu on the same project, never on whatever took its place.
		if i := m.pickerIndex(selected); i >= 0 {
			d.selected = i
		} else {
			d.selected = min(max(0, d.selected), len(m.projects))
		}
		if i := m.pickerIndex(more); i >= 0 && !more.add {
			d.more = i
		} else {
			d.more = -1
		}
	}
	if m.selected.Cwd != "" && m.projectIndex() < 0 {
		// Deleted or renamed elsewhere: follow the same directory, else none.
		i := slices.IndexFunc(m.projects, func(p proto.Project) bool { return filepath.Clean(p.Cwd) == filepath.Clean(m.selected.Cwd) })
		if i >= 0 {
			m.selected = refOf(m.projects[i])
		} else {
			m.selected = proto.ProjectRef{}
		}
	}
	return nil
}

func (m *Model) projectsResponse(r request, v proto.ProjectsResult) tea.Cmd {
	cmd := m.projectsReady(v)
	switch r.action {
	case "":
		if m.askedSetup {
			return cmd
		}
		m.askedSetup = true
		// Select the project of this client's workspace for this client only:
		// no projects.use, so other clients and the shared order are kept.
		if i, local := preferredProject(m.projects, m.launchDirs()...); local {
			m.selected = refOf(m.projects[i])
			if switched := m.setProject(m.projects[i].Cwd); switched != nil {
				return tea.Batch(cmd, switched)
			}
			return tea.Batch(cmd, m.settleStartup())
		}
		// pi-goui asks to name a project for an unknown launch directory.
		m.openProjectForm(true, nil)
		return tea.Batch(cmd, m.settleStartup())
	case actProjectAdd:
		m.form = nil
		ref := proto.ProjectRef{Name: r.draft, Cwd: r.cwd}
		if i := slices.IndexFunc(m.projects, func(p proto.Project) bool {
			return p.Name == ref.Name && filepath.Clean(p.Cwd) == filepath.Clean(ref.Cwd)
		}); i >= 0 {
			ref = refOf(m.projects[i])
		} else if i := slices.IndexFunc(m.projects, func(p proto.Project) bool { return filepath.Clean(p.Cwd) == filepath.Clean(ref.Cwd) }); i >= 0 {
			ref = refOf(m.projects[i])
		}
		m.picker = nil
		return tea.Batch(cmd, m.switchProject(ref))
	case actProjectRename:
		m.form = nil
	case actProjectPin:
		if m.picker != nil {
			if i := slices.IndexFunc(m.projects, func(p proto.Project) bool { return p.Name == r.draft && filepath.Clean(p.Cwd) == filepath.Clean(r.cwd) }); i >= 0 {
				m.picker.selected = i
			}
		}
	case actProjectDelete:
		if m.selected.Cwd == "" || m.projectIndex() < 0 {
			if i, _ := preferredProject(m.projects, m.launchDirs()...); i >= 0 {
				return tea.Batch(cmd, m.switchProject(refOf(m.projects[i])))
			}
		}
	}
	return cmd
}

// projectsUnsupported: an older daemon. The directory alone is the project.
func (m *Model) projectsUnsupported(e *proto.Error) tea.Cmd {
	m.projectsKnown = false
	m.askedSetup = true
	return m.settleStartup()
}

func (m *Model) projectsFailed(r request, e *proto.Error) tea.Cmd {
	msg := line(e.Message)
	if m.form != nil && (r.action == actProjectAdd || r.action == actProjectRename) {
		m.form.busy = false
		m.form.message = m.tr("Cannot save project: ", "无法保存项目：") + msg
		if r.action == actProjectRename {
			m.form.message = m.tr("Cannot rename: ", "无法重命名：") + msg
		}
		return nil
	}
	m.fail(fmt.Sprintf(m.tr("Project action failed (%s): ", "项目操作失败（%s）："), e.Code) + msg)
	// The list may have changed under us (another client or daemon edited it).
	return m.call(request{method: proto.MethodProjectsList, action: actProjectSwitch}, nil)
}

// switchProject selects a project: RECENTS, the header, the branch and new
// drafts follow its directory, and it becomes the most recently used.
func (m *Model) switchProject(ref proto.ProjectRef) tea.Cmd {
	m.selected = ref
	m.picker = nil
	use := m.call(request{method: proto.MethodProjectsUse, action: actProjectSwitch}, ref)
	return tea.Batch(use, m.setProject(ref.Cwd))
}

// setProject switches the current project directory: RECENTS, the project
// header, the branch, drafts and their model preview follow it.
func (m *Model) setProject(cwd string) tea.Cmd {
	if cwd == "" || cwd == m.opts.Cwd {
		return nil
	}
	m.opts.Cwd = cwd
	m.side.historyOffset = 0
	m.recent = nil
	for _, t := range m.tabs {
		if t.draftOnly() {
			t.cwd = cwd
		}
	}
	return tea.Batch(m.refreshLater(), m.requestGit(), m.requestPreview(cwd))
}

// ---- dropdown ----

func (m *Model) openProjectPicker() tea.Cmd {
	if !m.projectsKnown {
		m.warn(m.tr("This daemon has no project list (projects.*) · using the current directory ", "该 daemon 不支持项目列表（projects.*）· 使用当前目录 ") + m.displayPath(m.opts.Cwd))
		return nil
	}
	m.dropModals(func(p *popup) bool { return p.dialog == "" })
	m.sideFocus = false
	sel := m.projectIndex()
	if sel < 0 {
		sel = 0
	}
	m.picker = &projectPicker{selected: sel, more: -1}
	return m.call(request{method: proto.MethodProjectsList, action: actProjectSwitch}, nil)
}

// projectPane is the pane project dialogs belong to: the sidebar when
// shown, otherwise the main pane.
func (m *Model) projectPane() (x, width int, sidebar bool) {
	if m.lay.sideW > 0 {
		return m.sideX(), m.lay.sideW, true
	}
	return m.lay.mainX, max(1, m.width-m.lay.sideW), false
}

func (m *Model) projectDialogWidth(maxWidth int) (x, width int) {
	px, pw, _ := m.projectPane()
	width = min(maxWidth, max(1, pw-2))
	return px + (pw-width)/2, width
}

func (m *Model) projectRow() int {
	ctx, _ := m.sidebarContext(m.height)
	return render.SidebarGeometry(m.height, ctx).ProjectRow
}

func (m *Model) projectDialogY(height int) int {
	if _, _, sidebar := m.projectPane(); !sidebar {
		return max(0, (m.height-height)/2)
	}
	return max(0, min(m.projectRow()+1, m.height-1-height))
}

func (m *Model) pickerBox() projBox {
	d := m.picker
	x, width := m.projectDialogWidth(32)
	available := m.height
	if _, _, sidebar := m.projectPane(); sidebar {
		available = max(4, m.height-m.projectRow()-2) // fit below the selector
	}
	count := min(len(m.projects), 8, max(0, (available-4)/2))
	height := min(available, 4+2*count)
	start := min(max(0, d.selected-count+1), len(m.projects)-count)
	return projBox{x: x, y: m.projectDialogY(height), width: width, height: height, inner: max(0, width-4), count: count, start: max(0, start), framed: true}
}

func (b projBox) projectAt(x, y int) int {
	row := y - b.y
	if x >= b.x && x < b.x+b.width && row >= 1 && row < 1+2*b.count {
		return b.start + (row-1)/2
	}
	return -1
}

func (b projBox) onMore(x, y int) bool {
	end := b.x + 2 + b.inner - 1
	return b.projectAt(x, y) >= 0 && (y-b.y)%2 == 1 && x >= end-render.ProjectMoreWidth(b.inner, true) && x < end
}

// moreRect places the actions right under the ⋯, inside the dropdown.
func (b projBox) moreRect(index int) (x, y, width int) {
	if index < b.start || index >= b.start+b.count || render.ProjectMoreWidth(b.inner, true) == 0 {
		return 0, 0, 0
	}
	width = min(11, b.inner)
	return b.x + 2 + b.inner - width, b.y + 2 + 2*(index-b.start), width
}

func (b projBox) moreActionAt(index, x, y int) int {
	left, top, width := b.moreRect(index)
	if width == 0 || x < left || x >= left+width || y < top || y >= top+len(projectActions) {
		return -1
	}
	return y - top
}

func (m *Model) projectFrame(body []string, b projBox) []string {
	border := func(s string) string { return paint(s, m.opts.Theme.Border) }
	pad := strings.Repeat(" ", max(0, (b.width-b.inner-2)/2))
	rows := []string{border("┌" + strings.Repeat("─", max(0, b.width-2)) + "┐")}
	for _, l := range fitRows(body, b.inner, max(0, b.height-2)) {
		rows = append(rows, border("│")+pad+l+pad+border("│"))
	}
	rows = append(rows, border("└"+strings.Repeat("─", max(0, b.width-2))+"┘"))
	return frames.Gradient("sidebar", rows, b.width, m.opts.Theme)
}

func (m *Model) pickerRows(b projBox) []string {
	d := m.picker
	if b.width < 5 || b.height < 2 {
		return nil
	}
	th := m.opts.Theme
	hovered, moreHovered := -1, false
	if s := m.side; s.pointerKnown {
		hovered = b.projectAt(s.pointerX, s.pointerY)
		moreHovered = b.onMore(s.pointerX, s.pointerY)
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
	action := render.SidebarHoverText(m.tr("  + Add Project…", "  + 添加项目…"), th)
	if d.selected == len(m.projects) {
		action = "\x1b[1m" + action + "\x1b[22m"
	}
	body = append(body, paint(strings.Repeat("─", b.inner), th.Border), action)
	rows := m.projectFrame(body, b)
	m.paintProjectMore(b, rows)
	return rows
}

func (m *Model) paintProjectMore(b projBox, rows []string) {
	d := m.picker
	if d.more < 0 || d.more >= len(m.projects) {
		return
	}
	x, y, width := b.moreRect(d.more)
	if width == 0 {
		return
	}
	x -= b.x
	for i, action := range projectActions {
		label := m.say(action)
		if i == 0 && m.projects[d.more].Pinned {
			label = m.tr("Unpin", "取消置顶")
		}
		row := y - b.y + i
		if row >= len(rows) {
			break
		}
		color := m.opts.Theme.Text
		if i == d.moreAction {
			color = m.opts.Theme.Accent
		}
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

func (m *Model) chooseProjectAction(action int) tea.Cmd {
	d := m.picker
	i := d.more
	d.more = -1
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
	c := newPopup(kindConfirm, m.tr("Delete project?", "删除项目？"))
	c.tag, c.message = "project-delete", fmt.Sprintf(m.tr("Only removes %s from the list; no directory or session is deleted.", "仅从列表中移除 %s，不会删除目录或会话。"), line(p.Name))
	c.options = []option{{label: m.tr("Delete", "删除"), value: "yes"}, {label: m.tr("Cancel", "取消"), value: "no"}}
	c.selected = 1
	c.choose = func(m *Model, o option) tea.Cmd {
		if o.value != "yes" {
			return nil
		}
		return m.call(request{method: proto.MethodProjectsDelete, action: actProjectDelete}, refOf(p))
	}
	m.push(c)
	return nil
}

func (m *Model) pickerClick(x, y int) tea.Cmd {
	d := m.picker
	b := m.pickerBox()
	if d.more >= 0 {
		if action := b.moreActionAt(d.more, x, y); action >= 0 {
			return m.chooseProjectAction(action)
		}
		d.more = -1
		return nil
	}
	row := y - b.y
	index := b.projectAt(x, y)
	switch {
	case !b.contains(x, y):
		m.picker = nil
	case index >= 0:
		s := m.side
		visible := s.pointerKnown && b.projectAt(s.pointerX, s.pointerY) == index
		if visible && b.onMore(x, y) {
			d.more, d.moreAction = index, 0
			return nil
		}
		return m.chooseProject(index)
	case row == 2+2*b.count:
		return m.chooseProject(len(m.projects))
	}
	return nil
}

func (m *Model) pickerKey(ch string) tea.Cmd {
	d := m.picker
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	b := m.pickerBox()
	if d.more >= 0 {
		if _, _, w := b.moreRect(d.more); w == 0 {
			d.more = -1
			return nil
		}
		switch {
		case match("tui.select.cancel") || ch == "left":
			d.more = -1
		case match("tui.select.up"):
			d.moreAction = (d.moreAction + len(projectActions) - 1) % len(projectActions)
		case match("tui.select.down"):
			d.moreAction = (d.moreAction + 1) % len(projectActions)
		case match("tui.select.confirm"):
			return m.chooseProjectAction(d.moreAction)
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
	case match("tui.select.up"):
		d.selected = max(0, d.selected-1)
	case match("tui.select.down"):
		d.selected = min(len(m.projects), d.selected+1)
	case match("tui.select.pageUp"):
		d.selected = max(0, d.selected-max(1, b.count))
	case match("tui.select.pageDown"):
		d.selected = min(len(m.projects), d.selected+max(1, b.count))
	}
	return nil
}

// ---- add / rename form ----

func (m *Model) newFieldEditor() input.Editor {
	e := input.New()
	e.Area.SetStyles(m.editorStyles())
	e.Area.Placeholder = ""
	return e
}

// openProjectForm opens Add Project (rename == nil) or the rename form.
// startup is pi-goui's "Set up a project" for an unknown launch directory.
func (m *Model) openProjectForm(startup bool, rename *proto.ProjectRef) {
	f := &projectForm{name: m.newFieldEditor(), path: m.newFieldEditor(), startup: startup, rename: rename}
	f.name.Area.Focus()
	switch {
	case rename != nil:
		f.name.SetValue(rename.Name)
	case startup:
		if base := filepath.Base(m.launchCwd); base != "." && base != string(filepath.Separator) {
			f.name.SetValue(base)
		}
	}
	f.path.SetValue(m.displayPath(m.opts.Cwd))
	f.path.Area.Blur()
	m.form = f
	m.sideFocus = false
}

func (m *Model) formBox() projBox {
	f := m.form
	b := projBox{}
	paneHeight := m.height
	if f.startup {
		paneHeight = max(1, m.lay.bodyHeight)
		mainW := max(1, m.width-m.lay.sideW)
		b.width = min(40, max(1, mainW-2))
		b.x = m.lay.mainX + (mainW-b.width)/2
		if paneHeight >= 11 {
			b.message = []string{m.tr("Set up a project", "设置项目"), m.tr("No project for this directory.", "此目录还没有项目。")}
		}
	} else {
		b.x, b.width = m.projectDialogWidth(32)
		if f.rename != nil {
			b.message = []string{m.tr("Rename project", "重命名项目")}
		}
	}
	b.framed = b.width >= 8 && paneHeight >= 9
	b.inner = b.width
	if b.framed {
		b.inner = b.width - 4
	}
	rename := 0
	if f.rename != nil {
		rename = 1
	}
	framed := 0
	if b.framed {
		framed = 1
	}
	b.height = min(paneHeight, len(b.message)+7-2*rename+2*framed)
	if f.startup {
		b.y = max(0, (paneHeight-b.height)/2)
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
	return m.tr("+ Add", "+ 添加"), m.tr("Close", "关闭")
}

func (f *projectForm) editor(path bool) *input.Editor {
	if path {
		return &f.path
	}
	return &f.name
}

// fieldRow is the body row of a field's editor.
func (b projBox) fieldRow(path bool) int {
	if path {
		return len(b.message) + 3
	}
	return len(b.message) + 1
}

// clickRow is pi-goui's projectFieldRow: the last row (1-based) a click may
// hit to focus the field.
func (b projBox) clickRow(path bool) int {
	if path {
		return len(b.message) + 4
	}
	return len(b.message) + 2
}

func (m *Model) formRows(b projBox) []string {
	f := m.form
	th := m.opts.Theme
	padded := func(s string) string { return "  " + fit(s, b.contentWidth()) }
	var body []string
	for i, l := range b.message {
		color := th.Muted
		if i == 0 {
			color = th.Accent
		}
		body = append(body, padded(paint(l, color)))
	}
	for i, label := range []string{m.tr("Name", "名称"), m.tr("Path", "路径")} {
		path := i == 1
		if path && f.rename != nil {
			break
		}
		color := th.Muted
		if path == f.pathActive {
			color = th.Text
		}
		body = append(body, padded(paint(label, color)))
		if path && f.startup {
			body = append(body, padded(paint(m.displayPath(m.launchCwd), th.Muted)))
			continue
		}
		e := f.editor(path)
		e.Resize(b.contentWidth(), 1)
		field := ansi.Strip(fit(strings.Split(e.View(), "\n")[0], b.contentWidth()))
		body = append(body, "  \x1b[4m"+paint(field, color)+"\x1b[24m")
	}
	hint := f.message
	if hint == "" {
		hint = m.tr("Tab: next · Esc: close", "Tab：下一项 · Esc：关闭")
		if f.pathActive && f.candidate != "" {
			hint = "Tab: " + f.candidate
		}
		if ansi.StringWidth(hint) > b.contentWidth() && !f.pathActive {
			hint = m.tr("Tab next · Esc close", "Tab 切换 · Esc 关闭")
		}
		if f.rename != nil {
			hint = m.tr("Enter: save · Esc: cancel", "Enter：保存 · Esc：取消")
		}
		if f.startup {
			hint = m.tr("Enter / Esc: create project", "Enter / Esc：创建项目")
		}
	}
	add, closeLabel := m.formLabels()
	body = append(body, paint(strings.Repeat("─", b.inner), th.Border), padded(paint(render.Clean(hint), th.Muted)), padded(render.SidebarHoverText(strings.TrimSpace(add+"  "+closeLabel), th)))
	if !b.framed {
		return fitRows(body, b.width, b.height)
	}
	return m.projectFrame(body, b)
}

// formActionAt maps a click to the action row's labels.
func (m *Model) formActionAt(b projBox, x, y int) string {
	rename := 0
	if m.form.rename != nil {
		rename = 1
	}
	framed, unframed := 0, 0
	if b.framed {
		framed = 1
	} else {
		unframed = 1
	}
	if y < b.y || y >= b.y+b.height || y-b.y+unframed != len(b.message)+7-2*rename {
		return ""
	}
	x -= b.x + 2*framed + 2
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
	unframed := 0
	if !b.framed {
		unframed = 1
	}
	row := y - b.y + unframed
	switch {
	case row > len(b.message) && row <= b.clickRow(false):
		m.focusField(false)
	case row > b.clickRow(false) && row <= b.clickRow(true):
		m.focusField(true)
	}
	return nil
}

func (m *Model) formKey(k tea.KeyPressMsg, ch string) tea.Cmd {
	f := m.form
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	switch {
	case f.busy:
		return nil
	case match("tui.select.cancel"):
		if f.startup {
			return m.finishProject()
		}
		m.form = nil
		return nil
	case match("tui.input.submit") || match("tui.select.confirm"):
		return m.finishProject()
	case ch == "shift+tab":
		m.focusField(!f.pathActive)
		return nil
	case match("tui.input.tab") || ch == "tab":
		if f.pathActive && f.candidate != "" {
			f.path.SetValue(f.candidate)
			f.candidate = ""
			return m.pathQuery()
		}
		m.focusField(!f.pathActive)
		return nil
	}
	e := f.editor(f.pathActive)
	if f.pathActive && (f.startup || f.rename != nil) {
		return nil
	}
	before := e.Value()
	var cmd tea.Cmd
	handled := false
	for _, a := range m.opts.Keys.Actions() {
		if strings.HasPrefix(a, "tui.editor.") && match(a) {
			cmd, handled = e.Update(a, k), true
			break
		}
	}
	if !handled && !match("tui.input.newLine") {
		cmd = e.Update("", k)
	}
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
	if f.busy || (f.pathActive && (f.startup || f.rename != nil)) {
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
	prefix := ""
	if !strings.HasSuffix(text, "/") {
		prefix = path.Base(text)
	}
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
	raw := f.name.Value()
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsAny(raw, "\r\n") {
		f.message = m.tr("Name required (one line).", "需要名称（单行）。")
		m.focusField(false)
		return nil
	}
	if f.rename != nil {
		f.busy = true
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
	f.busy = true
	return m.call(request{method: proto.MethodProjectsAdd, action: actProjectAdd, draft: name, cwd: cwd}, proto.ProjectAddParams{Name: name, Cwd: cwd})
}

// formCursor places the terminal cursor in the active field.
func (m *Model) formCursor(b projBox) *tea.Cursor {
	f := m.form
	if f.busy || (f.pathActive && (f.startup || f.rename != nil)) {
		return nil
	}
	c := f.editor(f.pathActive).Area.Cursor()
	if c == nil {
		return nil
	}
	framed := 0
	if b.framed {
		framed = 1
	}
	c.X += b.x + 2*framed + 2
	c.Y = b.y + framed + b.fieldRow(f.pathActive)
	if c.X >= m.width || c.Y < 0 || c.Y >= m.height {
		return nil
	}
	return c
}

// overlayProjects draws the dropdown and the form over the screen rows.
func (m *Model) overlayProjects(rows []string) *tea.Cursor {
	draw := func(b projBox, box []string) {
		for i, l := range box {
			y := b.y + i
			if y < 0 || y >= len(rows) {
				continue
			}
			rows[y] = backdrop(rows[y], 0, b.x) + l + backdrop(rows[y], b.x+b.width, m.width)
		}
	}
	if m.picker != nil {
		b := m.pickerBox()
		draw(b, m.pickerRows(b))
	}
	if m.form != nil {
		b := m.formBox()
		draw(b, m.formRows(b))
		return m.formCursor(b)
	}
	return nil
}
