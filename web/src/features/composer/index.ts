import { registerCommand, registerRegion } from '@/ext'
import { Events } from '@/protocol/types'
import { onEvent } from '@/stores/connection'
import { abort, activeTab, newDraft, sessions, tabBySession, tabMeta } from '@/stores/sessions'
import { routed } from '@/stores/routes'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import Composer from './Composer.vue'
import HandoffHint from './HandoffHint.vue'
import { chooseThinking, compact, dequeue } from './actions'
import { queued } from './queue'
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

  registerCommand({ name: 'new', description: () => t('New session (a local draft until the first send)', '新建会话（首次发送前只是本地草稿）'), run: () => void newDraft(), order: 10 })
  registerCommand({
    name: 'model',
    description: () => t('Open the model panel (model, thinking level, Fastmode)', '打开模型面板（模型、思考档位、Fastmode）'),
    available: (ctx) => !!ctx.tab,
    run: (ctx) => openPanel(ctx.tab ?? activeTab.value),
    order: 20,
  })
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
  registerCommand({
    name: 'thinking',
    args: '[level]',
    description: () => t('Open the model panel; with a level, set it', '打开模型面板；带档位时直接设置'),
    available: (ctx) => !!ctx.tab,
    run: (ctx) => {
      if (!ctx.tab) return
      if (!ctx.args) openPanel(ctx.tab)
      else void chooseThinking(ctx.tab, ctx.args.split(/\s+/)[0])
    },
    order: 30,
  })
  registerCommand({
    name: 'compact',
    args: '[instructions]',
    description: () => t('Compact the context', '压缩上下文'),
    available: (ctx) => !!ctx.tab?.session,
    run: (ctx) => compact(ctx.tab, ctx.args),
    order: 40,
  })
  registerCommand({
    name: 'abort',
    description: () => t('Stop the current run', '中止当前运行'),
    available: (ctx) => !!ctx.tab?.session,
    run: (ctx) => {
      if (ctx.tab) void abort(ctx.tab.id)
    },
    order: 50,
  })
  registerCommand({
    name: 'dequeue',
    description: () => t('Take queued messages back into the input (Alt+↑)', '把排队中的消息取回输入框（Alt+↑）'),
    available: (ctx) => !!ctx.tab?.session && !tabMeta(ctx.tab)?.readOnly && queued(tabMeta(ctx.tab)).length > 0,
    run: (ctx) => {
      if (ctx.tab) void dequeue(ctx.tab)
    },
    order: 55,
  })
}
