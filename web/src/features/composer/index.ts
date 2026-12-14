import { registerBuiltin, registerCommand, registerRegion, type CommandContext } from '@/ext'
import { Events } from '@/protocol/types'
import { inWorkspace } from '@/stores/daemons'
import { onEvent } from '@/stores/connection'
import { abort, activeTab, newDraft, sessions, tabBySession, tabMeta } from '@/stores/sessions'
import { routed } from '@/stores/routes'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import Composer from './Composer.vue'
import HandoffHint from './HandoffHint.vue'
import { chooseThinking, compact, dequeue } from './actions'
import { queued } from './queue'
import { reloadDaemon } from './reload'
import { composer, installComposerState, openPanel, nativeSpeedRow, selectedModelRoute } from './state'

/**
 * The input area (with its model controls and status line) and the basic
 * session commands. Region composer.footer is drawn in the status line under
 * the box, for extension widgets.
 */
export function install(): void {
  installComposerState()
  registerRegion('composer', Composer)
  registerRegion('composer.above', HandoffHint, { order: 190 }) // directly above WorkingLine

  // session.editor: the session store puts the text in the draft; bring the
  // caret there once it has.
  onEvent(Events.SessionEditor, (v) => {
    queueMicrotask(() => {
      if (v?.session && tabBySession(v.session)?.id === sessions.activeId) composer.focus++
    })
  })

  registerBuiltin('new', ['New session (a local draft until the first send)', '新建会话（首次发送前只是本地草稿）'],
    () => inWorkspace(() => newDraft()), { order: 10 })
  registerBuiltin('model', ['Open the model panel (model, thinking level, Fastmode)', '打开模型面板（模型、思考档位、Fastmode）'],
    ({ tab }) => openPanel(tab ?? activeTab.value), { order: 20, available: ({ tab }) => !!tab })
  for (const name of ['fast', 'ultrafast']) registerCommand({
    name, args: '[on|off]', order: 25,
    description: () => t('Toggle Codex ' + name + ' speed', '切换 Codex ' + name + ' 档位'),
    available: ({ tab }) => {
      const route = selectedModelRoute(tab)
      return !!tab && routed() && (!route || route.provider === 'codex')
    },
    run: ({ tab, args }) => {
      const row = nativeSpeedRow(tab)
      if (!row?.chooseNative || !['', 'on', 'off'].includes(args)) {
        toast('warning', t('Check available speeds in /model', '请在 /model 查看当前模型支持的档位'))
        return
      }
      row.chooseNative(args === 'off' || (!args && row.value === name) ? 'normal' : name)
    },
  })
  registerBuiltin('thinking', ['Open the model panel; with a level, set it', '打开模型面板；带档位时直接设置'], ({ tab, args }) => {
    if (!tab) return
    if (!args) openPanel(tab)
    else void chooseThinking(tab, args.split(/\s+/)[0])
  }, { args: '[level]', order: 30, available: ({ tab }) => !!tab })

  const hasSession = ({ tab }: CommandContext) => !!tab?.session
  registerBuiltin('compact', ['Compact the context', '压缩上下文'],
    ({ tab, args }) => compact(tab, args), { args: '[instructions]', order: 40, available: hasSession })
  registerBuiltin('abort', ['Stop the current run', '中止当前运行'],
    ({ tab }) => { if (tab) void abort(tab.id) }, { order: 50, available: hasSession })
  registerBuiltin('reload', ['Reload mogud plugins and config for every client (not Pi)', '为所有客户端重载 mogud 插件和配置（不含 Pi）'],
    ({ args }) => reloadDaemon(args), { order: 70 })
  registerBuiltin('dequeue', ['Take queued messages back into the input (Alt+↑)', '把排队中的消息取回输入框（Alt+↑）'],
    ({ tab }) => { if (tab) void dequeue(tab) }, {
      order: 55,
      available: ctx => hasSession(ctx) && !tabMeta(ctx.tab)?.readOnly && queued(tabMeta(ctx.tab)).length > 0,
    })
}
