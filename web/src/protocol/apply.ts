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
 * internal/proto/apply.go: every check runs before anything changes, so a
 * rejected patch leaves the snapshot as it was. It never mutates its input:
 * the result is a new snapshot with a new items array, and only the items a
 * patch touches are new objects (unchanged items keep their identity, which
 * renderers may use for caching).
 */
export function applyPatch(s: Snapshot, p: Patch): Applied | ResyncNeeded {
  if (p.revision !== s.revision + 1) {
    return { ok: false, reason: `revision ${p.revision} after ${s.revision}` }
  }
  const items = s.items ?? []
  let size = items.length
  const replaced = p.items ? (p.items.items ?? []) : null
  if (p.items) {
    const start = p.items.start
    if (!Number.isInteger(start) || start < 0 || start > size) {
      return { ok: false, reason: `items start ${start} of ${size}` }
    }
    size = start + replaced!.length
  }
  for (const d of p.deltas ?? []) {
    if (!Number.isInteger(d.index) || d.index < 0 || d.index >= size) {
      return { ok: false, reason: `delta index ${d.index} of ${size}` }
    }
    const id = p.items && d.index >= p.items.start ? replaced![d.index - p.items.start].id : items[d.index].id
    if (id !== d.id) {
      return { ok: false, reason: `delta for item ${JSON.stringify(d.id)} found ${JSON.stringify(id)}` }
    }
  }
  let next: Item[] = p.items ? items.slice(0, p.items.start).concat(replaced!) : items.slice()
  for (const d of p.deltas ?? []) {
    if (!d.text && !d.thinking) continue
    const old = next[d.index]
    const item: Item = { ...old }
    if (d.text) item.text = (old.text ?? '') + d.text
    if (d.thinking) item.thinking = (old.thinking ?? '') + d.thinking
    next[d.index] = item
  }
  return {
    ok: true,
    snapshot: { revision: p.revision, meta: p.meta ?? s.meta, items: next },
  }
}

/** normalizeSnapshot fills arrays the daemon may send as null. */
export function normalizeSnapshot(s: Snapshot): Snapshot {
  return { revision: s.revision ?? 0, meta: s.meta, items: s.items ?? [] }
}
