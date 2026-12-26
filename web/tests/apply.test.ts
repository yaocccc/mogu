// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { applyPatch } from '@/protocol/apply'
import type { Patch, Snapshot } from '@/protocol/types'
import { items, meta } from './helpers'

// Ported from internal/proto/apply_test.go.
describe('applyPatch', () => {
  it('replaces the tail, then appends deltas, without touching the old copy', () => {
    const s: Snapshot = { revision: 4, meta: meta('s'), items: items('a', 'b', 'c') }
    const earlier = s.items
    const r = applyPatch(s, {
      session: 's',
      revision: 5,
      meta: meta('s', { busy: true }),
      items: { start: 1, items: items('x', 'y', 'z') },
      deltas: [
        { index: 0, id: 'a', text: '+' },
        { index: 3, id: 'z', thinking: 't' },
      ],
    })
    expect(r.ok).toBe(true)
    if (!r.ok) return
    expect(r.snapshot.revision).toBe(5)
    expect(r.snapshot.meta.busy).toBe(true)
    expect(r.snapshot.items.map((i) => i.id)).toEqual(['a', 'x', 'y', 'z'])
    expect(r.snapshot.items[0].text).toBe('a+')
    expect(r.snapshot.items[3].thinking).toBe('t')
    expect(earlier[1].id).toBe('b')
    expect(earlier[0].text).toBe('a')
    expect(s.revision).toBe(4)
  })

  it('keeps the identity of untouched items', () => {
    const s: Snapshot = { revision: 1, meta: meta('s'), items: items('a', 'b') }
    const r = applyPatch(s, { session: 's', revision: 2, deltas: [{ index: 1, id: 'b', text: '!' }] })
    expect(r.ok && r.snapshot.items[0]).toBe(s.items[0])
    expect(r.ok && r.snapshot.items[1]).not.toBe(s.items[1])
    expect(r.ok && r.snapshot.meta).toBe(s.meta)
  })

  it('reuses the loaded window when only metadata or earlier items change', () => {
    const s: Snapshot = { revision: 1, itemBase: 3, meta: meta('s'), items: items('a') }
    const updated = meta('s', { busy: true })
    const r = applyPatch(s, { session: 's', revision: 2, meta: updated })
    expect(r.ok && r.snapshot.items).toBe(s.items)
    expect(r.ok && r.snapshot.meta).toBe(updated)
    const hidden = applyPatch(s, { session: 's', revision: 2, deltas: [{ index: 2, id: 'old', text: '+' }] })
    expect(hidden.ok && hidden.snapshot.items).toBe(s.items)
  })

  it('slices a crossing absolute tail and ignores only deltas before the loaded base', () => {
    const s: Snapshot = { revision: 1, itemBase: 4, meta: meta('s'), items: items('b', 'c') }
    const r = applyPatch(s, { session: 's', revision: 2, items: { start: 3, items: items('hidden', 'new') }, deltas: [{ index: 3, id: 'hidden', text: '?' }, { index: 4, id: 'new', text: '!' }] })
    expect(r.ok && r.snapshot.itemBase).toBe(4)
    expect(r.ok && r.snapshot.items.map(i => i.text)).toEqual(['new!'])
    expect(applyPatch(s, { session: 's', revision: 2, items: { start: 2, items: [] } }).ok).toBe(false)
    expect(applyPatch({ ...s, items: [{ ...s.items[0], toolSummary: true }] }, { session: 's', revision: 2, deltas: [{ index: 4, id: 'b', text: '!' }] }).ok).toBe(false)
    expect(applyPatch({ ...s, items: [{ ...s.items[0], deferredBytes: 100000 }] }, { session: 's', revision: 2, deltas: [{ index: 4, id: 'b', text: '!' }] }).ok).toBe(false)
  })

  it('truncates', () => {
    const s: Snapshot = { revision: 0, meta: meta('s'), items: items('a', 'b') }
    const r = applyPatch(s, { session: 's', revision: 1, items: { start: 0, items: null } })
    expect(r.ok && r.snapshot.items).toEqual([])
  })

  const rejects: Record<string, Patch> = {
    gap: { session: 's', revision: 3 },
    stale: { session: 's', revision: 1 },
    start: { session: 's', revision: 2, items: { start: 3, items: [] } },
    index: { session: 's', revision: 2, deltas: [{ index: 2, id: 'c' }] },
    'wrong id': { session: 's', revision: 2, deltas: [{ index: 1, id: 'a', text: '!' }] },
    'late mismatch': { session: 's', revision: 2, deltas: [{ index: 0, id: 'a', text: '!' }, { index: 1, id: 'a' }] },
    truncated: { session: 's', revision: 2, items: { start: 1, items: [] }, deltas: [{ index: 1, id: 'b' }] },
  }
  for (const [name, p] of Object.entries(rejects)) {
    it('rejects without mutation: ' + name, () => {
      const s: Snapshot = { revision: 1, meta: meta('s'), items: items('a', 'b') }
      const before = JSON.stringify(s)
      const r = applyPatch(s, p)
      expect(r.ok).toBe(false)
      expect(JSON.stringify(s)).toBe(before)
    })
  }
})
