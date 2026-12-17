import { registerRegion } from '@/ext'
import { Events } from '@/protocol/types'
import type { Notify } from '@/protocol/types'
import { onEvent } from '@/stores/connection'
import { activeTab, tabBySession, tabTitle } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { language } from '@/lib/i18n'
import BelowWidgets from './BelowWidgets.vue'
import ExtensionStrip from './ExtensionStrip.vue'
import Toasts from './Toasts.vue'
import { cleanText } from '@/lib/format'
import { localizedNotice, noticeLevel } from './notice'

/** showNotice turns a session.notify event into a toast in the client's language. */
export function showNotice(v: Notify | null | undefined): void {
  if (!v) return
  const text = cleanText(localizedNotice(v, language.value))
  if (!text) return
  const tab = tabBySession(v.session)
  // Name the session when the notice is not about the one you are looking at.
  const title = tab && tab.id !== activeTab.value?.id ? tabTitle(tab) : undefined
  toast(noticeLevel(v.level), text, { title })
}

/** Toasts, session.notify, extension statuses and widgets. */
export function install(): void {
  registerRegion('toasts', Toasts)
  registerRegion('composer.above', ExtensionStrip, { order: 60 })
  registerRegion('composer.footer', BelowWidgets, { order: 300 })
  onEvent(Events.SessionNotify, (v) => showNotice(v as Notify))
}
