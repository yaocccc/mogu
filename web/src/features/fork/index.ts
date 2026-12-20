import { registerBuiltin, registerMessageAction } from '@/ext'
import { activeTab, sessionAction } from '@/stores/sessions'
import { openLayer, toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { cannotFork, forkChoices, forkPending, hasForkSource, requestFork } from './fork'
import ForkPicker from './ForkPicker.vue'

/**
 * "Fork from here" on your messages and /fork (a list of the session's
 * turns): the daemon copies the conversation up to that turn's reply into a
 * new session, which is then viewed, loaded cold (session.fork).
 */
export function install(): void {
  registerMessageAction('user', {
    id: 'fork',
    label: () => t('Fork from here', '从此轮 fork'),
    icon: 'fork',
    order: 50,
    // Owner actions never apply inside a read-only recording.
    when: (ctx) => !ctx.readonly && !!ctx.tab && ctx.session === ctx.tab.session && hasForkSource(ctx.tab) && !forkPending(ctx.tab),
    run: (ctx) => {
      if (!ctx.readonly && ctx.tab && ctx.session === ctx.tab.session && ctx.tab.snapshot?.items.includes(ctx.item)) void requestFork(ctx.tab, ctx.item.id)
    },
  })
  registerBuiltin('fork', ['Fork a new session from one of this session’s turns', '从本会话的某一轮分叉出新会话并查看它'], ({ tab }) => {
    const cur = tab ?? activeTab.value
    const why = cannotFork(cur)
    if (why || !cur) toast('warning', why)
    else if (forkPending(cur)) toast('info', t('A fork is already being created', '正在创建分支'))
    else if (!forkChoices(cur.snapshot?.items ?? []).length) toast('warning', t('No turn to fork from yet', '还没有可分叉的轮次'))
    else openLayer(ForkPicker, { tabId: cur.id, session: cur.session, actionKey: sessionAction(cur, 'fork')!.key })
  }, { order: 60, available: ({ tab }) => !!tab && hasForkSource(tab) && !forkPending(tab) })
}
