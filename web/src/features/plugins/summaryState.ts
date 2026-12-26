import { effectScope, reactive, watch } from 'vue'
import { once } from '@/lib/once'
import { registerTestReset } from '@/lib/testReset'
import { remember } from '@/lib/recent'
import { connection, onReset } from '@/stores/connection'
import * as sessionModule from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'

function initial() {
  return reactive({ pinned: false, hidden: false, folded: new Set<string>() })
}

// Only presentation survives closing a view. Never store cards or bindings here.
type Presentation = ReturnType<typeof initial>
const MAX_SESSIONS = 256
const sessions = new Map<string, Presentation>()
const drafts = new WeakMap<Tab, Presentation>()

// Transfer draft presentation when any draft tab gains its logicalId (even if
// it was switched away or closed before being viewed again), without leaking
// one detached watcher per discarded draft tab.
const installTransfer = once(() => {
  const store = Object.prototype.hasOwnProperty.call(sessionModule, 'sessions') ? sessionModule.sessions : null
  if (!store?.tabs) return
  effectScope(true).run(() => {
    watch(
      () => store.tabs.map(t => t.logicalId ? `${t.id}\0${t.logicalId}` : '').join('\n'),
      () => {
        for (const tab of store.tabs) {
          if (tab.logicalId && drafts.has(tab)) summaryState(tab)
        }
      },
      { flush: 'sync' },
    )
  })
  onReset(() => sessions.clear())
})

export function summaryState(tab: Tab | null): Presentation {
  if (!tab) return initial()
  installTransfer()
  const draft = drafts.get(tab)
  if (!tab.logicalId) {
    if (draft) return draft
    const state = initial()
    drafts.set(tab, state)
    return state
  }
  const key = JSON.stringify([connection.url, tab.logicalId])
  const state = sessions.get(key) ?? draft ?? initial()
  drafts.delete(tab)
  remember(sessions, key, state, MAX_SESSIONS)
  return state
}

registerTestReset(() => {
  sessions.clear()
})
