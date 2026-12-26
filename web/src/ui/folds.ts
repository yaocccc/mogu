import { computed, inject, reactive } from 'vue'
import type { ToolCardProps, TranscriptAfterProps } from '@/ext'
import { remember } from '@/lib/recent'
import { registerTestReset } from '@/lib/testReset'

/** Explicit choices survive re-renders and tab switches. Each feature has its own budget. */
export function foldChoices(limit: number) {
  const choices = reactive(new Map<string, boolean>())
  registerTestReset(() => choices.clear())
  function set(id: string, value: boolean) {
    remember(choices, id, value, limit)
  }
  return {
    set,
    get: (id: string, fallback: boolean) => choices.get(id) ?? fallback,
    clear: (id: string) => { choices.delete(id) },
    has: (id: string) => choices.has(id),
  }
}

export const TOOL_FOLD_KEY = 'mogu:tool-fold'
export interface ToolFold {
  auto(id: string): boolean
  scope: string
  rowId?: string
}

export const foldScope = (p: TranscriptAfterProps) =>
  (p.tab?.id || p.session || (p.readonly ? 'readonly' : '')) + '|'

/** A card follows its group's auto-open state until the user makes a choice. */
export function cardFold(choices: ReturnType<typeof foldChoices>, fallback?: (p: ToolCardProps) => boolean) {
  return (p: ToolCardProps) => {
    const ctx = inject<ToolFold | null>(TOOL_FOLD_KEY, null)
    const id = computed(() => ctx?.rowId ?? p.item.id)
    const key = computed(() => (ctx?.scope || foldScope(p)) + id.value)
    const automatic = computed(() => !choices.has(key.value))
    const open = computed(() => choices.get(key.value, automatic.value && (ctx ? ctx.auto(id.value) : !!fallback?.(p))))
    return { open, automatic, toggle: () => choices.set(key.value, !open.value) }
  }
}
