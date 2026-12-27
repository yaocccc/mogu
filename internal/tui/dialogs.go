package tui

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

func dialogKey(session, id string) string { return session + "\x00" + id }

// dialogDeadline converts the daemon-clock deadline of a dialog to the local
// clock using the offset measured from DaemonInfo.Now.
func (m *Model) dialogDeadline(d proto.Dialog) time.Time {
	if d.TimeoutMS <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(d.Created + int64(d.TimeoutMS)).Add(-m.skew)
}

// Each tab keeps its own answer draft until the daemon removes the request.
func (m *Model) syncDialogs() {
	now := time.Now()
	for _, t := range m.tabs {
		if p := t.ask; p != nil && (p.session != t.session || (!p.deadline.IsZero() && !now.Before(p.deadline))) {
			t.inlineDialog = inlineDialog{}
		}
		if t.session == "" || !t.ready {
			continue
		}
		var first *proto.Dialog
		dialogs := t.meta().Dialogs
		pending := make(map[string]bool, len(dialogs))
		count := 0
		for i, d := range dialogs {
			pending[d.ID] = true
			dl := m.dialogDeadline(d)
			if m.answered[dialogKey(t.session, d.ID)] || (!dl.IsZero() && !now.Before(dl)) {
				continue
			}
			if first == nil || d.Created < first.Created {
				first = &dialogs[i]
			}
			count++
		}
		for k := range m.answered {
			if id, ok := strings.CutPrefix(k, t.session+"\x00"); ok && !pending[id] {
				delete(m.answered, k)
			}
		}
		if first == nil {
			t.inlineDialog = inlineDialog{}
			continue
		}
		if t.ask == nil || t.ask.dialog != first.ID {
			m.dismissPluginPanel(t)
			t.inlineDialog = inlineDialog{ask: m.dialogPopup(t.session, *first)}
			if t.editor.Value() == "" {
				t.focusAsk()
			}
		}
		t.askExtra = count - 1
	}
}

func (m *Model) answer(session, id string, r proto.DialogResponse) tea.Cmd {
	if t := m.byHandle(session); t != nil {
		for _, d := range t.meta().Dialogs {
			if d.ID == id && d.BindingEpoch != 0 {
				epoch := d.BindingEpoch
				r.BindingEpoch = &epoch
				break
			}
		}
	}
	m.answered[dialogKey(session, id)] = true
	m.syncDialogs()
	r.Session, r.Dialog = session, id
	return m.call(request{method: proto.MethodSessionDialog, session: session, file: id}, r)
}

func (m *Model) answerValue(session, id, v string) tea.Cmd {
	return m.answer(session, id, proto.DialogResponse{Value: &v})
}

// trustChoice marks the explicit in-memory session grant; it never carries a value.
type trustChoice struct{}

func (m *Model) answerCancel(session, id string) tea.Cmd {
	return m.answer(session, id, proto.DialogResponse{Cancelled: true})
}

// dialogPopup renders a session dialog according to its RPC method.
func (m *Model) dialogPopup(session string, d proto.Dialog) *popup {
	if q := d.Questionnaire; q != nil && !d.TrustSession && (d.Method == "input" || d.Method == "select") && len(q.Questions) > 0 && q.Active >= 0 && (len(q.Questions) == 1 && q.Active == 0 || len(q.Questions) > 1 && q.Active <= len(q.Questions)) {
		return m.questionnairePopup(session, d)
	}
	title := cmp.Or(d.Title, m.tr("Extension request", "扩展请求"))
	var p *popup
	switch d.Method {
	case "select":
		p = newPopup(kindList, title)
		for _, o := range d.Options {
			p.options = append(p.options, option{label: o, value: o})
		}
		if len(d.Options) > 6 {
			p.hasEdit, p.filter = true, true
		}
		p.choose = func(m *Model, o option) tea.Cmd { return m.answerValue(session, d.ID, o.value) }
	case "confirm":
		p = newPopup(kindConfirm, title)
		// Keep No first so the initial selection is safe; y/n remain shortcuts.
		p.options = []option{{label: m.tr("No", "否"), value: "no"}, {label: m.tr("Yes", "是"), value: "yes"}}
		p.choose = func(m *Model, o option) tea.Cmd {
			ok := o.value == "yes"
			return m.answer(session, d.ID, proto.DialogResponse{Confirmed: &ok})
		}
	default: // editor or single-line input
		if d.Method == "editor" {
			p = newPopup(kindEditor, title)
			p.help = m.compactKey("tui.input.newLine", "ctrl+j") + m.tr(" new line · ^S confirm · ", " 换行 · ^S 确认 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
		} else {
			p = newPopup(kindInput, title)
			p.edit.Area.Placeholder = line(d.Placeholder)
			if len(d.Options) > 0 {
				p.edit.Area.Placeholder = cmp.Or(p.edit.Area.Placeholder, m.tr("Or type your answer", "或输入你的回答"))
				p.choose = func(m *Model, o option) tea.Cmd { return m.answerValue(session, d.ID, o.value) }
				// Never silently complete a typed answer to a matching label.
				p.change = func(_ *Model, p *popup) tea.Cmd {
					p.kind, p.options = kindInput, nil
					if p.edit.Value() == "" {
						p.kind = kindList
						for _, o := range d.Options {
							p.options = append(p.options, option{label: o, value: o})
						}
					}
					return nil
				}
			}
		}
		p.hasEdit = true
		p.edit.SetValue(render.Clean(d.Prefill))
		if p.change != nil {
			p.change(m, p)
		}
		p.submit = func(m *Model, text string) tea.Cmd { return m.answerValue(session, d.ID, text) }
	}
	p.message = d.Message
	if d.TrustSession && (d.Method == "select" || d.Method == "confirm") {
		// Last, never default and without a shortcut: a deliberate choice only.
		label := m.tr("Trust this session", "信任此会话")
		p.options = append(p.options, option{label: label, data: trustChoice{}})
		note := m.tr("Session only: auto-approve pending and future supported commands, network access, file changes and permissions in this session until the daemon restarts (not saved to disk). Actions can affect other paths.",
			"仅当前会话：自动批准此会话中待处理及后续受支持的命令、联网、文件修改及权限请求，直至 daemon 重启（不写入磁盘）。操作可影响目录之外。")
		p.message = strings.TrimSpace(d.Message + "\n" + note)
		choose := p.choose
		p.choose = func(m *Model, o option) tea.Cmd {
			if _, ok := o.data.(trustChoice); !ok {
				return choose(m, o)
			}
			grant := func() tea.Cmd {
				return m.answer(session, d.ID, proto.DialogResponse{TrustSession: true})
			}
			if p.messageEnd && p.messageTop == 0 {
				return grant()
			}
			// Don't grant from a clipped card. Let the user read the entire
			// scope, even when a long command would crowd it out.
			review := m.push(newPopup(kindText, label))
			review.message = note + "\n" + m.keyLabel("tui.select.confirm") + m.tr(" to trust this session", " 确认信任此会话")
			review.extra = func(m *Model, r *popup, ch string) (tea.Cmd, bool) {
				if !m.opts.Keys.Matcher(ch)("tui.select.confirm") {
					return nil, false
				}
				if !r.messageEnd {
					return nil, true
				}
				m.pop(r)
				if m.cur == nil || m.cur.ask != p || !m.cur.canAnswer() {
					return nil, true
				}
				return grant(), true
			}
			return nil
		}
	}
	p.session, p.dialog, p.tag = session, d.ID, "dialog"
	p.deadline = m.dialogDeadline(d)
	p.cancel = func(m *Model) tea.Cmd { return m.answerCancel(session, d.ID) }
	return p
}

// The answer draft belongs to its tab, not the modal stack. Only the height
// contributes to transcript scrolling; card rows are never document targets.
type inlineDialog struct {
	ask                 *popup
	askFocus            bool
	askExtra, askHeight int
}

func (t *tab) canAnswer() bool {
	return t.ask != nil && t.ready && t.session == t.ask.session && (t.ask.deadline.IsZero() || time.Now().Before(t.ask.deadline))
}
func (t *tab) focusAsk()            { t.askFocus, t.follow = true, true }
func (t *tab) transcriptLines() int { return t.doc.LineCount() + t.askHeight }

func (m *Model) askHit(x, y int) bool {
	l := m.lay
	return m.cur.canAnswer() && y >= l.bodyTop && y < l.bodyTop+l.bodyHeight && l.ask.contains(x, y)
}

func (m *Model) askRows(t *tab, w, h int) []string {
	p := t.ask
	if p == nil {
		return nil
	}
	left := min(2, max(0, w-12))
	rows, g := m.renderPopup(p, w-left, h)
	g.x = left
	m.lay.ask = g
	for i, s := range rows {
		if !t.askFocus || !t.canAnswer() {
			s = paint(ansi.Strip(s), m.opts.Theme.Muted)
		}
		rows[i] = strings.Repeat(" ", left) + s
	}
	return rows
}

func (m *Model) askTitle(p *popup) string {
	s := line(p.title)
	if t := m.cur; t.ask == p && t.askExtra > 0 {
		s += fmt.Sprintf(" +%d", t.askExtra)
	}
	return s
}

// askHint names the way back to the card: Enter only while the editor is
// empty, since it otherwise sends the draft.
func (m *Model) askHint(t *tab) string {
	if t.editor.Value() != "" {
		return m.tr("F6 to answer", "F6 作答")
	}
	if key := m.keyLabel("tui.input.submit"); key != "—" {
		return key + m.tr(" / F6 answer", " / F6 作答")
	}
	return m.tr("F6 to answer", "F6 作答")
}

func (m *Model) askHelp(p *popup, help string) string {
	if m.cur.ask != p {
		return help
	}
	if !m.cur.askFocus || !m.cur.canAnswer() {
		return m.askHint(m.cur)
	}
	// Reserve the leading cells for the two ways out even on narrow panes.
	cancel := m.keyLabel("tui.select.cancel")
	if help == "" {
		help = cmp.Or(p.help, m.popupConfirmKey()+m.tr(" confirm", " 确定"))
	}
	// The pending card may have been built before a language switch.
	actions := strings.TrimSuffix(strings.TrimSuffix(help, " · "+cancel+" cancel"), " · "+cancel+" 取消")
	if p.message != "" && (!p.messageEnd || p.messageTop > 0) {
		actions = m.tr("Shift+↑↓ read · ", "Shift+↑↓ 阅读 · ") + actions
	}
	if p.tag == "inboxDialog" && (p.quest == nil || !p.quest.input) {
		return actions + m.tr(" · esc list", " · esc 列表")
	}
	exit := m.tr(" cancel · ", " 取消 · ")
	if p.quest != nil && p.quest.input {
		exit = m.tr(" back · ", " 返回 · ")
	}
	return m.tr("tab later · ", "tab 稍后 · ") + cancel + exit + actions
}
