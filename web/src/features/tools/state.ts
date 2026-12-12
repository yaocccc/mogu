import { computed, inject, reactive } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

/**
 * Open/closed state of tool cards. Cards start folded; only explicit
 * choices are stored, by "<tab or session>|<item id>", so a card keeps its
 * state when the transcript re-renders, its group folds or the tab changes.
 * Bounded so long sessions do not grow it forever.
 */
const open = reactive(new Map<string, boolean>())
const LIMIT = 2000

export function isOpen(id: string, fallback = false): boolean {
  const v = open.get(id)
  return v === undefined ? fallback : v
}

export function setOpen(id: string, value: boolean): void {
  open.delete(id)
  open.set(id, value)
  if (open.size > LIMIT) {
    const first = open.keys().next().value
    if (first !== undefined) open.delete(first)
  }
}

export function toggleOpen(id: string, fallback = false): void {
  setOpen(id, !isOpen(id, fallback))
}

/**
 * What the tool group provides under 'mogu:tool-fold' (transcript feature,
 * autofold.ts): whether a running edit, write or worker card is open by
 * itself, and the scope of the user's choices. Without a group (a card shown
 * alone) nothing opens by itself.
 */
interface ToolFold {
  auto(id: string): boolean
  scope: string
}
const NONE: ToolFold = { auto: () => false, scope: '' }

/**
 * useCardFold is the fold state of one card: the user's choice when there
 * is one, else whether it is open by itself.
 */
export function useCardFold(p: { item: Item; tab: Tab | null; session: string; readonly: boolean }) {
  const ctx = inject<ToolFold>('mogu:tool-fold', NONE)
  const key = computed(() => (ctx.scope || (p.tab?.id || p.session || (p.readonly ? 'readonly' : '')) + '|') + p.item.id)
  const opened = computed(() => isOpen(key.value, ctx.auto(p.item.id)))
  return {
    open: opened,
    automatic: computed(() => !open.has(key.value)),
    toggle: () => setOpen(key.value, !opened.value),
  }
}
