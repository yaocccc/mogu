package tui

import (
	"cmp"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// draftWorktree is a draft tab's Git worktree: an existing session
// directory (mode "existing", the tab's cwd), or one created on first send.
type draftWorktree struct {
	mode   string // "existing" or "create"
	path   string // session directory for mode == "existing"
	branch string // existing: display name; create: new or existing branch, empty = automatic name
	base   string // create: start point of a new branch (full ref)
}

const worktreeTag = "worktree"

func (t *tab) draftProjectCwd() string {
	return cmp.Or(t.projectCwd, t.cwd)
}

// inProject reports whether a session belongs to the project: created for
// it, or running in its directory.
func inProject(cwd, projectCwd, project string) bool {
	if project == "" {
		return false
	}
	p := filepath.Clean(project)
	return (cwd != "" && filepath.Clean(cwd) == p) || (projectCwd != "" && filepath.Clean(projectCwd) == p)
}

func displayBaseRef(ref string) string {
	if s, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return s
	}
	if s, ok := strings.CutPrefix(ref, "refs/remotes/"); ok {
		return s
	}
	return ref
}

func worktreeName(wt proto.GitWorktree) string {
	switch {
	case wt.Branch != "":
		return wt.Branch
	case wt.Head != "":
		return "@" + wt.Head
	}
	return baseName(wt.Path)
}

func (m *Model) setDraftWorktree(t *tab, wt *draftWorktree) tea.Cmd {
	if t == nil || !t.draftOnly() || t.sending || t.creating {
		return nil
	}
	base := cmp.Or(t.draftProjectCwd(), m.opts.Cwd)
	t.projectCwd, t.worktree = base, wt
	next := base
	if wt != nil && wt.mode == "existing" && wt.path != "" {
		next = wt.path
	}
	changed := t.cwd != next
	t.cwd, t.comp, t.dirty = next, completion{}, true
	if !changed || m.conn == nil {
		return nil
	}
	return m.requestPreview(next)
}

// openWorktreePicker lists the project's worktrees in a popup. The list is
// filled once by this popup's own fs.gitWorktrees reply.
func (m *Model) openWorktreePicker() tea.Cmd {
	if m.workspace != nil {
		return m.inWorkspace(true, m.openWorktreePicker)
	}
	if m.conn == nil {
		return m.warn(m.tr("Not connected to the daemon", "未连接 daemon"))
	}
	var pre tea.Cmd
	if m.showDashboard(m.cur) {
		pre = m.newDraft()
	}
	t := m.cur
	if t == nil || !t.draftOnly() {
		return m.warn(m.tr("Worktree can only be selected on a new session before sending", "仅可在新会话发送前指定 Worktree"))
	}
	if t.sending || t.creating {
		return m.warn(m.tr("Wait for the current send to finish", "请等待当前发送完成"))
	}
	project := cmp.Or(t.draftProjectCwd(), m.opts.Cwd)
	if project == "" {
		return m.warn(m.tr("Choose a project first", "请先选择项目"))
	}
	m.modals, m.picker, m.form = nil, nil, nil
	m.popupVersion++
	p := newPopup(kindList, m.tr("Choose worktree", "选择 Worktree"))
	p.tag, p.version = worktreeTag, m.popupVersion
	p.message = m.tr("Loading worktrees…", "正在加载 Worktree…")
	m.push(p)
	req := m.call(request{method: proto.MethodFSGitWorktrees, tab: t.id, cwd: project, version: p.version}, proto.FSGitWorktreesParams{Cwd: project})
	return tea.Batch(pre, req)
}

func (m *Model) worktreePopup(r request) (*popup, *tab) {
	p := m.findPopup(worktreeTag)
	if p == nil || p.version != r.version {
		return nil, nil
	}
	return p, m.byID(r.tab)
}

func (m *Model) worktreesReady(r request, v proto.FSGitWorktreesResult) {
	p, t := m.worktreePopup(r)
	if p == nil {
		return
	}
	p.message = ""
	if t == nil || !t.draftOnly() {
		m.pop(p)
		return
	}
	if !v.IsGit {
		p.message = m.tr("Not a Git repository", "当前目录不是 Git 仓库")
		return
	}
	var current proto.GitWorktree
	var others []option
	for _, wt := range v.Worktrees {
		if wt.Current {
			current = wt
			continue
		}
		o := option{label: worktreeName(wt), detail: m.displayPath(cmp.Or(wt.Cwd, wt.Path)), value: "existing", data: wt}
		switch {
		case wt.Unavailable == "missing":
			o.label, o.disabled = o.label+m.tr(" [missing]", " [目录缺失]"), true
		case wt.Unavailable != "" || wt.Cwd == "":
			o.label, o.disabled = o.label+m.tr(" [no project subdirectory]", " [缺少项目子目录]"), true
		case wt.Locked:
			o.label += m.tr(" [locked]", " [已锁定]")
		default:
			if n := m.worktreeLiveCount(wt.Cwd); n > 0 {
				o.label += " · " + strconv.Itoa(n) + m.tr(" active", " 活跃")
			}
		}
		o.current = !o.disabled && t.worktree != nil && t.worktree.mode == "existing" && filepath.Clean(t.cwd) == filepath.Clean(wt.Cwd)
		others = append(others, o)
	}
	label := m.tr("Current directory", "当前目录")
	if current.Branch != "" {
		label += " · " + current.Branch
	}
	p.options = append([]option{{label: label, detail: m.displayPath(r.cwd), value: "default", current: t.worktree == nil}}, others...)
	add := option{label: m.tr("+ New worktree (created on send)…", "+ 新建 Worktree（发送时创建）…"), value: "new", disabled: !v.CanCreate}
	if !v.CanCreate {
		add.detail = m.tr("Repository has no commits yet", "仓库尚无提交")
	} else if wt := t.worktree; wt != nil && wt.mode == "create" {
		add.current, add.detail = true, m.pendingWorktreeText(wt)
	}
	p.options = append(p.options, add)
	for i, o := range p.options {
		if o.current {
			p.selected = i
		}
	}
	tabID := t.id
	p.choose = func(m *Model, o option) tea.Cmd {
		t := m.byID(tabID)
		switch o.value {
		case "default":
			return m.setDraftWorktree(t, nil)
		case "existing":
			wt, _ := o.data.(proto.GitWorktree)
			return m.setDraftWorktree(t, &draftWorktree{mode: "existing", path: wt.Cwd, branch: worktreeName(wt)})
		case "new":
			name := ""
			if t != nil && t.worktree != nil && t.worktree.mode == "create" {
				name = t.worktree.branch
			}
			m.promptWorktreeBranch(tabID, v, name, "")
		}
		return nil
	}
}

func (m *Model) worktreesFailed(r request, e *proto.Error) tea.Cmd {
	p, _ := m.worktreePopup(r)
	if p == nil {
		return nil
	}
	if e.Code == proto.CodeUnknownMethod {
		p.message = m.tr("This daemon does not support Git worktrees", "当前 daemon 不支持 Git Worktree 功能")
	} else {
		p.message = m.tr("Could not list worktrees: ", "无法获取 Worktree 列表：") + line(e.Message)
	}
	return nil
}

func invalidBranchName(b string) bool {
	return strings.HasPrefix(b, "-") || strings.ContainsFunc(b, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) ||
		strings.ContainsAny(b, "~^:?*[\\@{") || strings.Contains(b, "..") || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".lock")
}

// promptWorktreeBranch asks for one branch name: an existing branch not
// checked out elsewhere is checked out, any other name is created from a base.
func (m *Model) promptWorktreeBranch(tabID int, info proto.FSGitWorktreesResult, value, problem string) {
	p := m.prompt("", m.tr("New worktree · branch", "新建 Worktree · 分支"), m.tr("Blank = automatic name; an existing branch is checked out", "留空自动命名；已有分支直接检出"), value, func(m *Model, name string) tea.Cmd {
		if invalidBranchName(name) {
			m.promptWorktreeBranch(tabID, info, name, m.tr("Invalid Git branch name", "无效的 Git 分支名"))
			return nil
		}
		for _, r := range info.Refs {
			if r.Kind != "local" || r.Name != name || name == "" {
				continue
			}
			if r.CheckedOutAt != "" {
				m.promptWorktreeBranch(tabID, info, name, m.tr("This branch is already checked out in another worktree; select it from the list", "该分支已在其他 Worktree 中检出，请直接在列表中选择"))
				return nil
			}
			return m.setDraftWorktree(m.byID(tabID), &draftWorktree{mode: "create", branch: name})
		}
		m.chooseWorktreeBase(tabID, info, name)
		return nil
	})
	p.tag = worktreeTag + "-branch"
	p.message = cmp.Or(problem, m.tr("Created when the first message is sent. Deleting the session keeps the worktree.", "发送首条消息时创建；删除会话不会删除该 Worktree。"))
}

func (m *Model) chooseWorktreeBase(tabID int, info proto.FSGitWorktreesResult, name string) {
	p := newPopup(kindList, m.tr("New worktree · base branch", "新建 Worktree · 基准分支"))
	p.tag, p.filter, p.hasEdit = worktreeTag+"-base", true, true
	p.edit.Area.Placeholder = m.tr("Filter branches", "筛选分支")
	if info.DefaultBase == "HEAD" || len(info.Refs) == 0 {
		p.options = append(p.options, option{label: "HEAD", value: "HEAD"})
	}
	for _, r := range info.Refs {
		kind := m.tr("local", "本地")
		if r.Kind == "remote" {
			kind = m.tr("remote", "远程")
		} else if r.Current {
			kind = m.tr("current", "当前")
		}
		p.options = append(p.options, option{label: r.Name, detail: kind, value: r.Ref})
	}
	selected := info.DefaultBase
	if t := m.byID(tabID); t != nil && t.worktree != nil && t.worktree.mode == "create" && t.worktree.base != "" {
		selected = t.worktree.base
	}
	p.selectValue(selected)
	p.choose = func(m *Model, o option) tea.Cmd {
		return m.setDraftWorktree(m.byID(tabID), &draftWorktree{mode: "create", branch: name, base: o.value})
	}
	m.push(p)
}

func (m *Model) worktreeLiveCount(cwd string) int {
	n := 0
	for _, s := range m.running {
		if !s.Hidden && cwd != "" && filepath.Clean(s.Cwd) == filepath.Clean(cwd) {
			n++
		}
	}
	return n
}

func (m *Model) worktreeAddErrorMessage(e *proto.Error) string {
	switch e.Reason {
	case "not_git_repo":
		return m.tr("Directory is not a Git repository", "当前目录不是 Git 仓库")
	case "unborn_head":
		return m.tr("Repository has no commits yet; cannot create a worktree", "仓库尚无提交，无法创建 Worktree")
	case "invalid_branch":
		return m.tr("Invalid Git branch name", "无效的 Git 分支名")
	case "branch_exists":
		return m.tr("Could not allocate an unused branch name", "无法分配未使用的分支名")
	case "branch_checked_out":
		return m.tr("Branch is already checked out in another worktree; select it from the list instead", "该分支已在其他 Worktree 中检出，请直接在列表中选择它")
	case "invalid_base_ref":
		return m.tr("Base branch or commit was not found", "未找到指定的基准分支或提交")
	case "path_exists":
		return m.tr("Managed worktree path already exists", "托管 Worktree 目录已存在")
	case "missing_subdir":
		return m.tr("Target branch does not contain this project's subdirectory", "目标分支不包含当前项目子目录")
	case "worktree_failed":
		return m.tr("Failed to create Git worktree on the daemon host", "在 daemon 主机上创建 Git Worktree 失败")
	}
	if e.Code == proto.CodeUnknown {
		return m.tr("Connection interrupted while creating the worktree; check /worktree before retrying", "创建 Worktree 时连接中断，它可能已创建成功，请用 /worktree 核对后再重试")
	}
	return m.tr("Could not create worktree: ", "无法创建 Worktree：") + line(e.Message)
}

func (m *Model) worktreeAdded(r request, t *tab, v proto.FSGitWorktreeAddResult) tea.Cmd {
	if t == nil {
		return nil
	}
	t.creatingWorktree = false
	t.cwd = v.Cwd
	t.worktree = &draftWorktree{mode: "existing", path: v.Cwd, branch: worktreeName(v.Worktree)}
	if m.previews[v.Cwd] == nil && m.previews[r.cwd] != nil {
		m.previews[v.Cwd] = m.previews[r.cwd]
	}
	if t.echo == nil || !t.sending {
		t.creating = false
		return nil
	}
	return m.createSession(t, r.draft)
}

func (m *Model) worktreeAddFailed(r request, t *tab, e *proto.Error) tea.Cmd {
	if t == nil {
		return m.fail(m.worktreeAddErrorMessage(e))
	}
	draft, images := r.draft, []view.Image(nil)
	if t.echo != nil {
		draft, images = t.echo.draft, t.echo.images
	}
	t.creating, t.creatingWorktree, t.sending = false, false, false
	t.echo, t.dirty = nil, true
	t.restoreDraft(draft, images)
	return m.notifyCreation(t, levelError, m.worktreeAddErrorMessage(e)+m.tr(" · draft restored", " · 草稿已恢复"))
}

func (m *Model) pendingWorktreeText(wt *draftWorktree) string {
	text := cmp.Or(wt.branch, m.tr("Auto branch", "自动分支"))
	if wt.base != "" {
		text += " ← " + displayBaseRef(wt.base)
	}
	return text + m.tr(" (on send)", "（首发创建）")
}

// draftWorktreeLabel is the clickable worktree row of the New session view.
func (m *Model) draftWorktreeLabel(t *tab, w int) (label string, accent bool) {
	if t == nil || !t.draftOnly() || w < 4 {
		return "", false
	}
	th := m.opts.Theme
	suffix := paint(" ⌄", th.Muted)
	room := max(1, w-ansi.StringWidth(suffix))
	if wt := t.worktree; wt != nil && wt.mode == "create" {
		text := " " + m.tr("New · ", "新建 · ") + m.pendingWorktreeText(wt)
		return paint(render.Truncate(line(text), room, "…"), th.Accent) + suffix, true
	}
	if wt := t.worktree; wt != nil {
		text := " Worktree · " + cmp.Or(wt.branch, baseName(wt.path))
		return paint(render.Truncate(line(text), room, "…"), th.Accent) + suffix, true
	}
	if branch := m.draftGit(t, room); branch != "" {
		return branch + suffix, false
	}
	return "", false
}
