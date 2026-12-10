import { reactive } from 'vue'

/**
 * Explicit fold choices of transcript blocks (thinking, tool groups,
 * summaries), by key. Kept outside components so a choice survives
 * re-renders and tab switches; blocks without a choice use their default.
 */
const folds = reactive(new Map<string, boolean>())
const LIMIT = 2000

export function isExpanded(key: string, fallback: boolean): boolean {
  const v = folds.get(key)
  return v === undefined ? fallback : v
}

export function setExpanded(key: string, value: boolean): void {
  folds.delete(key)
  folds.set(key, value)
  if (folds.size > LIMIT) {
    const first = folds.keys().next().value
    if (first !== undefined) folds.delete(first)
  }
}

/** clearExpanded forgets a choice, so the block follows its default again. */
export function clearExpanded(key: string): void {
  folds.delete(key)
}
