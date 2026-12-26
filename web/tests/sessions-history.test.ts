import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { flush, items, snapshot } from './helpers'
import { historyTab, setup } from './sessions-helpers'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('session history and patches', () => {
  it('subscribes to a bounded window, loads one adjacent page on request, and resubscribes on reset', async () => {
    const { store, sock, reply, pending } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const sub = await reply(Methods.SessionSubscribe, { ...snapshot('h', 2, items('c')), itemBase: 2 })
    expect(sub.params).toEqual({ session: 'h', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true })
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    const page = loadOlder(tab)
    expect(await loadOlder(tab)).toBe(false)
    expect((await reply(Methods.SessionHistory, { revision: 2, itemBase: 1, items: items('b') })).params).toEqual({ session: 'h', before: 2, revision: 2, maxBytes: 262144 })
    expect(await page).toBe(true)
    expect(tab.snapshot?.items.map(i => i.id)).toEqual(['b', 'c'])
    sock().event('session.patch', { session: 'h', revision: 3, deltas: [{ index: 2, id: 'c', text: '!' }] })
    expect(tab.snapshot?.items[1].text).toBe('c!')
    sock().event('session.patch', { session: 'h', revision: 4, windowReset: true })
    expect(pending(Methods.SessionSubscribe)?.params).toEqual({ session: 'h', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true })
    // The entire transcript fits in this window, so itemBase is omitted.
    await reply(Methods.SessionSubscribe, snapshot('h', 4, items('a', 'b', 'c')))
    expect(await loadOlder(tab)).toBe(false)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
  })

  it('prefetches a larger contiguous history page and keeps absolute patch indices', async () => {
    const { reply, pending, sock, historyViewport, tab } = await historyTab(items('tail'), 300, 3)
    historyViewport(tab, [], true)
    await vi.advanceTimersByTimeAsync(350)
    expect(pending(Methods.SessionHistory)?.params).toEqual({ session: 'h', before: 300, revision: 3, maxBytes: 262144 })
    const older = items(...Array.from({length: 256}, (_, i) => String(i + 44)))
    await reply(Methods.SessionHistory, { revision: 3, itemBase: 44, items: older })
    expect(tab.snapshot?.items.map(i => i.id)).toEqual([...older.map(i => i.id), 'tail'])
    sock().event('session.patch', { session: 'h', revision: 4, deltas: [{ index: 300, id: 'tail', text: '!' }] })
    await flush()
    expect(tab.snapshot?.items[256].text).toBe('tail!')
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
  })

  it('loads earlier history at the top during continuous patches without starting nearby chunks', async () => {
    const stub = { id: 'stub', role: 'user', deferredBytes: 100 }
    const { reply, pending, sock, historyViewport, tab } = await historyTab([stub, ...items('tail')], 2)
    const patch = () => sock().event('session.patch', {
      session: 'h', revision: tab.snapshot!.revision + 1, deltas: [{ index: 3, id: 'tail', text: '!' }],
    })
    const waitForPage = async () => {
      historyViewport(tab, [2], true)
      for (let i = 0; i < 25 && !pending(Methods.SessionHistory); i++) {
        patch()
        await vi.advanceTimersByTimeAsync(40)
        historyViewport(tab, [2], true)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 2, revision })
      expect(pending(Methods.SessionItemChunk)).toBeUndefined()
      return revision
    }
    const stale = await waitForPage()
    patch()
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock().methods().filter(m => m === Methods.SessionHistory)).toHaveLength(1)
    await reply(Methods.SessionHistory, { revision: stale, itemBase: 1, items: items('stale') })
    expect(tab.snapshot!.itemBase).toBe(2)
    const revision = await waitForPage()
    await reply(Methods.SessionHistory, { revision, itemBase: 1, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'stub', 'tail'])
    expect(tab.snapshot!.items[2].text).toBe('tail' + '!'.repeat(revision - 1))
  })

  it('pauses stale page probes without exhausting retries and resumes when patches stop', async () => {
    const { reply, pending, historyViewport, historyFailed, tab, patch } = await historyTab()
    historyViewport(tab, [], true)
    for (let i = 0; i < 4; i++) {
      for (let j = 0; j < 7; j++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
      patch()
      await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('stale') })
      expect(tab.snapshot!.itemBase).toBe(1)
      expect(historyFailed(tab)).toBe(false)
    }
    for (let i = 0; i < 10; i++) {
      patch()
      await vi.advanceTimersByTimeAsync(100)
    }
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(350)
    const revision = tab.snapshot!.revision
    expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
    await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'tail'])
  })

  it('bounds quiet page reads overtaken by patches every 500 ms', async () => {
    const { reply, pending, sock, historyViewport, historyFailed, tab } = await historyTab()
    historyViewport(tab, [], true)
    for (let revision = 1; revision <= 20; revision++) {
      await vi.advanceTimersByTimeAsync(500)
      sock().event('session.patch', { session: 'h', revision: revision + 1 })
      if (pending(Methods.SessionHistory)) {
        await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('stale') })
      }
      historyViewport(tab, [], true)
    }
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock().methods().filter(m => m === Methods.SessionHistory)).toHaveLength(4)
    expect(historyFailed(tab)).toBe(true)
    expect(tab.snapshot!.itemBase).toBe(1)
  })

  it('counts late probe conflicts across patches but not across tab switches', async () => {
    const { store, pending, fail, historyViewport, historyFailed, tab, patch } = await historyTab()
    for (let i = 0; i <= 4; i++) {
      historyViewport(tab, [], true)
      for (let j = 0; j < 7; j++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      expect(pending(Methods.SessionHistory)).toBeDefined()
      if (i === 0) {
        store.newDraft()
        store.activate(tab.id)
      } else patch()
      await fail(Methods.SessionHistory, 'conflict')
      expect(historyFailed(tab)).toBe(i === 4)
    }
  })

  it('renews exhausted page probes when a patch overtakes an explicit retry', async () => {
    const { reply, pending, fail, historyViewport, historyFailed, loadOlder, tab, patch } = await historyTab()
    historyViewport(tab, [], true)
    const waitForProbe = async () => {
      for (let i = 0; i < 7; i++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
      return revision
    }
    for (let i = 0; i < 4; i++) {
      await waitForProbe()
      await fail(Methods.SessionHistory, 'conflict')
    }
    expect(historyFailed(tab)).toBe(true)
    const stale = tab.snapshot!.revision
    const retry = loadOlder(tab)
    patch()
    await reply(Methods.SessionHistory, { revision: stale, itemBase: 0, items: items('stale') })
    expect(await retry).toBe(false)
    expect(historyFailed(tab)).toBe(false)
    const revision = await waitForProbe()
    await vi.advanceTimersByTimeAsync(10)
    await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'tail'])
  })

  it('bounds history conflicts and waits for an explicit retry after failure', async () => {
    const { reply, pending, fail, historyViewport, historyFailed, loadOlder, tab } = await historyTab()
    historyViewport(tab, [], true)
    for (let i = 0; i < 4; i++) {
      await vi.advanceTimersByTimeAsync(350)
      await fail(Methods.SessionHistory, 'conflict')
    }
    expect(historyFailed(tab)).toBe(true)
    historyViewport(tab, [], true)
    await vi.advanceTimersByTimeAsync(2000)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    const retry = loadOlder(tab)
    await reply(Methods.SessionHistory, { revision: 1, itemBase: 0, items: items('older') })
    expect(await retry).toBe(true)
  })

  it('discards stale or noncontiguous pages without losing the loaded window', async () => {
    const { store, sock, reply } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, items('b')), itemBase: 2 })
    for (const mode of ['changed', 'left', 'gap']) {
      const rev = tab.snapshot!.revision
      const waiting = loadOlder(tab)
      if (mode === 'changed') sock().event('session.patch', { session: 'h', revision: rev + 1 })
      if (mode === 'left') { store.newDraft(); store.activate(tab.id) }
      await reply(Methods.SessionHistory, { revision: rev, itemBase: mode === 'gap' ? 0 : 1, items: items('a') })
      expect(await waiting).toBe(false)
      expect(tab.snapshot!.items.map(i => i.id)).toEqual(['b'])
    }
  })

  it('discards stale tool reads, decodes through done, and only caches a matching immutable prefix', async () => {
    const { store, sock, reply, pending } = await setup()
    const { loadToolDetails, toolContent } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const base = { id: 'r', role: 'tool', toolName: 'read', hasResult: true }
    const stub = { ...base, toolSummary: true, toolHint: 'file.txt' }
    const full = { ...base, arguments: { path: 'file.txt' }, text: '很大', images: [{ mimeType: 'image/png', data: 'YWJj' }] }
    const bytes = new TextEncoder().encode(JSON.stringify(full))
    const split = bytes.findIndex(b => b > 127) + 1
    const chunk = (revision: number, start: number, next: number) => ({
      revision, next, done: next === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(start, next))),
    })
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, [stub]), itemBase: 33 })
    const first = tab.snapshot!.items[0]
    const stale = loadToolDetails(tab, first)
    await reply(Methods.SessionItemChunk, chunk(1, 0, split))
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 33, items: [stub] } })
    await reply(Methods.SessionItemChunk, chunk(1, split, bytes.length))
    expect(await stale).toBe('failed')
    const second = tab.snapshot!.items[0]
    expect(toolContent(second)).toEqual(stub)
    const fresh = loadToolDetails(tab, second)
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 2, index: 33, offset: 0 })
    await reply(Methods.SessionItemChunk, chunk(2, 0, split))
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 2, index: 33, offset: split })
    await reply(Methods.SessionItemChunk, chunk(2, split, bytes.length))
    expect(await fresh).toBe('loaded')
    sock().event('session.patch', { session: 'h', revision: 3, items: { start: 34, items: items('tail') } })
    expect(toolContent(tab.snapshot!.items[0])).toEqual(full)
    sock().event('session.patch', { session: 'h', revision: 4, windowReset: true })
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 4, [stub]), itemBase: 33 })
    expect(toolContent(tab.snapshot!.items[0])).toEqual(stub)
  })

  it('reads an older deferred item on demand in ordered byte chunks (split UTF-8)', async () => {
    const { store, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const item = { id: 'a', role: 'assistant', text: '很大' }
    const bytes = new TextEncoder().encode(JSON.stringify(item))
    const stub = { id: item.id, role: item.role, deferredBytes: bytes.length }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 5, [stub, ...items('tail')]), itemBase: 9 })
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    const split = bytes.findIndex(b => b > 127) + 1
    const loading = loadDeferred(tab, 9)
    let offset = 0
    for (const end of [split, bytes.length]) {
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', index: 9, revision: 5, offset })
      await reply(Methods.SessionItemChunk, { revision: 5, next: end, done: end === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(offset, end))) })
      offset = end
    }
    expect(await loading).toBe(true)
    expect(tab.snapshot!.items).toEqual([item, ...items('tail')])
  })

  it.each(['automatic tail', 'manual older'])('restarts %s after a quiet revision, never mixing chunk bytes', async mode => {
    const { store, sock, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const item = { id: 'large', role: 'assistant', text: 'new'.repeat(35000) }
    const bytes = new TextEncoder().encode(JSON.stringify(item))
    const stub = { id: item.id, role: item.role, deferredBytes: bytes.length }
    const tail = mode === 'manual older' ? items('tail') : []
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 5, [stub, ...tail]), itemBase: 207 })
    if (tail.length) void loadDeferred(tab, 207)
    else {
      const { historyViewport } = await import('@/stores/sessionHistory')
      historyViewport(tab, [207], false)
      await vi.advanceTimersByTimeAsync(350)
    }
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 5, index: 207, offset: 0 })
    await reply(Methods.SessionItemChunk, { revision: 5, next: 32768, done: false, data: btoa('x'.repeat(32768)) })
    sock().event('session.patch', { session: 'h', revision: 6 })
    await reply(Methods.SessionItemChunk, { revision: 5, next: 65536, done: false, data: btoa('x'.repeat(32768)) })
    await vi.advanceTimersByTimeAsync(300)
    sock().event('session.patch', { session: 'h', revision: 7 })
    await vi.advanceTimersByTimeAsync(300)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(50)
    for (let offset = 0; offset < bytes.length; offset += 32768) {
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 7, index: 207, offset })
      const end = Math.min(offset + 32768, bytes.length)
      await reply(Methods.SessionItemChunk, { revision: 7, next: end, done: end === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(offset, end))) })
    }
    sock().event('session.patch', { session: 'h', revision: 8, items: { start: 208 + tail.length, items: items('next') } })
    expect(tab.snapshot!.items).toEqual([item, ...tail, ...items('next')])
  })

  it.each(['older', 'over limit', 'switch', 'close', 'disconnect', 'reset', 'replacement'])('does not auto-fetch a %s placeholder', async mode => {
    const { store, connection, sock, reply, pending } = await setup()
    const { historyViewport } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const stub = { id: 'big', role: 'assistant', deferredBytes: mode === 'over limit' ? 5 << 20 : 90000 }
    await reply(Methods.SessionSubscribe, snapshot('h', 1, mode === 'older' ? [stub, ...items('tail')] : [stub]))
    if (mode !== 'older' && mode !== 'over limit') historyViewport(tab, [0], false)
    if (mode === 'switch') store.newDraft()
    if (mode === 'disconnect') connection.disconnect()
    if (mode === 'close') store.closeSession(tab.id)
    if (mode === 'reset') sock().event('session.patch', { session: 'h', revision: 2, windowReset: true })
    if (mode === 'replacement') sock().event('session.patch', { session: 'h', revision: 2, items: { start: 0, items: items('other') } })
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    if (mode === 'over limit') {
      historyViewport(tab, [0], false)
      await vi.advanceTimersByTimeAsync(350)
      expect(pending(Methods.SessionItemChunk)).toBeTruthy()
      connection.disconnect()
    }
  })

  it('caps interrupted downloads but lets the reader explicitly try again', async () => {
    const { store, sock, reply, pending, connection } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [{ id: 'big', role: 'user', deferredBytes: 100000 }]))
    const { historyViewport, historyFailed } = await import('@/stores/sessionHistory')
    historyViewport(tab, [0], false)
    for (let revision = 1; revision <= 4; revision++) {
      await vi.advanceTimersByTimeAsync(350)
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', index: 0, revision, offset: 0 })
      sock().event('session.patch', { session: 'h', revision: revision + 1 })
      await reply(Methods.SessionItemChunk, { revision, data: 'YQ==', next: 1, done: false })
    }
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    expect(historyFailed(tab, 0)).toBe(true)
    void loadDeferred(tab, 0)
    expect(pending(Methods.SessionItemChunk)).toBeTruthy()
    connection.disconnect()
  })

  it('stops an item download on disconnect or a wrong chunk offset, preserving the placeholder', async () => {
    const { store, connection, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const stub = { id: 'a', role: 'user', deferredBytes: 8 }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [stub]))
    const broken = loadDeferred(tab, 0)
    await reply(Methods.SessionItemChunk, { revision: 1, data: 'YQ==', next: 2, done: false })
    expect(await broken).toBe(false)
    const waiting = loadDeferred(tab, 0)
    expect(pending(Methods.SessionItemChunk)).toBeTruthy()
    connection.disconnect()
    expect(await waiting).toBe(false)
    expect(tab.snapshot!.items).toEqual([stub])
  })

  it('buffers patches that arrive while subscribing and applies the newer ones', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h2' })!
    expect(tab.phase).toBe('subscribing')
    sock().event('session.patch', { session: 'h2', revision: 5, deltas: [] }) // older: dropped
    sock().event('session.patch', { session: 'h2', revision: 6, items: { start: 1, items: items('b2') } })
    expect(store._bufferedPatches(tab.id).length).toBe(2)
    await reply(Methods.SessionSubscribe, snapshot('h2', 5, items('a', 'b')))
    const t = store.getTab(tab.id)!
    expect(t.phase).toBe('ready')
    expect(t.snapshot!.revision).toBe(6)
    expect(t.snapshot!.items.map((i) => i.id)).toEqual(['a', 'b2'])
  })

  it('applies patches in order and resubscribes on a gap', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h3' })!
    await reply(Methods.SessionSubscribe, snapshot('h3', 1, items('a')))
    sock().event('session.patch', { session: 'h3', revision: 2, deltas: [{ index: 0, id: 'a', text: '+' }] })
    expect(store.getTab(tab.id)!.snapshot!.items[0].text).toBe('a+')
    const before = sock().methods().filter((m) => m === Methods.SessionSubscribe).length
    sock().event('session.patch', { session: 'h3', revision: 4 })
    await flush()
    expect(sock().methods().filter((m) => m === Methods.SessionSubscribe).length).toBe(before + 1)
    expect(store.getTab(tab.id)!.snapshot!.revision).toBe(2) // unchanged until the new snapshot
  })

})
