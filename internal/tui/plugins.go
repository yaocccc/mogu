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

func (m *Model) pluginsAvailable() bool {
	return m.conn != nil && slices.Contains(m.info.Features, proto.FeaturePlugins)
}

func (m *Model) setPluginCommands(names []string) {
	m.info.PluginCommands = names
	var next map[string]pluginAlias
	if m.pluginsAvailable() {
		next = make(map[string]pluginAlias)
		for _, name := range names {
			if !pluginCommandName.MatchString(name) {
				continue
			}
			_, short, _ := strings.Cut(name, ".")
			next[name] = pluginAlias{target: name}
			if _, builtin := findBuiltin(short); builtin {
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
			if _, ok := next[name]; !ok {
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

// The legacy prefix is always reserved, even on older daemons.
func (m *Model) pluginSlash(text string) (tea.Cmd, bool) {
	name, args := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i:])
	}
	name, legacy := strings.CutPrefix(name, pluginPrefix)
	alias, known := m.pluginNames[name]
	if !known && !legacy {
		return nil, false
	}
	if alias.ambiguous {
		return m.warn(m.tr("Ambiguous plugin command · use /id.name", "多个插件注册了此命令 · 请用 /id.name")), true
	}
	if alias.target == "" || legacy && alias.target != name {
		return m.warn(m.tr("Plugin command unavailable · not sent", "插件命令不可用 · 未发送")), true
	}
	return m.runPlugin(alias.target, args), true
}

func (m *Model) runPlugin(name, args string) tea.Cmd {
	t := m.cur
	if len(t.images) != 0 || t.pasting != 0 {
		return m.warn(m.tr("Plugin commands require text only · draft kept", "插件命令只接受文本 · 草稿已保留"))
	}
	draft := t.editor.Value()
	t.setDraft("")
	t.recall = -1
	r := request{method: proto.MethodPluginsRun, tab: t.id, session: t.session, cwd: t.cwd,
		logicalID: t.logicalID, epoch: t.epoch, version: t.editor.Revision(), draft: draft}
	m.pluginSeq++
	r.pluginSeq = m.pluginSeq
	params := proto.PluginRunParams{Name: name, Args: args, Blocks: slices.Contains(m.info.Features, proto.FeaturePluginBlocks)}
	if params.Blocks || slices.Contains(m.info.Features, proto.FeaturePluginPanels) {
		if t.ready && t.session != "" {
			params.Session, params.BindingEpoch = t.session, &r.epoch
		}
		r.action = "panel"
		if params.Blocks {
			r.action = "blocks"
		}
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
	return updateJSON(msg.Result, func(v proto.PluginRunResult) {
		if v.Editor != "" && unchanged {
			t.editor.ReplaceDraft(render.Clean(v.Editor))
		}
		if t == m.cur {
			if r.pluginSeq == m.pluginSeq && unchanged && !m.sideFocus {
				switch {
				case r.action == "blocks":
					m.openPluginView(t, v.Open, false)
				case r.action == "panel" && v.Panel != nil:
					m.openPluginView(t, legacyPanelText(v.Panel), false)
				}
			}
			if v.Editor != "" && !unchanged {
				m.warn(m.tr("Plugin result not inserted · draft changed", "草稿已修改 · 未填入插件结果"))
			} else if v.Notify != "" {
				m.notice(v.Notify)
			}
		}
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
	case proto.CodeUnknownMethod:
		return m.warn(m.tr("This mogud cannot reload from clients · restart it or send SIGHUP", "此 mogud 不支持客户端重载 · 请重启或发送 SIGHUP"))
	case proto.CodeBusy:
		return m.warn(m.tr("A reload is already running · not retried", "已有重载在进行 · 未重试"))
	case proto.CodeUnknown:
		return m.warn(m.tr("Reload outcome unknown · not retried", "重载结果未知 · 未重试"))
	}
	return m.fail(m.tr("Reload failed, nothing changed: ", "重载失败，未做任何更改：") + line(e.Message))
}
