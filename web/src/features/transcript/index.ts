import { registerMessageAction, registerRegion } from '@/ext'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { toast } from '@/stores/ui'
import TranscriptView from './TranscriptView.vue'
import WorkingLine from './WorkingLine.vue'

/**
 * The conversation view (region "transcript"), the run state right above
 * the composer (it does not scroll with the messages) and the Copy action.
 */
export function install(): void {
  registerRegion('transcript', TranscriptView)
  registerRegion('composer.above', WorkingLine, { order: 200 })
  registerMessageAction('*', {
    id: 'copy',
    label: () => t('Copy', '复制'),
    icon: 'copy',
    order: 100,
    when: (ctx) => (ctx.item.role === 'user' || ctx.item.role === 'assistant') && !!ctx.item.text,
    run: async (ctx) => {
      const ok = await copyText(ctx.item.text ?? '')
      toast(ok ? 'success' : 'error', ok ? t('Copied', '已复制') : t('Copy failed', '复制失败'), { ms: 1500 })
    },
  })
}
