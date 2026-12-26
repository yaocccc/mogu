import type { MessageAction, MessageActionContext } from '@/ext'
import { t } from '@/lib/i18n'
import { copy } from '@/stores/ui'
import { forkPending, hasForkSource, requestFork } from '@/features/fork/fork'

const FORK_ACTION: MessageAction = {
  id: 'fork',
  label: () => t('Fork from here', '从此轮 fork'),
  icon: 'fork',
  when: (ctx) =>
    ctx.item.role === 'user' &&
    !ctx.readonly &&
    !!ctx.tab &&
    ctx.session === ctx.tab.session &&
    hasForkSource(ctx.tab) &&
    !forkPending(ctx.tab),
  run: (ctx) => {
    if (!ctx.readonly && ctx.tab && ctx.session === ctx.tab.session && ctx.tab.snapshot?.items.includes(ctx.item)) {
      void requestFork(ctx.tab, ctx.item.id)
    }
  },
}

const COPY_ACTION: MessageAction = {
  id: 'copy',
  label: () => t('Copy', '复制'),
  icon: 'copy',
  when: (ctx) => (ctx.item.role === 'user' || ctx.item.role === 'assistant') && !!ctx.item.text,
  run: (ctx) => copy(ctx.item.text ?? ''),
}

const ACTIONS: readonly MessageAction[] = [FORK_ACTION, COPY_ACTION]

/** messageActions lists the hover actions that apply to ctx, in order. */
export function messageActions(ctx: MessageActionContext): MessageAction[] {
  return ACTIONS.filter((a) => !a.when || a.when(ctx))
}
