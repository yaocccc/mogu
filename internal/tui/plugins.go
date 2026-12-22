package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const pluginPrefix = "plugin:"

// Never insert arbitrary daemon text as a slash command in the editor.
var pluginCommandName = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}\.[\p{L}\p{N}_-]{1,32}$`)

type pluginAlias struct {
	target    string // qualified name for plugins.run
	ambiguous bool
}

func (m *Model) setPluginCommands(names []string) {
	m.info.PluginCommands = names
	var next map[string]pluginAlias
	if m.conn != nil {
		next = make(map[string]pluginAlias)
		for _, name := range names {
			if !pluginCommandName.MatchString(name) {
				continue
			}
			_, short, _ := strings.Cut(name, ".")
			next[name] = pluginAlias{target: name}
			if _, builtin := m.findBuiltin(short); builtin {
				continue
			}
			if prev, ok := next[short]; ok && prev.target != name {
				next[short] = pluginAlias{ambiguous: true}
			} else {
				next[short] = next[name]
			}
		}
		// A command removed during editing must not turn into a prompt.
		for name := range m.pluginNames {
			// /summary already has a safe local fallback. A tombstone
			// would mask the built-in when a summary is registered.
			if _, ok := next[name]; !ok && name != summaryCommand.name {
				next[name] = pluginAlias{}
			}
		}
	}
	m.pluginNames = next
	for _, t := range m.tabs {
		m.refreshSlash(t)
	}
}

func (m *Model) refreshSlash(t *tab) {
	if t.comp.kind == '/' {
		t.comp.items = m.slashItems(t, t.comp.query)
		t.comp.index = min(t.comp.index, max(0, len(t.comp.items)-1))
	}
}

// The explicit plugin prefix is always reserved.
func (m *Model) pluginSlash(text string, follow bool) (tea.Cmd, bool) {
	name, args := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i:])
	}
	name, prefixed := strings.CutPrefix(name, pluginPrefix)
	alias, known := m.pluginNames[name]
	if !known && !prefixed {
		return nil, false
	}
	if alias.ambiguous {
		return m.warn(m.tr("Ambiguous plugin command · use /id.name", "多个插件注册了此命令 · 请用 /id.name")), true
	}
	if alias.target == "" || prefixed && alias.target != name {
		return m.warn(m.tr("Plugin command unavailable · not sent", "插件命令不可用 · 未发送")), true
	}
	// Only a typed slash can authorize forwarding. The target was validated
	// by setPluginCommands; neither the name nor arguments come from Lua.
	f := &nativeForward{alias: name, target: alias.target, args: args, follow: follow,
		route: m.nativeCommandRoute(m.cur), grant: m.cur.owner.commands}
	return m.startPlugin(alias.target, args, f), true
}

type nativeForward struct {
	alias, target, args, route string
	grant                      uint64
	follow                     bool
}

func (m *Model) nativeCommandRoute(t *tab) string {
	s := &t.snapshot.Meta
	if !t.actions().Commands || t.switchOp != "" || s.ActiveRoute == "" ||
		s.SelectedRoute != s.ActiveRoute || t.meta().SelectedRoute != s.ActiveRoute {
		return ""
	}
	if r, known := routeByID(m.routeRows(t), s.ActiveRoute); known && r.BackendID != s.Source {
		return ""
	}
	return s.ActiveRoute
}

func (m *Model) runPlugin(name, args string) tea.Cmd {
	return m.startPlugin(name, args, nil)
}

func (m *Model) startPlugin(name, args string, forward *nativeForward) tea.Cmd {
	t := m.cur
	if len(t.images) != 0 || t.pasting != 0 {
		return m.warn(m.tr("Plugin commands require text only · draft kept", "插件命令只接受文本 · 草稿已保留"))
	}
	draft := t.editor.Value()
	t.setDraft("")
	t.recall = -1
	r := request{method: proto.MethodPluginsRun, tab: t.id, session: t.session, cwd: t.cwd,
		logicalID: t.logicalID, epoch: t.epoch, version: t.editor.Revision(), draft: draft, forward: forward}
	m.pluginSeq++
	r.pluginSeq = m.pluginSeq
	params := proto.PluginRunParams{Name: name, Args: args}
	if t.ready && t.session != "" {
		params.Session, params.BindingEpoch = t.session, &r.epoch
	}
	t.pendingPlugin = &r
	return m.call(r, params)
}

// Only the latest command can still own the cleared editor. A rebind retires
// that command, as does a reply or a disconnect.
func (t *tab) finishPlugin(r request) bool {
	if t == nil || t.pendingPlugin == nil || t.pendingPlugin.version != r.version {
		return false
	}
	t.pendingPlugin = nil
	return t.session == r.session && t.logicalID == r.logicalID && t.epoch == r.epoch && t.cwd == r.cwd
}

func (t *tab) pluginDraftUnchanged(r request) bool {
	return t.editor.Revision() == r.version && t.editor.Value() == "" && len(t.images) == 0 && t.pasting == 0
}

func (m *Model) forwardNative(t *tab, r request, v proto.PluginRunResult, unchanged bool) tea.Cmd {
	f := r.forward
	if f == nil { // Not invoked by a typed slash command.
		return nil
	}
	if unchanged {
		t.setDraft(r.draft)
	}
	if t != m.cur {
		return nil
	}
	if !unchanged {
		return m.warn(m.tr("Command not sent · draft changed", "草稿已修改 · 命令未发送"))
	}
	_, local, _ := strings.Cut(f.target, ".")
	extension := t.commandsLoaded && slices.ContainsFunc(t.offlineCommands(), func(c proto.Command) bool {
		return c.Name == local && c.Source == "extension"
	})
	if v.Editor != "" || v.Notify != "" || v.Open != nil || r.pluginSeq != m.pluginSeq ||
		m.pluginNames[f.alias].target != f.target ||
		f.route == "" || f.route != m.nativeCommandRoute(t) || f.grant != t.owner.commands || !extension {
		return m.warn(m.tr("Command unavailable · draft kept", "命令不可用 · 草稿已保留"))
	}
	text := "/" + local
	if f.args != "" {
		text += " " + f.args
	}
	return m.submitDraft(f.follow, text)
}

func (m *Model) pluginReply(r request, t *tab, msg client.Message) (tea.Cmd, error) {
	if r.action == contextHost {
		return m.contextReply(r, t, msg), nil
	}
	if !t.finishPlugin(r) {
		return nil, nil
	}
	unchanged := t.pluginDraftUnchanged(r)
	if msg.Error != nil {
		if unchanged {
			t.setDraft(r.draft)
		}
		if t == m.cur {
			m.warn(m.tr("Plugin command failed · not retried", "插件命令失败 · 未重试"))
		}
		return nil, nil
	}
	return receiveJSON(msg.Result, func(v proto.PluginRunResult) tea.Cmd {
		if v.ForwardNative {
			return m.forwardNative(t, r, v, unchanged)
		}
		if v.Editor != "" && unchanged {
			t.editor.ReplaceDraft(render.Clean(v.Editor))
		}
		if t == m.cur {
			if r.pluginSeq == m.pluginSeq && unchanged && !m.sideFocus {
				m.openPluginView(t, v.Open, false)
			}
			if v.Editor != "" && !unchanged {
				m.warn(m.tr("Plugin result not inserted · draft changed", "草稿已修改 · 未填入插件结果"))
			} else if v.Notify != "" {
				m.notice(v.Notify)
			}
		}
		return nil
	})
}

// reload asks the chat daemon to reread its own mogud.json and plugins.
// It needs no session or plugin, and is never resent on failure.
func (m *Model) reload(arg string) tea.Cmd {
	if arg != "" {
		return m.warn(m.tr("Usage: /reload (no arguments) · not sent", "用法：/reload（不带参数）· 未发送"))
	}
	return m.call(request{method: proto.MethodDaemonReload}, nil)
}

func (m *Model) reloaded(v proto.ReloadResult) tea.Cmd {
	msg := fmt.Sprintf(m.tr("mogud config and plugins reloaded · %d active", "已重载 mogud 配置与插件 · %d 个插件运行中"), len(v.Plugins))
	if len(v.Errors) == 0 {
		return m.notice(msg)
	}
	errs := make([]string, len(v.Errors))
	for i, e := range v.Errors {
		errs[i] = line(e)
	}
	return m.warn(msg + m.tr(" · failed to load: ", " · 加载失败：") + strings.Join(errs, "; "))
}

func (m *Model) reloadFailed(e *proto.Error) tea.Cmd {
	switch e.Code {
	case proto.CodeBusy:
		return m.warn(m.tr("A reload is already running · not retried", "已有重载在进行 · 未重试"))
	case proto.CodeUnknown:
		return m.warn(m.tr("Reload outcome unknown · not retried", "重载结果未知 · 未重试"))
	}
	return m.fail(m.tr("Reload failed, nothing changed: ", "重载失败，未做任何更改：") + line(e.Message))
}
