package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func decode[T any](b json.RawMessage) (T, error) { var t T; e := json.Unmarshal(b, &t); return t, e }

func (m *Model) receive(msg client.Message) tea.Cmd {
	var cmd tea.Cmd
	var err error
	if msg.Event != "" {
		cmd, err = m.event(msg.Frame)
	} else {
		cmd, err = m.response(msg)
	}
	if err != nil {
		m.fail(m.tr("Invalid daemon message: ", "daemon 消息无效：") + err.Error())
		return m.disconnected()
	}
	return tea.Batch(cmd, m.ensureFooter())
}

func (m *Model) event(f proto.Frame) (tea.Cmd, error) {
	switch f.Event {
	case proto.EventSessionsLive:
		l, e := decode[proto.SessionsLive](f.Data)
		if e != nil {
			return nil, e
		}
		changed := !sameHandles(m.running, l.Sessions)
		m.running = l.Sessions
		m.choice = min(m.choice, len(m.picks())-1)
		if changed {
			// Started/stopped sessions change RECENTS (fileless rows, files).
			return m.refreshLater(), nil
		}
		return nil, nil
	case proto.EventSessionsChanged:
		return m.refreshLater(), nil
	case proto.EventProjectsChanged:
		v, e := decode[proto.ProjectsResult](f.Data)
		if e != nil {
			return nil, e
		}
		return m.projectsReady(v), nil
	case proto.EventUsageChanged:
		v, e := decode[proto.UsagePlans](f.Data)
		if e != nil {
			return nil, e
		}
		m.usageReady(v)
	case proto.EventFastChanged:
		v, e := decode[proto.FastState](f.Data)
		if e != nil {
			return nil, e
		}
		m.fastReady(v)
	case proto.EventDashboardChanged:
		v, e := decode[view.Dashboard](f.Data)
		if e != nil {
			return nil, e
		}
		m.dashboardData(v)
	case proto.EventSessionClosed:
		v, e := decode[proto.SessionClosed](f.Data)
		if e != nil {
			return nil, e
		}
		cmd := m.refreshLater()
		if t := m.byHandle(v.Session); t != nil {
			cmd = tea.Batch(cmd, m.closedByDaemon(t))
		}
		return cmd, nil
	case proto.EventSessionNotify:
		v, e := decode[proto.Notify](f.Data)
		if e != nil {
			return nil, e
		}
		text := localizedNotice(v, m.language)
		if v.Session != m.sid() {
			if t := m.byHandle(v.Session); t != nil && t.meta().Title != "" {
				text = "「" + t.meta().Title + "」" + text
			}
		}
		m.notify(v.Level, text)
	case proto.EventSessionEditor:
		v, e := decode[proto.EditorText](f.Data)
		if e != nil {
			return nil, e
		}
		if t := m.byHandle(v.Session); t != nil {
			t.editor.SetValue(render.Clean(v.Text))
		}
	case proto.EventSessionPatch:
		p, e := decode[proto.Patch](f.Data)
		if e != nil {
			return nil, e
		}
		t := m.byHandle(p.Session)
		if t == nil || !t.ready {
			return nil, nil
		}
		if t.historyRead != nil && t.historyRead.before == 0 {
			m.warn(m.tr("Session changed during download; retry /load-item", "下载期间会话已更新，请重新使用 /load-item"))
		}
		t.historyRead = nil // a new revision invalidates any in-flight page or chunk
		if e = t.snapshot.Apply(p); e != nil {
			return m.subscribe(t), nil
		}
		t.dirty = true
		return m.snapshotChanged(t), nil
	}
	return nil, nil
}

// snapshotChanged runs after a snapshot or patch: echo, dialogs, commands.
func (m *Model) snapshotChanged(t *tab) tea.Cmd {
	meta := t.meta()
	if meta.File != "" {
		t.file = meta.File
	}
	if meta.Cwd != "" {
		t.cwd = meta.Cwd
	}
	t.settleEcho()
	if active := meta.Working.Active; t.wasWorking && !active {
		t.saveAssistantStats()
		if t != m.cur {
			t.unread = true // pi-goui's "done" card until focused
		}
	}
	t.wasWorking = meta.Working.Active
	if !t.offline() {
		t.preview = nil
	}
	phase := meta.Phase
	cmd := t.syncPlan()
	if phase != t.phase {
		if phase == proto.PhaseLive {
			t.commandsLoaded = false // extensions may differ after a restart
			if t == m.cur {
				cmd = tea.Batch(cmd, m.loadCommands(t))
			}
		}
		t.phase = phase
	}
	if t == m.cur {
		m.syncDialogs()
	}
	return cmd
}

// requestTab finds the tab a response belongs to. Session-bound responses
// must still match the tab's handle.
func (m *Model) requestTab(r request) *tab {
	if r.tab != 0 {
		t := m.byID(r.tab)
		if t == nil || (r.session != "" && t.session != r.session) {
			return nil
		}
		return t
	}
	return m.byHandle(r.session)
}

func (m *Model) response(msg client.Message) (tea.Cmd, error) {
	r, ok := msg.Tag.(request)
	if !ok {
		return nil, errors.New("missing response tag")
	}
	t := m.requestTab(r)
	if t != nil {
		switch r.method {
		case proto.MethodSessionSubscribe:
			t.subscribing = false
		case proto.MethodSessionPrompt:
			t.sending = false
		case proto.MethodSessionCommands:
			t.commandsLoading = false
		case proto.MethodSessionOpen:
			t.opening = false
		case proto.MethodSessionNew:
			t.creating = false
		case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
			if r.action == actFooter {
				t.footer.setting = false
			}
		}
	}
	if r.method == proto.MethodFastSet {
		m.fastSetting = false
	}
	if r.method == proto.MethodDashboardSubscribe || r.method == proto.MethodDashboardUnsubscribe {
		m.dashboardSettled(r, msg.Error)
	}
	if r.action == actFooter && t == nil {
		m.footerSettle(r) // the tab was rebound: drop the reply
	}
	if msg.Error != nil {
		return m.failed(r, t, msg.Error), nil
	}
	res := msg.Result
	switch r.method {
	case proto.MethodSessionsLive:
		l, e := decode[proto.SessionsLive](res)
		if e != nil {
			return nil, e
		}
		return m.liveReady(l), nil
	case proto.MethodSessionsList:
		l, e := decode[proto.SessionsListResult](res)
		if e != nil {
			return nil, e
		}
		if r.action == actResume {
			m.resumeReady(r, l)
			return nil, nil
		}
		return m.recentReady(r, l), nil
	case proto.MethodSessionFork:
		v, e := decode[proto.SessionForked](res)
		if e != nil {
			return nil, e
		}
		return m.forkReady(r, v), nil
	case proto.MethodSessionWorkerTranscript:
		v, e := decode[proto.WorkerTranscript](res)
		if e != nil {
			return nil, e
		}
		m.workerReady(r, v)
	case proto.MethodSessionsDirs:
		v, e := decode[proto.DirsResult](res)
		if e != nil {
			return nil, e
		}
		m.dirs = v.Dirs // the project count without projects support
	case proto.MethodFSDirs:
		v, e := decode[proto.FSDirsResult](res)
		if e != nil {
			return nil, e
		}
		m.formDirsReady(r, v)
	case proto.MethodFSGit:
		v, e := decode[proto.FSGitResult](res)
		if e != nil {
			return nil, e
		}
		if r.action == actDashGit {
			m.worktreeReady(r, v.Git)
		} else {
			m.gitReady(r, v)
		}
	case proto.MethodDashboardSubscribe:
		v, e := decode[view.Dashboard](res)
		if e != nil {
			return nil, e
		}
		if r.version == m.dash.version {
			m.dashboardData(v)
		}
	case proto.MethodFSFiles:
		v, e := decode[proto.FSFilesResult](res)
		if e != nil {
			return nil, e
		}
		m.filesReady(r, v)
	case proto.MethodProjectsList, proto.MethodProjectsAdd, proto.MethodProjectsUse,
		proto.MethodProjectsRename, proto.MethodProjectsPin, proto.MethodProjectsDelete:
		v, e := decode[proto.ProjectsResult](res)
		if e != nil {
			return nil, e
		}
		return m.projectsResponse(r, v), nil
	case proto.MethodUsagePlans:
		v, e := decode[proto.UsagePlans](res)
		if e != nil {
			return nil, e
		}
		m.usageReady(v)
	case proto.MethodFastGet, proto.MethodFastSet:
		v, e := decode[proto.FastState](res)
		if e != nil {
			return nil, e
		}
		m.fastReady(v)
	case proto.MethodModelsPreview:
		v, e := decode[proto.ModelsPreviewResult](res)
		if e != nil {
			return nil, e
		}
		return m.previewReady(r, v), nil
	case proto.MethodSessionNew:
		v, e := decode[proto.SessionOpened](res)
		if e != nil {
			return nil, e
		}
		return m.created(r, t, v.Session), nil
	case proto.MethodSessionOpen:
		v, e := decode[proto.SessionOpened](res)
		if e != nil {
			return nil, e
		}
		if t == nil || t.session != "" || !sameFile(t.file, r.file) {
			return nil, nil // closed or rebound meanwhile
		}
		if other := m.byHandle(v.Session.Session); other != nil {
			// Another tab already shows it: keep one tab per session.
			cmd := m.closeTab(t)
			if m.cur == t {
				cmd = tea.Batch(cmd, m.activate(other))
			}
			return cmd, nil
		}
		t.session = v.Session.Session
		if v.Session.Cwd != "" {
			t.cwd = v.Session.Cwd
		}
		return m.subscribe(t), nil
	case proto.MethodSessionHistory, proto.MethodSessionItemChunk:
		return m.historyReply(r, t, res), nil
	case proto.MethodSessionSubscribe:
		if t == nil {
			break
		}
		s, e := decode[proto.Snapshot](res)
		if e != nil {
			return nil, e
		}
		if s.Meta.Session != r.session {
			return nil, errors.New("snapshot handle mismatch")
		}
		for i := range s.Items {
			s.Items[i].Freeze()
		}
		t.snapshot, t.ready, t.dirty = s, true, true
		return m.snapshotChanged(t), nil
	case proto.MethodSessionPrompt:
		if t != nil {
			t.echo = nil
			t.dirty = true
		}
	case proto.MethodSessionSetModel, proto.MethodSessionSetThinking:
		if t != nil && r.action == actApplyStaged {
			if r.method == proto.MethodSessionSetModel {
				t.staged.model = view.ModelInfo{}
			} else {
				t.staged.thinking = ""
			}
		}
	case proto.MethodSessionDequeue:
		v, e := decode[proto.DequeueResult](res)
		if e != nil {
			return nil, e
		}
		if t != nil {
			t.editor.SetValue(mergeDraft(v, t.editor.Value()))
		}
	case proto.MethodSessionModels:
		v, e := decode[proto.ModelsResult](res)
		if e != nil {
			return nil, e
		}
		if r.action == actFooter {
			m.footerModelsReady(r, t, v)
			return nil, nil
		}
		return m.modelsReady(r, v), nil
	case proto.MethodSessionThinkingLevels:
		v, e := decode[proto.ThinkingLevelsResult](res)
		if e != nil {
			return nil, e
		}
		if r.action == actFooter {
			m.footerLevelsReady(r, t, v.Levels)
			return nil, nil
		}
		return m.thinkingReady(r, v), nil
	case proto.MethodSessionCommands:
		v, e := decode[proto.CommandsResult](res)
		if e != nil {
			return nil, e
		}
		if t != nil {
			t.commands, t.commandsLoaded = v.Commands, true
			if t.comp.kind == '/' {
				t.comp.items = m.slashItems(t, t.comp.query)
				t.comp.index = min(t.comp.index, max(0, len(t.comp.items)-1))
			}
		}
	case proto.MethodSessionsRename:
		m.notice(m.tr("Renamed", "已重命名"))
	case proto.MethodSessionsDelete:
		m.notice(m.tr("Session deleted", "已删除会话"))
	case proto.MethodSessionCompact:
		m.notice(m.tr("Context compacted", "上下文已压缩"))
	}
	return nil, nil
}

func sameHandles(a, b []proto.SessionInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Session != b[i].Session || a[i].File != b[i].File {
			return false
		}
	}
	return true
}

func mergeDraft(q proto.DequeueResult, old string) string {
	parts := append(slices.Clone(q.Steering), q.FollowUp...)
	if old != "" {
		parts = append(parts, old)
	}
	return render.Clean(joinParagraphs(parts))
}

func joinParagraphs(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n\n"
		}
		out += p
	}
	return out
}

func (m *Model) liveReady(l proto.SessionsLive) tea.Cmd {
	m.running = l.Sessions
	cmds := []tea.Cmd{m.history(), m.requestDirs(), m.requestGit(), m.requestPreview(m.opts.Cwd)}
	if m.startup && m.opts.File != "" {
		m.startup = false
		cmds = append(cmds, m.openRecent(recentTarget{file: m.opts.File, cwd: m.opts.Cwd}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) recentReady(r request, l proto.SessionsListResult) tea.Cmd {
	if r.version != m.historyVersion {
		return nil
	}
	m.recent = l.Sessions
	m.choice = min(m.choice, len(m.picks())-1)
	if m.startup {
		if !m.askedSetup {
			// The project may still move to this client's workspace; decide
			// once the list has answered (settleStartup).
			m.startupHistory = true
			return nil
		}
		return m.continueStartup()
	}
	return nil
}

// continueStartup ends startup on the current project's history: with
// --continue it opens the most recent session.
func (m *Model) continueStartup() tea.Cmd {
	m.startup, m.startupHistory = false, false
	if !m.opts.Continue {
		return nil
	}
	if len(m.recent) > 0 {
		s := m.recent[0]
		return m.openRecent(recentTarget{file: s.File, cwd: s.Cwd})
	}
	m.notice(m.tr("No saved sessions in this project", "当前项目没有历史会话"))
	return nil
}

// settleStartup runs after the first project list when the directory did
// not change: a history that arrived meanwhile is the right one.
func (m *Model) settleStartup() tea.Cmd {
	if m.startup && m.startupHistory {
		return m.continueStartup()
	}
	return nil
}

// failed handles a daemon error response.
func (m *Model) failed(r request, t *tab, e *proto.Error) tea.Cmd {
	switch {
	case r.method == proto.MethodSessionHistory || r.method == proto.MethodSessionItemChunk:
		if m.historyOwner(r, t) {
			t.historyRead = nil
			m.warn(m.tr("Could not load history: ", "无法加载历史：") + e.Message)
		}
		return nil
	case r.action == actWorker:
		// The page explains it; not_found is about the recording, not the tab.
		m.workerFailed(r, e)
		return nil
	case r.action == actFork:
		// A refused fork leaves the source tab alone, whatever the code.
		m.forkFailed(r, e)
		return nil
	case r.method == proto.MethodSessionPrompt || r.method == proto.MethodSessionNew ||
		(t != nil && (r.action == actApplyStaged || (r.action == actCreate && r.method == proto.MethodSessionSubscribe))):
		// A failed first send (create, apply staged settings or prompt):
		// the input comes back and nothing is retried.
		if t != nil {
			draft, images := r.draft, []view.Image(nil)
			if t.echo != nil {
				draft, images = t.echo.draft, t.echo.images
			}
			t.echo, t.dirty, t.sending = nil, true, false
			t.restoreDraft(draft, images)
		}
		en, zh := "Send", "发送"
		if r.method == proto.MethodSessionNew {
			en, zh = "Creating the session", "新建会话"
		} else if r.action == actApplyStaged {
			en, zh = "Applying model settings", "应用模型设置"
		}
		if e.Code == proto.CodeUnknown {
			m.fail(m.tr(en+" result unknown; not retried. Draft restored, check before sending again · ", zh+"结果未知，未自动重发；草稿已恢复，请确认后再发送 · ") + e.Message)
		} else {
			m.fail(m.tr(en+" failed ("+e.Code+"): "+e.Message+" · draft restored", zh+"失败（"+e.Code+"）："+e.Message+" · 草稿已恢复"))
		}
		if t != nil && e.Code == proto.CodeNotFound && r.session != "" && t.session == r.session {
			return m.lost(t)
		}
		return nil
	case r.method == proto.MethodSessionDialog:
		delete(m.answered, dialogKey(r.session, r.file))
		if e.Code == proto.CodeNotFound {
			m.syncDialogs()
			return nil // answered elsewhere or expired
		}
		m.fail(m.tr("Reply failed: ", "应答失败：") + e.Message)
		m.syncDialogs()
		return nil
	case r.method == proto.MethodSessionUnsubscribe:
		return nil // the tab is gone already
	case r.method == proto.MethodSessionSubscribe && e.Code == proto.CodeNotFound:
		if t != nil {
			return m.lost(t) // a reclaimed cold handle or a restarted daemon
		}
		return nil
	case r.method == proto.MethodSessionOpen:
		if t != nil && e.Code == proto.CodeNotFound && t.session == "" {
			m.warn(m.tr("Session file no longer exists · ", "会话文件已不存在 · ") + e.Message)
			t.file = ""
			return m.closedByDaemon(t)
		}
		m.fail(m.tr("Opening the session failed ("+e.Code+"): ", "打开会话失败（"+e.Code+"）：") + e.Message)
		return nil
	case r.method == proto.MethodSessionClose:
		return nil // releasing an unused new session is best effort
	case r.method == proto.MethodSessionsDelete && e.Code == proto.CodeBusy && !r.force:
		tg := target{session: r.session, file: r.file}
		m.confirm("", m.tr("Session is running", "会话正在运行"), m.tr("Deleting stops the running task first. Force delete?", "删除会先中止正在运行的任务。确定强制删除？"), func(m *Model) tea.Cmd {
			return m.remove(tg, true)
		})
		return nil
	case r.method == proto.MethodDashboardSubscribe || r.method == proto.MethodDashboardUnsubscribe:
		return nil // settled above; the history widgets say "unavailable"
	case r.method == proto.MethodFSGit && r.action == actDashGit:
		m.worktreeReady(r, nil)
		return nil
	case r.method == proto.MethodFSGit:
		if r.version == m.git.version {
			m.git.status = nil
		}
		return nil // older daemons lack fs.git: no branch, no error
	case r.action == actFooter:
		m.footerFailed(r, t, e)
		if t != nil && e.Code == proto.CodeNotFound && r.session != "" && t.session == r.session {
			return m.lost(t)
		}
		return nil
	case r.method == proto.MethodFastGet || r.method == proto.MethodFastSet:
		m.fastFailed(r, e)
		return nil
	case r.method == proto.MethodModelsPreview:
		return nil // the footer falls back to "select model"
	case r.method == proto.MethodUsagePlans:
		if e.Code == proto.CodeUnknownMethod {
			m.usage = nil // an older daemon: no plan-usage row, no error
		}
		return nil
	case r.method == proto.MethodProjectsList && r.action == "":
		return m.projectsUnsupported(e)
	case strings.HasPrefix(r.method, "projects."):
		return m.projectsFailed(r, e)
	case r.method == proto.MethodFSDirs && r.action == actProjectPath:
		return nil // path completion is best effort
	case r.method == proto.MethodSessionCommands, r.method == proto.MethodFSFiles:
		if t != nil && r.method == proto.MethodFSFiles && t.comp.version == r.version {
			t.comp.waiting = false
		}
		return nil // completion is best effort
	case r.method == proto.MethodSessionsList && r.action == "":
		return nil
	case r.method == proto.MethodSessionsDirs && r.action == "":
		return nil // project count is best effort
	}
	if t != nil && e.Code == proto.CodeNotFound && r.session != "" && t.session == r.session {
		return m.lost(t)
	}
	if e.Code == proto.CodeReadOnly {
		m.warn(m.tr("Read-only: ", "只读：") + e.Message)
		return nil
	}
	m.fail(m.tr(fmt.Sprintf("%s failed (%s): %s", r.method, e.Code, e.Message), fmt.Sprintf("%s 失败（%s）：%s", r.method, e.Code, e.Message)))
	return nil
}

// stopSession stops a session's Pi for every client (session.close). Only
// used to release a session created for a tab closed meanwhile.
func (m *Model) stopSession(id string, force bool) tea.Cmd {
	if id == "" {
		return nil
	}
	return m.call(request{method: proto.MethodSessionClose, session: id, force: force}, proto.SessionCloseParams{Session: id, Force: force})
}
