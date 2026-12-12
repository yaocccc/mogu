import { remember } from '@/lib/recent'

// Answers held by dialog and slot while the user visits another tab.
const states = new Map<string, Map<string, unknown>>()

/** dialogDraft returns the state kept in slot of key, creating it with init. */
export function dialogDraft<T>(key: string, slot: string, init: () => T): T {
  const slots = remember(states, key, states.get(key) ?? new Map<string, unknown>(), 64)
  if (!slots.has(slot)) slots.set(slot, init())
  return slots.get(slot) as T
}

/** dropDialogDraft forgets the state of one dialog. */
export function dropDialogDraft(key: string): void {
  states.delete(key)
}

/**
 * pruneDialogDrafts forgets the dialogs of session that are no longer
 * listed (answered, cancelled or expired on the daemon).
 */
export function pruneDialogDrafts(session: string, listed: Iterable<string>): void {
  const prefix = session + '\u0000'
  const keep = new Set(listed)
  for (const key of [...states.keys()]) {
    if (key.startsWith(prefix) && !keep.has(key.slice(prefix.length))) states.delete(key)
  }
}

/** hasDialogDraft reports whether anything is kept for key (tests). */
export function hasDialogDraft(key: string): boolean {
  return states.has(key)
}

/**
 * Cards shown at least once. A card scrolls itself into view (and may take
 * the focus) only the first time, never when its tab is shown again.
 */
const seen = new Set<string>()

/** firstShow reports whether key is shown for the first time, and marks it. */
export function firstShow(key: string): boolean {
  if (seen.has(key)) return false
  seen.add(key)
  if (seen.size > 256) seen.delete(seen.values().next().value as string)
  return true
}

/** resetDialogDrafts forgets everything (tests). */
export function resetDialogDrafts(): void {
  states.clear()
  seen.clear()
}
