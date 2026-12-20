import { reactive, watch } from 'vue'
import { connection } from '@/stores/connection'
import type { Tab } from '@/stores/sessions'

function initial() {
  return reactive({ pinned: false, hidden: false, folded: new Set<string>() })
}

// Only presentation survives closing a view. Never store cards or bindings here.
type Presentation = ReturnType<typeof initial>
const sessions = new Map<string, Presentation>()
const drafts = new WeakMap<Tab, Presentation>()

export function summaryState(tab: Tab | null): Presentation {
  if (!tab) return initial()
  const draft = drafts.get(tab)
  if (!tab.logicalId) {
    if (draft) return draft
    const state = initial()
    drafts.set(tab, state)
    // First send may finish after switching away. Transfer once, even if
    // the new session is closed before it is viewed again.
    watch(() => tab.logicalId, () => summaryState(tab), { once: true, flush: 'sync' })
    return state
  }
  const key = JSON.stringify([connection.url, tab.logicalId])
  const state = sessions.get(key) ?? draft ?? initial()
  drafts.delete(tab)
  sessions.set(key, state)
  return state
}
