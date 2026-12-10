import { registerCommand, registerMessageAction, registerRegion } from '@/ext'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { dismissToast, setShowThinking, toast, ui } from '@/stores/ui'
import TranscriptView from './TranscriptView.vue'
import WorkingLine from './WorkingLine.vue'

/**
 * The conversation view (region "transcript"), the run state right above
 * the composer (it does not scroll with the messages), the Copy action and
 * /thoughts (show or hide the model's thinking).
 */

/** parseThoughts reads the argument of /thoughts: true shows, false hides, null is not understood. */
export function parseThoughts(arg: string): boolean | null {
  const a = arg.trim().toLowerCase()
  if (['on', 'show', 'yes', 'true', '1', '显示', '开'].includes(a)) return true
  if (['off', 'hide', 'no', 'false', '0', '隐藏', '关'].includes(a)) return false
  return null
}

let lastToast = ''

/** runThoughts toggles without an argument; returns false for an unknown one. */
export function runThoughts(args: string): boolean {
  const want = args.trim() ? parseThoughts(args) : !ui.showThinking
  if (want === null) {
    toast('warning', t('Use /thoughts on or /thoughts off', '用法：/thoughts on 或 /thoughts off'))
    return false
  }
  setShowThinking(want)
  // One notice at a time: toggling again replaces it.
  if (lastToast) dismissToast(lastToast)
  lastToast = toast('info', want ? t('Thinking shown', '已显示思考过程') : t('Thinking hidden', '已隐藏思考过程'), { ms: 2000 })
  return true
}
export function install(): void {
  registerRegion('transcript', TranscriptView)
  registerRegion('composer.above', WorkingLine, { order: 200 })
  registerCommand({
    name: 'thoughts',
    args: '[on|off]',
    description: () =>
      t("Show or hide the model's thinking in conversations (not its thinking level: that is /thinking)", '显示或隐藏对话中模型的思考过程（不是思考档位，档位用 /thinking）'),
    run: (ctx) => void runThoughts(ctx.args),
    order: 35,
  })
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
