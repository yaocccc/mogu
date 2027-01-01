package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
)

func (t *tab) draftProject() string { return cmp.Or(t.projectCwd, t.cwd) }

func (m *Model) previewCwd() string {
	if t := m.cur; t != nil && t.draftOnly() && t.cwd != "" {
		return t.cwd
	}
	return m.opts.Cwd
}

func (m *Model) refreshDraftContext() tea.Cmd {
	return tea.Batch(m.requestGit(), m.requestPreview(m.previewCwd()))
}

// A single foreground choice. Navigation invalidates it,
// but cannot cancel an accepted write: treeCreate stays locked until its reply.
type draftTree struct {
	tab                  *tab
	project, cwd         string
	revision, epoch, gen uint64
	create               proto.WorktreeCreateParams
}

func (m *Model) dismissWorktree() {
	m.tree = nil
	m.dropModals(func(p *popup) bool { return p.tag == "worktree" })
}

func (t *tab) idleDraft() bool {
	return t.freeDraft() && t.pasting == 0 && t.pendingPlugin == nil
}

func (m *Model) openDraftTree(arg string) tea.Cmd {
	return m.startDraftTree(arg, true)
}

func (m *Model) startDraftTree(arg string, command bool) tea.Cmd {
	t := m.cur
	if arg != "" || !t.idleDraft() || (command && len(t.images) != 0) ||
		m.conn == nil || m.workspace != nil || m.tree != nil || m.treeCreate != nil ||
		t.draftProject() == "" || t.draftProject() != m.opts.Cwd {
		return m.warn(m.tr("Use /worktree alone in an idle, connected project draft · input kept", "请在已连接且空闲的项目草稿中单独使用 /worktree · 输入已保留"))
	}
	if command && strings.TrimSpace(t.editor.Value()) == "/worktree" {
		m.cur.setDraft("")
	}
	f := &draftTree{
		tab: t, project: t.draftProject(), cwd: t.cwd,
		epoch: t.epoch, gen: m.generation, revision: t.editor.Revision(),
	}
	m.tree = f
	return m.call(request{method: proto.MethodWorktreesList, tree: f, tab: t.id, cwd: f.project}, proto.WorktreesListParams{Cwd: f.project})
}

func (f *draftTree) current(m *Model) bool {
	t := f.tab
	if m.opts.Cwd != f.project || m.workspace != nil {
		return false
	}
	return m.generation == f.gen && m.conn != nil && m.cur == t && t.epoch == f.epoch &&
		t.freeDraft() && t.draftProject() == f.project && t.cwd == f.cwd
}

func (f *draftTree) canChoose(m *Model) bool {
	return m.tree == nil && m.treeCreate == nil && f.current(m) && f.tab.idleDraft() && f.tab.editor.Revision() == f.revision
}

func (m *Model) treeUnknown() tea.Cmd {
	return m.warn(m.tr("Worktree creation result unknown · not retried; check worktrees and branches", "工作树创建结果未知 · 未重试，请核查工作树和分支"))
}

func (m *Model) treeReply(r request, msg client.Message) tea.Cmd {
	f := r.tree
	if r.method == proto.MethodWorktreesCreate {
		if m.treeCreate != f {
			return nil
		}
		m.treeCreate = nil
		current := m.tree == f && f.current(m)
		if m.tree == f {
			m.tree = nil
		}
		if e := msg.Error; e != nil && e.Code == proto.CodeConflict && e.BranchHead != "" &&
			current && f.canChoose(m) && !m.hasOverlay() && f.create.OverwriteBranchHead == "" {
			return m.confirmTreeOverwrite(f, e.BranchHead)
		}
		if msg.Error != nil && msg.Error.Code != proto.CodeUnknown && msg.Error.Code != proto.CodeBackend {
			return m.warn(m.tr("Cannot create worktree · check branch, base and path: ", "无法创建工作树 · 请核查分支、起点和路径：") + line(msg.Error.Message))
		}
		v, err := decode[proto.Worktree](msg.Result)
		if msg.Error != nil || err != nil || v.Cwd == "" {
			return m.treeUnknown()
		}
		if !current {
			return m.notice(m.tr("Worktree created but not selected: ", "工作树已创建，未切换：") + line(v.Cwd))
		}
		m.notice(m.tr("Worktree created: ", "工作树已创建：") + line(v.Cwd))
		return m.useDraftTree(f.tab, v.Cwd)
	}
	if m.tree != f || m.treeCreate == f {
		return nil
	}
	m.tree = nil
	t := f.tab
	if !f.current(m) || t.editor.Revision() != f.revision || t.pasting != 0 || m.hasOverlay() {
		return m.warn(m.tr("Draft changed · worktree action canceled", "草稿已变化 · 已取消工作树操作"))
	}
	v, err := decode[proto.WorktreesListResult](msg.Result)
	if msg.Error != nil || err != nil {
		return m.warn(m.tr("Cannot list worktrees · draft kept", "无法列出工作树 · 草稿已保留"))
	}
	return m.pickDraftTree(f, v)
}

func (m *Model) useDraftTree(t *tab, cwd string) tea.Cmd {
	if cwd == t.cwd {
		return nil
	}
	t.setDraftTarget(t.draftProject(), cwd)
	return m.refreshDraftContext()
}

func (t *tab) setDraftTarget(project, cwd string) {
	t.retireCommands()
	t.treeNameClash = false
	t.projectCwd = project
	if cwd == project {
		t.projectCwd = ""
	}
	t.cwd, t.comp, t.footer = cwd, completion{}, footerPanel{}
}

func (m *Model) worktreeName(project, cwd string) string {
	if cwd == project {
		return m.tr("Main workspace", "主工作区")
	}
	return line(baseName(strings.ReplaceAll(cwd, `\`, "/")))
}

func (m *Model) pickDraftTree(f *draftTree, v proto.WorktreesListResult) tea.Cmd {
	p := newPopup(kindList, m.tr("Draft worktree", "草稿工作树"))
	p.tag = "worktree"
	// The daemon may canonicalize the first path. Keep the original project as the main target.
	choices := []option{{label: m.worktreeName(f.project, f.project), value: f.project, current: f.cwd == f.project}}
	counts := map[string]int{choices[0].label: 1}
	found := f.cwd == f.project
	for i, tree := range v.Worktrees {
		if i == 0 || tree.Cwd == "" {
			continue
		}
		name := m.worktreeName(f.project, tree.Cwd)
		counts[name]++
		found = found || tree.Cwd == f.cwd
		choices = append(choices, option{label: name, value: tree.Cwd, current: tree.Cwd == f.cwd})
	}
	duplicate := func(cwd string) bool { return counts[m.worktreeName(f.project, cwd)] > 1 }
	f.tab.treeNameClash = duplicate(f.cwd)
	if len(v.Worktrees) == 0 {
		p.options = choices
		p.message = m.tr("Project is not a Git worktree root", "项目不是 Git 工作树根目录")
	} else {
		m.filterDraftTrees(p, choices, counts)
	}
	if !found {
		p.message = m.tr("The selected worktree is missing.", "未找到选中的工作树")
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if !f.canChoose(m) {
			return nil
		}
		if o.value != "" {
			cmd := m.useDraftTree(f.tab, o.value)
			f.tab.treeNameClash = duplicate(o.value)
			return cmd
		}
		if o.detail != "" {
			return m.reviewTree(f, v.DefaultDir, proto.WorktreeCreateParams{Cwd: f.project, Name: o.detail})
		}
		m.prompt("", m.tr("New worktree name", "新工作树名称"), m.tr("Directory name", "目录名"), "", func(m *Model, name string) tea.Cmd {
			if name == "" || !f.canChoose(m) {
				return nil
			}
			if counts[name] > 0 {
				return m.warn(m.tr("That name is already in use. Choose another name.", "名称已被占用，请换一个名称。"))
			}
			return m.reviewTree(f, v.DefaultDir, proto.WorktreeCreateParams{Cwd: f.project, Name: name})
		}).tag = "worktree"
		return nil
	}
	m.push(p)
	return nil
}

func (m *Model) filterDraftTrees(p *popup, choices []option, counts map[string]int) {
	p.hasEdit = true
	p.edit.Area.Placeholder = m.tr("Search or enter a new name", "搜索或输入新工作树名称")
	ambiguous := false
	p.change = func(m *Model, p *popup) tea.Cmd {
		name := strings.TrimSpace(p.edit.Value())
		query := strings.ToLower(name)
		p.options = []option{{label: m.tr("New worktree…", "新建工作树…"), detail: name, disabled: counts[name] > 0}}
		p.selected, p.help = 0, ""
		for _, o := range choices {
			if !strings.Contains(strings.ToLower(o.label), query) {
				continue
			}
			if p.selected == 0 || (o.label == name && counts[name] == 1) {
				p.selected = len(p.options)
			}
			if counts[o.label] > 1 {
				o.label += " (" + line(o.value) + ")"
			}
			p.options = append(p.options, o)
		}
		ambiguous = name != "" && len(p.options) > 2 && counts[name] != 1
		return nil
	}
	// As on the Web, Enter on an ambiguous query focuses the first match
	// without switching. Moving to a result is already an explicit choice.
	p.move = func(*Model, *popup) { ambiguous = false }
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		match := m.opts.Keys.Matcher(ch)
		if ambiguous && (match("tui.select.confirm") || match("tui.input.submit")) {
			ambiguous = false
			p.help = m.selectionMoveKeys() + m.tr(" choose · ", " 选择 · ") + m.popupConfirmKey() + m.tr(" confirm", " 确定")
			return nil, true
		}
		return nil, false
	}
	p.change(m, p)
}

func (m *Model) reviewTree(f *draftTree, dir string, q proto.WorktreeCreateParams) tea.Cmd {
	sep := "/"
	if !strings.HasPrefix(dir, "/") {
		sep = `\`
	}
	p := newPopup(kindList, m.tr("Create worktree?", "确认创建工作树？"))
	p.tag = "worktree"
	p.message = fmt.Sprintf(m.tr("From %s · uncommitted changes are not copied", "源工作区 %s · 不复制未提交的更改"), line(f.project))
	p.options = []option{{label: m.tr("Create and use", "创建并选用")}}
	fields := []struct {
		label, fallback string
		value           *string
	}{
		{m.tr("Branch", "分支"), q.Name, &q.Branch},
		{m.tr("Starting commit", "起始提交"), "HEAD", &q.Base},
		{m.tr("Absolute path", "绝对路径"), dir + sep + q.Name, &q.Path},
	}
	for _, field := range fields {
		p.options = append(p.options, option{label: field.label, detail: line(cmp.Or(*field.value, field.fallback)), data: field.value})
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if !f.canChoose(m) {
			return nil
		}
		if dest, ok := o.data.(*string); ok {
			m.prompt("", o.label, o.detail, *dest, func(m *Model, value string) tea.Cmd {
				if !f.canChoose(m) {
					return nil
				}
				*dest = value
				return m.reviewTree(f, dir, q)
			}).tag = "worktree"
			return nil
		}
		return m.createDraftTree(f, q)
	}
	m.push(p)
	return nil
}

func (m *Model) createDraftTree(f *draftTree, q proto.WorktreeCreateParams) tea.Cmd {
	f.create = q
	m.tree, m.treeCreate = f, f
	m.notice(m.tr("Creating worktree…", "正在创建工作树…"))
	return m.call(request{method: proto.MethodWorktreesCreate, tab: f.tab.id, cwd: f.project, tree: f}, q)
}

func (m *Model) confirmTreeOverwrite(f *draftTree, head string) tea.Cmd {
	m.toast = toast{}
	q := f.create
	message := fmt.Sprintf(m.tr("Reset existing branch %s (%s) to %s? Commits unique to this branch may be lost.",
		"将已有分支 %s（%s）重置到 %s？仅在该分支上的提交可能丢失。"),
		line(cmp.Or(q.Branch, q.Name)), line(head[:min(12, len(head))]), line(cmp.Or(q.Base, "HEAD")))
	p := m.confirm("", m.tr("Overwrite branch?", "覆盖分支？"), message, func(m *Model) tea.Cmd {
		if !f.canChoose(m) {
			return nil
		}
		q.OverwriteBranchHead = head
		return m.createDraftTree(f, q)
	})
	p.tag = "worktree"
	p.options = []option{p.options[1], {label: m.tr("Overwrite and create", "覆盖并创建"), value: "yes", disabled: true}}
	return nil
}
