import { registerCommand, registerMessageAction } from '@/ext'
import { activeTab, tabMeta } from '@/stores/sessions'
import { openLayer, toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { cannotFork, forkChoices, forking, requestFork } from './fork'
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
    // Saved sessions only; not in read-only recordings or while forking.
    when: (ctx) => !ctx.readonly && !!ctx.tab && !!ctx.session && !!(ctx.tab.file || tabMeta(ctx.tab)?.file) && !forking[ctx.tab.id],
    run: (ctx) => {
      if (ctx.tab) void requestFork(ctx.tab, ctx.item.id)
    },
  })
  registerCommand({
    name: 'fork',
    description: () => t('Fork a new session from one of this session’s turns', '从本会话的某一轮分叉出新会话并查看它'),
    order: 60,
    run: ({ tab }) => {
      const cur = tab ?? activeTab.value
      const why = cannotFork(cur)
      if (why || !cur) {
        toast('warning', why)
        return
      }
      if (forking[cur.id]) {
        toast('info', t('A fork is already being created', '正在创建分支'))
        return
      }
      if (!forkChoices(cur.snapshot?.items ?? []).length) {
        toast('warning', t('No turn to fork from yet', '还没有可分叉的轮次'))
        return
      }
      openLayer(ForkPicker, { tabId: cur.id, session: cur.session })
    },
  })
}
