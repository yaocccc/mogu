import { registerBuiltin, registerRegion, type CommandContext } from '@/ext'
import { Events } from '@/protocol/types'
import { inWorkspace } from '@/stores/daemons'
import { onEvent } from '@/stores/connection'
import { ui } from '@/stores/ui'
import { abort, activeTab, newDraft, sessions, tabBySession } from '@/stores/sessions'
import Composer from './Composer.vue'
import HandoffHint from './HandoffHint.vue'
import { compact } from './actions'
import { reloadDaemon } from './reload'
import { installComposerState, openPanel } from './state'

/**
 * The input area (with its model controls and status line) and the basic
 * session commands. Region composer.footer is drawn in the status line under
 * the box, for extension widgets.
 */
export function install(): void {
  installComposerState()
  registerRegion('composer', Composer)
  registerRegion('composer.above', HandoffHint, { order: 190 }) // above the bottom todos and WorkingLine

  // session.editor: the session store puts the text in the draft; bring the
  // caret there once it has.
  onEvent(Events.SessionEditor, (v) => {
    queueMicrotask(() => {
      if (v?.session && tabBySession(v.session)?.id === sessions.activeId) ui.inputFocus++
    })
  })

  registerBuiltin('new', ['New session (a local draft until the first send)', '新建会话（首次发送前只是本地草稿）'],
    () => inWorkspace(() => newDraft()), { order: 10 })
  registerBuiltin('model', ['Open the model panel (model, thinking level, Fastmode)', '打开模型面板（模型、思考档位、Fastmode）'],
    ({ tab }) => openPanel(tab ?? activeTab.value), { order: 20, available: ({ tab }) => !!tab })
  const hasSession = ({ tab }: CommandContext) => !!tab?.session
  registerBuiltin('compact', ['Compact the context', '压缩上下文'],
    ({ tab, args }) => compact(tab, args), { args: '[instructions]', order: 40, available: hasSession })
  registerBuiltin('abort', ['Stop the current run', '中止当前运行'],
    ({ tab }) => { if (tab) void abort(tab.id) }, { order: 50, available: hasSession })
  registerBuiltin('reload', ['Reload mogud plugins and config for every client (not Pi)', '为所有客户端重载 mogud 插件和配置（不含 Pi）'],
    ({ args }) => reloadDaemon(args), { order: 70 })
}
