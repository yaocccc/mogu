import { computed, inject, reactive } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

/**
 * Fold state of Worker cards. Cards start folded; while the batch runs the
 * tool group opens it by itself and folds it a few seconds after it ends
 * (transcript feature, autofold.ts, provided under 'mogu:tool-fold'). The
 * user's own choice, kept per tab (or session) and item, always wins.
 */
interface ToolFold {
  auto(id: string): boolean
  scope: string
}
const NONE: ToolFold = { auto: () => false, scope: '' }
const choices = reactive(new Map<string, boolean>())
const LIMIT = 500

export function useWorkerFold(p: { item: Item; tab: Tab | null; session: string; readonly: boolean }) {
  const ctx = inject<ToolFold>('mogu:tool-fold', NONE)
  const key = computed(() => (ctx.scope || (p.tab?.id || p.session || (p.readonly ? 'readonly' : '')) + '|') + p.item.id)
  const open = computed(() => choices.get(key.value) ?? ctx.auto(p.item.id))
  function toggle() {
    const k = key.value
    const next = !open.value
    choices.delete(k)
    choices.set(k, next)
    if (choices.size > LIMIT) {
      const first = choices.keys().next().value
      if (first !== undefined) choices.delete(first)
    }
  }
  return { open, toggle, automatic: computed(() => !choices.has(key.value)) }
}
