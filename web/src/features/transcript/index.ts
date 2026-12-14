import { registerMessageAction, registerRegion } from '@/ext'
import { t } from '@/lib/i18n'
import { copy } from '@/stores/ui'
import TranscriptView from './TranscriptView.vue'
import WorkingLine from './WorkingLine.vue'

/**
 * The conversation view (region "transcript"), the run state right above
 * the composer (it does not scroll with the messages) and the Copy action.
 * Showing the model's thinking is a setting (Settings → Appearance).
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
    run: (ctx) => copy(ctx.item.text ?? ''),
  })
}
