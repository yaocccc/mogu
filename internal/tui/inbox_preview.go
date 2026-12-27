package tui

import (
	"cmp"
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

// Subscriptions (including their history windows) are owned by the peer, not
// by the tab. Give the one visible preview its own peer so replacing it can
// never unsubscribe the foreground conversation or steal the watch reader.
type inboxPreview struct {
	child     *Model
	cancel    context.CancelFunc
	key       previewKey
	item      proto.InboxItem
	online    bool
	failure   string
	retrying  bool // repeated r during reconnection must not acknowledge a result
	pageUp    bool
	displayed *popup // dialog that owns the last drawn keys and mouse geometry
	saved     map[previewKey]*previewDraft
	pending   map[previewKey]previewDelivery
	composer  bool          // a writable editor was drawn for this owner
	draft     *previewDraft // populated only in the private child model
}

type previewKey struct{ host, session string }

// Keep only the private editor and outstanding delivery evidence across a
// selection change. In particular don't retain the snapshot or document.
type previewDraft struct {
	target            proto.InboxItem // local label and durable address, never a result or handle
	dialog            *previewDialogDraft
	text              string
	rejected          []string
	latest            map[string]proto.OperationStatus
	unsent, uncertain map[string]echo
}

// The child pointer also fences late results when revisiting the same row.
type previewMsg struct {
	owner *Model
	msg   tea.Msg
}

type previewConnected struct {
	conn *client.Client
	info proto.DaemonInfo
	err  error
}

func previewCommand(c *Model, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for i, run := range batch {
				batch[i] = previewCommand(c, run)
			}
			return batch
		}
		if msg == nil {
			return nil
		}
		return previewMsg{c, msg}
	}
}

func (v *inboxPreview) release() {
	c := v.child
	if c == nil {
		return
	}
	v.retrying = false
	if v.pending[v.key].owner != c {
		v.cancel()
	}
	v.child, v.cancel, v.displayed, v.pageUp, v.composer = nil, nil, nil, false, false
	// An editor can still exist while a replacement subscription is pending.
	// Before the first snapshot, leave any saved answer untouched.
	if c.cur.ask != nil {
		c.board.preview.draft.dialog = c.previewAnswer()
	}
	c.board.preview.draft.target = draftTarget(v.item)
	c.detachInput(c.cur)
	v.saveDraft(v.key, c)
}

func (v *inboxPreview) selectTask(m *Model, scope *daemonScope, item proto.InboxItem, online bool) tea.Cmd {
	if scope == nil {
		v.release()
		v.key, v.item, v.failure, v.online = previewKey{}, proto.InboxItem{}, "", false
		return nil
	}
	key := previewKey{scope.key, historyKey(item.LogicalID, "")}
	if scope == &m.daemonScope {
		key.host = m.daemonKey()
	}
	if item.LogicalID == "" {
		key.session = "handle:" + item.Session
	}
	sameHandle := item.Session == "" || item.Session == v.item.Session || v.child != nil && item.Session == v.child.cur.session
	if v.key == key && v.online == online && sameHandle {
		v.item = item
		return nil
	}
	v.release()
	v.key, v.item, v.online, v.failure = key, item, online, ""
	if !online {
		return nil
	}
	dial := m.dial
	if scope != &m.daemonScope {
		dial, _, _ = m.dialerFor(scope.item())
	}
	if dial == nil {
		v.failure = m.tr("Cannot connect to this host", "无法连接此主机")
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	c := &Model{
		ctx: ctx, opts: m.opts, manualPump: m.manualPump,
		answered: make(map[string]bool), previews: make(map[string]*proto.ModelsPreviewResult),
	}
	c.info = scope.info
	v.child, v.cancel = c, cancel
	t := c.addTab(item.Cwd)
	c.cur = t
	t.logicalID, t.session = item.LogicalID, item.Session
	c.board.preview.key, c.board.preview.draft = key, &previewDraft{}
	if d := v.saved[key]; d != nil {
		delete(v.saved, key)
		d.restore(c)
	}
	return previewCommand(c, func() tea.Msg {
		attempt, stop := context.WithTimeout(ctx, 12*time.Second)
		defer stop()
		conn, info, err := dial(attempt)
		if conn != nil {
			context.AfterFunc(ctx, conn.Close)
		}
		return previewConnected{conn, info, err}
	})
}

func (v *inboxPreview) update(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	e, ok := msg.(previewMsg)
	if !ok {
		return false, nil
	}
	if handled, cmd := v.deliveryUpdate(m, e); handled {
		return true, cmd
	}
	c := v.child
	if c == nil || e.owner != c {
		return true, nil
	}
	var cmd tea.Cmd
	switch x := e.msg.(type) {
	case previewConnected:
		if x.err != nil || x.conn == nil {
			v.failure = m.tr("Cannot connect to this host", "无法连接此主机")
			v.release()
			return true, nil
		}
		// A transient handle must not be rebound to a new daemon process.
		if c.info.StartedAt != 0 && (c.info.StartedAt != x.info.StartedAt || c.info.PID != x.info.PID) {
			if c.cur.logicalID == "" {
				v.failure = m.tr("Session expired", "会话已失效")
				v.release()
				return true, nil
			}
			c.cur.session = ""
		}
		c.conn = x.conn
		c.setInfo(x.info)
		// A previous lookup may have returned not_found before admission.
		// Re-check only the held IDs; never reconstruct or repeat a submit.
		cmd = tea.Batch(c.next(), c.attachTab(c.cur), c.queryOperations(c.cur, false))
	case wireMsg:
		if x.closed {
			v.failure = m.tr("Preview disconnected", "预览连接已断开")
			v.release()
			return true, nil
		}
		// This event consumed the only reader. If a patch retires the
		// visible preview, a committed write still needs its reply.
		retire := func(reason string) (bool, tea.Cmd) {
			v.failure = reason
			v.release()
			if v.pending[v.key].owner == c {
				return true, previewCommand(c, c.next())
			}
			return true, nil
		}
		var err error
		switch x.Event {
		case "":
			r, _ := x.Tag.(request)
			if x.Error != nil && (r.method == proto.MethodSessionOpen ||
				r.method == proto.MethodSessionSubscribe && (x.Error.Code != proto.CodeNotFound || c.cur.logicalID == "")) {
				return retire(cmp.Or(line(x.Error.Message), m.tr("Cannot open preview", "无法打开预览")))
			}
			before := c.cur.snapshot.ItemBase
			cmd, err = c.response(x.Message)
			// A manual request at the top of a short window should reveal
			// the preceding page, not keep it hidden above the old anchor.
			if c.cur.snapshot.ItemBase < before && c.cur.offset == 0 && !c.cur.follow {
				v.pageUp = true
			}
		case proto.EventSessionPatch, proto.EventSessionOperationChanged:
			cmd, err = c.event(x.Frame)
		case proto.EventSessionClosed:
			if closed, _ := decode[proto.SessionClosed](x.Data); closed.Session == c.cur.session {
				c.cur.inlineDialog = inlineDialog{}
				c.board.preview.draft.dialog = nil
				if closed.Reason == "deleted" || c.cur.logicalID == "" {
					return retire(m.tr("Session closed", "会话已关闭"))
				}
				cmd = c.lostQuiet(c.cur)
			}
		}
		wrongSession := v.item.LogicalID != "" && c.cur.logicalID != v.item.LogicalID
		if err != nil || wrongSession || c.cur.ready && c.cur.meta().Hidden {
			return retire(m.tr("Preview no longer available", "预览已失效"))
		}
		if c.cur.ready {
			v.retrying = false
		}
		if d := c.board.preview.draft; c.cur.ready && d.dialog != nil {
			d.dialog.restore(c)
			d.dialog = nil
		}
		// No background history polling in a preview. A conflict or
		// patch invalidates the old chunk; PgUp can request a fresh one.
		if d := c.cur.deferred; d != nil && !d.pending {
			c.cur.deferred = nil
		}
		cmd = tea.Batch(c.next(), cmd)
	case localFailure:
		v.failure = m.tr("Request failed · no automatic resend", "请求失败 · 不会自动重发")
		v.release()
		return true, nil
	}
	return true, previewCommand(c, cmd)
}

func (v *inboxPreview) view(m *Model, w, h int, focused bool) []string {
	v.composer, v.displayed = false, nil
	if h < 1 || w < 1 {
		return fitRows(nil, w, h)
	}
	th := m.opts.Theme
	c := v.child
	if c == nil || !c.cur.ready || w < 10 || h < 4 {
		status := m.tr("Loading conversation…", "正在加载会话…")
		switch {
		case !v.online:
			status = m.tr("Offline", "主机已离线")
		case v.failure != "":
			status = v.failure
			if !m.board.search && !m.sideFocus {
				status = m.tr("r retry · ", "r 重试 · ") + status
			}
		case c != nil && c.toast.text != "":
			status = line(c.toast.text)
		case c != nil && c.cur.ready:
			status = m.tr("Enlarge the pane", "请放大预览区域")
		}
		return fitRows([]string{paint(status, th.Muted), line(v.item.Summary)}, w, h)
	}
	c.opts.Theme, c.frame, c.width, c.height = th, m.frame, w, h
	c.lay = layout{paneW: w, mainW: w}
	t := c.cur
	c.syncDialogs()
	v.displayed = t.ask
	if t.ask != nil {
		t.ask.tag = "inboxDialog"
		t.ask.edit.Area.SetVirtualCursor(focused)
	}
	var bottom []string
	if t.ask == nil && len(t.meta().Dialogs) == 0 && !v.item.ReadOnly && !t.meta().ReadOnly && h > 5 {
		e := &t.editor
		e.Area.SetStyles(c.editorStyles())
		e.Area.SetVirtualCursor(focused)
		e.Area.Placeholder = m.tr("Follow up…", "发送后续消息…")
		e.Resize(w-4, min(5, h/4))
		border := th.Border
		if focused {
			border = th.Accent
		}
		bottom = plainBox(strings.Split(e.View(), "\n"), w, " ", border)
		hint := m.tr(" ↵ Send  ·  PgUp More context", " ↵ 发送  ·  PgUp 更多上下文")
		if len(c.board.preview.draft.rejected) != 0 {
			hint = m.tr(" Ctrl+R Restore unsent in empty editor", " Ctrl+R 在空输入框恢复未发送内容")
		}
		bottom = append(bottom, paint(hint, th.Muted))
		v.composer = true
	}
	if len(t.meta().Dialogs) != 0 && t.ask == nil {
		bottom = append(bottom, paint(m.tr("Waiting for confirmation…", "正在等待确认…"), th.Muted))
	}
	if v.item.Kind == "error" {
		reason := cmp.Or(v.item.Summary, t.meta().Error, m.tr("Turn failed", "本轮执行失败"))
		bottom = append([]string{paint("! "+line(reason), th.Error)}, bottom...)
	}
	if v.pending[v.key].owner != nil && t.ask != nil {
		bottom = append(bottom, paint(c.tr("Waiting for confirmation…", "正在等待确认…"), th.Muted))
	} else if c.toastActive(time.Now()) {
		bottom = append(bottom, paint(line(c.toast.text), th.Warning))
	} else if len(t.uncertain) > 0 {
		bottom = append(bottom, paint(c.tr("Delivery unconfirmed · not resent", "发送结果待核实 · 未自动重发"), th.Warning))
	}
	c.lay.bodyHeight = max(1, h-len(bottom))
	rows := c.transcript(t, w, c.lay.bodyHeight)
	if v.pageUp {
		v.pageUp = false
		c.scroll(-max(1, c.lay.bodyHeight-2))
		rows = c.transcript(t, w, c.lay.bodyHeight)
	}
	// In the full conversation the answer card hugs the composer. Here
	// there is no composer under a question: keep it next to the context.
	if !t.hasItems() {
		clear(rows[:max(0, len(rows)-t.askHeight)])
		if t.ask == nil && v.item.Kind == "unread" {
			copy(rows, wrapText(line(v.item.Summary), w))
		}
	}
	if t.ask != nil && t.follow && t.transcriptLines()+2 <= len(rows) {
		label := c.tr("? Waiting for you", "? 等待回复")
		if age := relTime(v.item.At, time.Now().Add(c.skew)); age != "" {
			label += " · " + age
		}
		y := t.doc.LineCount() + 2
		rows[y-1] = "  " + bold(label, th.Warning)
		copy(rows[y:], rows[c.lay.ask.y:])
		clear(rows[y+t.askHeight:])
		c.lay.ask.y = y
	}
	rows = append(rows, bottom...)
	if p := c.top(); p != nil {
		rows, _ = c.placePopup(rows, p, w, h, h)
	}
	return fitRows(rows, w, h)
}

func (v *inboxPreview) retryable() bool {
	return v.child == nil && v.online && v.failure != ""
}

func (v *inboxPreview) input(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	c := v.child
	if v.retryable() {
		if key, ok := msg.(tea.KeyPressMsg); ok && config.KeyChord(key) == "r" {
			scope := m.parked[v.key.host]
			if v.key.host == m.daemonKey() {
				scope = &m.daemonScope
			}
			v.online = false
			cmd := v.selectTask(m, scope, v.item, true)
			v.retrying = v.child != nil
			return true, cmd
		}
	}
	if c == nil || !c.cur.ready {
		return false, nil
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyEscape && c.top() == nil {
		if p := c.cur.ask; p != nil && p == v.displayed && p.quest != nil && p.quest.input {
			return true, previewCommand(c, c.popupKey(p, key))
		}
		// Esc leaves preview focus. Never cancel a live approval implicitly.
		return false, nil
	}
	// A sibling client may have advanced the form since the previous
	// frame. Never route a queued click/Enter to the replacement question.
	if v.displayed != c.cur.ask {
		return true, nil
	}
	if v.pending[v.key].owner != nil && c.cur.ask != nil {
		return true, nil
	}
	before := c.cur.sendingOp
	cmd := v.handleInput(c, msg)
	answered := v.displayed != nil && c.answered[dialogKey(c.cur.session, v.displayed.dialog)]
	if cmd != nil && v.pending[v.key].owner == nil && (before != c.cur.sendingOp || answered) {
		if v.pending == nil {
			v.pending = make(map[previewKey]previewDelivery)
		}
		v.pending[v.key] = previewDelivery{c, v.cancel, c.cur.sendingOp}
	}
	return true, previewCommand(c, cmd)
}

func (v *inboxPreview) handleInput(c *Model, msg tea.Msg) tea.Cmd {
	t := c.cur
	readOnly := v.item.ReadOnly || t.meta().ReadOnly
	scroll := func(delta int) tea.Cmd {
		if delta < 0 && t.hasHistoryMarkers && !t.dirty && t.deferred == nil {
			if target, ok := c.nearHistory(t); ok && target.index >= 0 {
				return c.readHistoryItem(t, target.index-t.snapshot.ItemBase)
			}
		}
		cmd := c.scrollTranscript(delta)
		if delta < 0 && t.offset == 0 && cmd == nil {
			return c.previousHistory(t)
		}
		return cmd
	}
	switch e := msg.(type) {
	case tea.MouseWheelMsg:
		if c.top() != nil {
			return c.wheel(e.Mouse())
		}
		if e.Button == tea.MouseWheelUp {
			return scroll(-3)
		}
		return scroll(3)
	case tea.MouseClickMsg:
		if e.Button != tea.MouseLeft || readOnly {
			return nil
		}
		if p := c.top(); p != nil {
			return c.popupClick(p, c.lay.popup, e.X, e.Y)
		}
		if c.askHit(e.X, e.Y) {
			t.focusAsk()
			return c.popupClick(t.ask, c.lay.ask, e.X, e.Y)
		}
	case tea.PasteMsg:
		if readOnly || c.top() != nil {
			return nil
		}
		if t.canAnswer() && t.ask.hasEdit {
			t.focusAsk()
			return c.editPopup(t.ask, "", e)
		}
		if v.composer && len(t.meta().Dialogs) == 0 {
			return t.editor.Update("", e)
		}
	case tea.KeyPressMsg:
		ch := config.KeyChord(e)
		if p := c.top(); p != nil && !readOnly {
			return c.popupKey(p, e)
		}
		switch e.Code {
		case tea.KeyPgUp:
			return scroll(-max(1, c.lay.bodyHeight-2))
		case tea.KeyPgDown:
			return scroll(max(1, c.lay.bodyHeight-2))
		}
		if readOnly {
			return nil
		}
		if ch == "ctrl+enter" {
			if t.canAnswer() && t.ask.kind == kindEditor {
				e = tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
			} else {
				e = tea.KeyPressMsg{Code: tea.KeyEnter}
			}
			ch = config.KeyChord(e)
		}
		if t.canAnswer() {
			if !t.askFocus {
				t.focusAsk()
				return nil
			}
			return c.popupKey(t.ask, e)
		}
		if !v.composer || len(t.meta().Dialogs) != 0 {
			return nil
		}
		d := c.board.preview.draft
		if ch == "ctrl+r" && len(d.rejected) != 0 {
			if t.editor.Value() == "" {
				t.setDraft(d.rejected[0])
				d.rejected = d.rejected[1:]
			}
			return nil
		}
		if c.opts.Keys.Matcher(ch)("tui.input.submit") {
			if v.pending[v.key].owner != nil {
				return nil
			}
			if strings.HasPrefix(strings.TrimSpace(t.editor.Value()), "/") {
				return c.warn(c.tr("Open the conversation to run commands", "请打开会话执行命令"))
			}
			return c.send()
		}
		return t.editor.Update(c.opts.Keys.EditorAction(ch, true), e)
	}
	return nil
}
