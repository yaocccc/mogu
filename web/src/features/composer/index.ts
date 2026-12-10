import { registerCommand, registerRegion } from '@/ext'
import { Events } from '@/protocol/types'
import { onEvent } from '@/stores/connection'
import { abort, activeTab, closeTab, newDraft, sessions, tabBySession, tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import Composer from './Composer.vue'
import FooterInfo from './FooterInfo.vue'
import { chooseThinking, compact, dequeue } from './actions'
import { queued } from './queue'
import { composer, installComposerState, openPanel } from './state'

/** The input area, its footer and model panel, and the basic session commands. */
export function install(): void {
  installComposerState()
  registerRegion('composer', Composer)
  registerRegion('composer.footer', FooterInfo, { order: 100 })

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
  registerCommand({
    name: 'close',
    description: () => t('Close this tab (a running task continues in the daemon)', '关闭此标签（运行中的任务在 daemon 后台继续）'),
    available: (ctx) => !!ctx.tab,
    run: (ctx) => {
      if (ctx.tab) closeTab(ctx.tab.id)
    },
    order: 60,
  })
}
