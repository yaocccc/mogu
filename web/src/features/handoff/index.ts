import { registerBuiltin } from '@/ext'
import { activeTab, sessionAction } from '@/stores/sessions'
import { openLayer, toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { cannotHandoff, handoffPending, hasHandoffSource } from './handoff'
import HandoffPicker from './HandoffPicker.vue'

/**
 * /handoff and the header menu entry: select another ready backend instance,
 * ask the daemon to prepare a sanitized Markdown draft (session.handoff), and
 * open it in a new independent editable draft tab without mutating the source.
 */
export function install(): void {
  registerBuiltin(
    'handoff',
    ['Prepare a handoff draft for another backend (opens a new draft tab)', '为其他后端准备交接草稿（在新草稿标签打开）'],
    ({ tab, args }) => {
      if (args.trim()) {
        toast('warning', t('/handoff takes no arguments · draft kept', '/handoff 不接受参数 · 草稿已保留'))
        return
      }
      const cur = tab ?? activeTab.value
      const why = cannotHandoff(cur)
      if (why || !cur) toast('warning', why)
      else if (handoffPending(cur)) toast('info', t('Preparing a handoff draft…', '正在准备交接草稿…'))
      else openLayer(HandoffPicker, { tabId: cur.id, session: cur.session, actionKey: sessionAction(cur, 'handoff')!.key })
    },
    { order: 65, available: ({ tab, args }) => !args.trim() && !!tab && hasHandoffSource(tab) && !handoffPending(tab) },
  )
}
