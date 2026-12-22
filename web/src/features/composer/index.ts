import { registerBuiltin, registerRegion, type CommandContext } from '@/ext'
import { Events } from '@/protocol/types'
import { inWorkspace } from '@/stores/daemons'
import { onEvent } from '@/stores/connection'
import { ui } from '@/stores/ui'
import { abort, activeTab, startDraft, sessions, tabBySession } from '@/stores/sessions'
import { once } from '@/lib/once'
import Composer from './Composer.vue'
import HeaderStatus from './HeaderStatus.vue'
import TaskMetrics from './TaskMetrics.vue'
import HandoffHint from './HandoffHint.vue'
import { canCompact, compact } from './actions'
import { reloadDaemon } from './reload'
import { installComposerState, openPanel } from './state'

/**
 * Ctrl+L opens the model panel of the active tab, as in the terminal
 * client, when the browser lets the page see it; /model and a click on the
 * model name always work. Dialogs and IME composition keep the key.
 */
const installModelKey = once(() => window.addEventListener('keydown', (e) => {
  if (!e.ctrlKey || e.altKey || e.metaKey || e.shiftKey || e.key.toLowerCase() !== 'l') return
  if (e.defaultPrevented || e.isComposing || ui.layers.length || !activeTab.value) return
  e.preventDefault()
  openPanel(activeTab.value)
}))

/**
 * The input area (with its model controls and status line) and the basic
 * session commands. Region composer.footer is drawn in the status line under
 * the box, for extension widgets.
 */
export function install(): void {
  installComposerState()
  installModelKey()
  registerRegion('composer', Composer)
  registerRegion('header.context', HeaderStatus)
  registerRegion('composer.metrics', TaskMetrics)
  registerRegion('composer.above', HandoffHint, { order: 190 }) // above the bottom todos and WorkingLine

  // session.editor: the session store puts the text in the draft; bring the
  // caret there once it has.
  onEvent(Events.SessionEditor, (v) => {
    queueMicrotask(() => {
      if (v?.session && tabBySession(v.session)?.id === sessions.activeId) ui.inputFocus++
    })
  })

  registerBuiltin('new', ['New session (a local draft until the first send)', '新建会话（首次发送前只是本地草稿）'],
    () => inWorkspace(startDraft), { order: 10 })
  registerBuiltin('model', ['Open the model panel (model, thinking level, Fastmode)', '打开模型面板（模型、思考档位、Fastmode）'],
    ({ tab }) => openPanel(tab ?? activeTab.value), { order: 20, available: ({ tab }) => !!tab })
  const hasSession = ({ tab }: CommandContext) => !!tab?.session
  registerBuiltin('compact', ['Compact the context', '压缩上下文'],
    ({ tab, args }) => compact(tab, args), { args: '[instructions]', order: 40, available: ({ tab, args }) => canCompact(tab, args) })
  registerBuiltin('abort', ['Stop the current run', '中止当前运行'],
    ({ tab }) => { if (tab) void abort(tab.id) }, { order: 50, available: hasSession })
  registerBuiltin('reload', ['Reload mogud plugins and config for every client (listen and backends need a restart)', '为所有客户端重载 mogud 插件与配置（监听地址和后端需重启）'],
    ({ args }) => reloadDaemon(args), { order: 70 })
}
