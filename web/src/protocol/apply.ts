import type { Item, Patch, Snapshot } from './types'

/** Why a patch could not be applied; the client must subscribe again. */
export interface ResyncNeeded {
  ok: false
  reason: string
}

export interface Applied {
  ok: true
  snapshot: Snapshot
}

/**
 * applyPatch advances a snapshot by one patch, following
 * internal/proto/apply.go. A rejected patch discards the private copy and
 * leaves its input untouched. The result has a new array, and only the items a
 * patch touches are new objects (unchanged items keep their identity, which
 * renderers may use for caching).
 */
export function applyPatch(s: Snapshot, p: Patch): Applied | ResyncNeeded {
  const invalid = (reason: string): ResyncNeeded => ({ ok: false, reason })
  if (p.windowReset) return invalid('new transcript window required')
  const base = s.itemBase ?? 0
  if (!Number.isSafeInteger(base) || base < 0) return invalid('invalid snapshot base')
  if (p.revision !== s.revision + 1) return invalid(`revision ${p.revision} after ${s.revision}`)
  const previous = s.items ?? []
  let items: Item[]
  if (p.items) {
    const { start } = p.items
    const end = base + previous.length
    if (!Number.isInteger(start) || start < 0 || start > end) return invalid(`items start ${start} of ${end}`)
    const replacement = p.items.items ?? []
    if (start + replacement.length < base) return invalid('patch truncates before the loaded window')
    // Copy only the loaded suffix when the replacement covers the window.
    items = start <= base ? replacement.slice(base - start) : previous.slice(0, start - base).concat(replacement)
  } else items = previous.slice()
  const size = base + items.length
  for (const d of p.deltas ?? []) {
    if (!Number.isInteger(d.index) || d.index < 0 || d.index >= size) return invalid(`delta index ${d.index} of ${size}`)
    if (d.index < base) continue
    const i = d.index - base
    const old = items[i]
    if (old.deferredBytes || old.toolSummary || old.id !== d.id) return invalid(`delta for item ${JSON.stringify(d.id)} does not match`)
    if (!d.text && !d.thinking) continue
    const item = { ...old }
    if (d.text) item.text = (old.text ?? '') + d.text
    if (d.thinking) item.thinking = (old.thinking ?? '') + d.thinking
    items[i] = item
  }
  return { ok: true, snapshot: { ...s, revision: p.revision, meta: p.meta ?? s.meta, items } }
}

/** normalizeSnapshot fills arrays the daemon may send as null. */
export function normalizeSnapshot(s: Snapshot): Snapshot {
  return { ...s, revision: s.revision ?? 0, meta: s.meta, items: s.items ?? [] }
}
