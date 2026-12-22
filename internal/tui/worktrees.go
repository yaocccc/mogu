package tui

import (
	"cmp"
	"fmt"
	"slices"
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

// A single foreground choice or first-send check. Navigation invalidates it,
// but cannot cancel an accepted write: treeCreate stays locked until its reply.
type draftTree struct {
	tab                  *tab
	project, cwd         string
	revision, epoch, gen uint64
	checking             bool
	route, thinking      string
}

func (m *Model) dismissWorktree() {
	m.tree = nil
	m.dropModals(func(p *popup) bool { return p.tag == "worktree" })
}

func (t *tab) idleDraft() bool {
	return t.draftOnly() && !t.sending && t.sendingOp == "" && t.pasting == 0 && t.pendingPlugin == nil &&
		len(t.unsent)+len(t.uncertain) == 0
}

func (m *Model) openDraftTree(arg string) tea.Cmd {
	t := m.cur
	// Home may have opened a separate slash input to protect unsent text.
	if t.unlisted() {
		t = m.findDraft(t.draftProject())
	}
	if arg != "" || !m.cur.idleDraft() || len(m.cur.images) != 0 || t == nil || !t.idleDraft() ||
		m.conn == nil || m.workspace != nil || m.tree != nil || m.treeCreate != nil ||
		t.draftProject() == "" || t.draftProject() != m.opts.Cwd {
		return m.warn(m.tr("Use /worktree alone in an idle, connected project draft · input kept", "请在已连接且空闲的项目草稿中单独使用 /worktree · 输入已保留"))
	}
	if strings.TrimSpace(m.cur.editor.Value()) == "/worktree" {
		m.cur.setDraft("")
	}
	var focus tea.Cmd
	if t != m.cur {
		focus = m.activate(t)
	}
	return tea.Batch(focus, m.listDraftTrees(t, false))
}

func (m *Model) listDraftTrees(t *tab, checking bool) tea.Cmd {
	f := &draftTree{
		tab: t, project: t.draftProject(), cwd: t.cwd, checking: checking,
		epoch: t.epoch, gen: m.generation, revision: t.editor.Revision(),
	}
	if checking {
		route, level := m.selectedRoute(t)
		f.route, f.thinking = route.RouteID, level
	}
	m.tree = f
	if f.project == m.opts.Cwd {
		m.trees.version++
	}
	return m.call(request{method: proto.MethodWorktreesList, version: m.trees.version, tree: f, tab: t.id, cwd: f.project}, proto.WorktreesListParams{Cwd: f.project})
}

func (f *draftTree) current(m *Model) bool {
	t := f.tab
	if !f.checking && (m.opts.Cwd != f.project || m.workspace != nil) {
		return false
	}
	return m.generation == f.gen && m.conn != nil && m.cur == t && t.epoch == f.epoch &&
		t.draftOnly() && !t.sending && t.draftProject() == f.project && t.cwd == f.cwd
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
		paths := slices.Concat(m.trees.paths, []string{v.Cwd})
		slices.Sort(paths)
		return tea.Batch(m.useDraftTree(f.tab, v.Cwd), m.setTreePaths(slices.Compact(paths)))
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
	var history tea.Cmd
	if f.project == m.opts.Cwd && r.version == m.trees.version && v.Worktrees != nil {
		history = m.setTreeList(v)
	}
	if f.checking {
		// Never fall back to the project, or trust a directory just because it
		// still exists. The first entry is the (possibly canonicalized) root.
		for i, tree := range v.Worktrees {
			if i > 0 && tree.Cwd == f.cwd {
				route, level := m.selectedRoute(t)
				if route.RouteID != f.route || level != f.thinking {
					return tea.Batch(m.warn(m.tr("Model changed · draft kept", "模型已变化 · 草稿已保留")), history)
				}
				return tea.Batch(m.sendInput(t, t.editor.Value(), false, true), history)
			}
		}
		return tea.Batch(m.warn(m.tr("Worktree missing · choose again with /worktree · draft kept", "工作树不存在 · 请用 /worktree 重新选择 · 草稿已保留")), history)
	}
	return tea.Batch(m.pickDraftTree(f, v), history)
}

func (m *Model) useDraftTree(t *tab, cwd string) tea.Cmd {
	if cwd == t.cwd {
		return nil
	}
	t.projectCwd = t.draftProject()
	if cwd == t.projectCwd {
		t.projectCwd = ""
	}
	t.cwd, t.comp, t.footer = cwd, completion{}, footerPanel{}
	return m.refreshDraftContext()
}

func (m *Model) pickDraftTree(f *draftTree, v proto.WorktreesListResult) tea.Cmd {
	p := newPopup(kindList, m.tr("Draft worktree", "草稿工作树"))
	p.tag = "worktree"
	p.options = []option{{label: m.tr("Main workspace", "主工作区"), detail: line(f.project), value: f.project, current: f.cwd == f.project}}
	if len(v.Worktrees) == 0 {
		p.message = m.tr("Project is not a Git worktree root", "项目不是 Git 工作树根目录")
	} else {
		for _, tree := range v.Worktrees[1:] {
			if tree.Cwd != "" {
				p.options = append(p.options, option{label: line(cmp.Or(tree.Branch, tree.Head, baseName(tree.Cwd))), detail: line(tree.Cwd), value: tree.Cwd, current: tree.Cwd == f.cwd})
			}
		}
		p.options = append(p.options, option{label: m.tr("New worktree…", "新建工作树…")})
	}
	p.choose = func(m *Model, o option) tea.Cmd {
		if !f.canChoose(m) {
			return nil
		}
		if o.value != "" {
			return m.useDraftTree(f.tab, o.value)
		}
		m.prompt("", m.tr("New worktree name", "新工作树名称"), m.tr("Directory name", "目录名"), "", func(m *Model, name string) tea.Cmd {
			if name == "" || !f.canChoose(m) {
				return nil
			}
			return m.reviewTree(f, v.DefaultDir, proto.WorktreeCreateParams{Cwd: f.project, Name: name})
		}).tag = "worktree"
		return nil
	}
	m.push(p)
	return nil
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
		{m.tr("New branch", "新分支"), q.Name, &q.Branch},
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
		m.tree, m.treeCreate = f, f
		m.notice(m.tr("Creating worktree…", "正在创建工作树…"))
		return m.call(request{method: proto.MethodWorktreesCreate, tab: f.tab.id, cwd: f.project, tree: f}, q)
	}
	m.push(p)
	return nil
}
