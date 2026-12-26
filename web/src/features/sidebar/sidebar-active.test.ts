import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { storageKey } from '@/lib/storage'
import { Methods } from '@/protocol/types'
import type { SessionInfo } from '@/protocol/types'
import { bootTestPage, flush } from '../../../tests/helpers'
import { live, sum } from '../../../tests/sidebar-helpers'
import Sidebar from './Sidebar.vue'

afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('Active across page loads', () => {
  const key = storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'active')

  const row = (id: string, modified = 0) => sum('/private/' + id, { logicalId: id, name: 'title ' + id, modified })
  const run = (id: string, modified: number, status: SessionInfo['status'] = 'working') =>
    live('handle-' + id, '/private/' + id, status, row(id, modified))
  const read = () => JSON.parse(localStorage.getItem(key) ?? '[]')
  const seed = (...entries: [string, number][]) => {
    localStorage.clear()
    localStorage.setItem(key, JSON.stringify(entries.map(([logicalId, at]) => ({ logicalId, at }))))
  }
  async function render() {
    const w = mount(Sidebar, { attachTo: document.body })
    const entries = () => w.findAll('[data-testid="active-entry"]')
    return { w, entries, ids: () => entries().map(el => el.attributes('title')?.split('/').pop()) }
  }

  it('merges visible work with validated cached rows in activity order once', async () => {
    vi.useFakeTimers()
    seed(['idle', 2], ['gone', 3], ['work', 4], ['fallback', 30], ['hidden', 5])
    const sessions = [run('work', 10), { ...run('wait', 0, 'waiting'), workingStartedAt: 40 },
      run('foreign', 50, 'idle'), { ...run('hidden', 60), hidden: true }, { ...run('start', 15, 'idle'), phase: 'starting' }]
    const env = await bootTestPage({}, { keepStorage: true, live: sessions })
    const { w, ids } = await render()
    await env.reply(Methods.SessionsList, { sessions: [row('idle', 20), row('work', 10), row('fallback')] })
    expect(ids()).toEqual(['wait', 'fallback', 'idle', 'start', 'work'])
    expect(w.text()).toContain('title idle')
    expect(w.findAll('[data-testid="active-row"]')[3].attributes('data-state')).toBe('working')
    expect(read().map((r: { logicalId: string }) => r.logicalId).sort()).toEqual(['fallback', 'idle', 'start', 'wait', 'work'])
    expect(env.sessions.activeTab.value).toBeNull()
    w.unmount()
  })

  it('writes only stable IDs and times and restores idle summaries on a new page', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage({}, { live: [run('first', 42)] })
    env.sessions.openSession(row('second', 50))
    env.sessions.newDraft()
    await flush()
    expect(read()).toEqual([{ logicalId: 'second', at: 50 }, { logicalId: 'first', at: 42 }])
    const next = await bootTestPage({}, { keepStorage: true })
    await next.reply(Methods.SessionsList, { sessions: [row('first'), row('second')] })
    const { w, ids } = await render()
    expect(ids()).toEqual(['second', 'first'])
    expect(next.sock().methods()).not.toContain(Methods.SessionOpen)
    w.unmount()
  })

  it('batches validation once, caps automatic subscriptions at eight and loads summaries on click', async () => {
    vi.useFakeTimers()
    seed(['x', 1], ['y', 2], ['z', 3])
    const work = Array.from({ length: 100 }, (_, i) => run('run' + i, i + 10))
    const env = await bootTestPage({}, { keepStorage: true, live: work })
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ logicalIds: ['x', 'y', 'z'], indexed: true })
    await env.reply(Methods.SessionsList, { sessions: [row('x'), row('y'), row('z')] })
    const { w, entries, ids } = await render()
    const requests = (method: string) => env.sock().sent.filter(f => f.method === method)
    await vi.advanceTimersByTimeAsync(300)
    // RECENTS also reads a project page; Active must use just one ID batch.
    expect(requests(Methods.SessionsList).filter(r => 'logicalIds' in (r.params as object))).toHaveLength(1)
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    expect(requests(Methods.SessionSubscribe)).toHaveLength(8)
    expect(ids()).toEqual([...work.reverse().map(s => s.logicalId), 'z', 'y', 'x'])
    expect(entries().every(entry => !entry.element.hasAttribute('disabled'))).toBe(true)
    // Two cached tabs now have live handles, but there is no free slot.
    env.sock().event('sessions.live', { sessions: [...work, run('y', 4), run('z', 5)] })
    await flush()
    expect(requests(Methods.SessionSubscribe)).toHaveLength(8)
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    await entries()[0].trigger('click')
    expect(requests(Methods.SessionSubscribe)).toHaveLength(9)
    expect(requests(Methods.SessionSubscribe).at(-1)?.params).toMatchObject({ session: 'handle-run99' })
    await entries().at(-1)!.trigger('click')
    expect(requests(Methods.SessionOpen).map(r => r.params)).toEqual([{ logicalId: 'x' }])
    w.unmount()
  })

  it.each(['unsupported', 'failed', 'ignored', 'partial', 'disconnect'])('keeps cache but hides unverified rows on %s lookup', async reason => {
    vi.useFakeTimers()
    seed(['idle', 5])
    const env = await bootTestPage({}, { keepStorage: true })
    if (reason === 'disconnect') env.sock().drop()
    else if (reason === 'ignored') await env.reply(Methods.SessionsList, { sessions: [row('idle'), row('unrelated')] })
    else if (reason === 'partial') await env.reply(Methods.SessionsList, { sessions: [], next: 'cursor' })
    else await env.fail(Methods.SessionsList, reason === 'unsupported' ? 'unknown_method' : 'unavailable')
    const { w, ids } = await render()
    expect(ids()).toEqual([])
    expect(read()).toEqual([{ logicalId: 'idle', at: 5 }])
    w.unmount()
  })

  it('suppresses closed work on this page only and never reopens a closed idle row', async () => {
    vi.useFakeTimers()
    seed(['idle', 5])
    const sessions = [run('task', 10)]
    const env = await bootTestPage({}, { keepStorage: true, live: sessions })
    await env.reply(Methods.SessionsList, { sessions: [row('idle')] })
    const { w, ids } = await render()
    expect(ids()).toEqual(['task', 'idle'])
    for (const close of w.findAll('[data-testid="active-close"]')) await close.trigger('click')
    expect(read()).toEqual([])
    env.sock().event('sessions.live', { sessions })
    await flush()
    expect(ids()).toEqual([])
    env.sock().event('sessions.live', { sessions: [run('task', 11, 'waiting')] })
    await flush()
    expect(ids()).toEqual(['task'])
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('waiting')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
    expect(env.sessions.activeTab.value).toBeNull()
    await w.get('[data-testid="active-close"]').trigger('click')
    env.sock().event('sessions.live', { sessions: [run('task', 12, 'waiting')] })
    await flush()
    expect(ids()).toEqual([])
    expect(read()).toEqual([])
    w.unmount()
    await bootTestPage({}, { keepStorage: true, live: sessions })
    const next = await render()
    expect(next.ids()).toEqual(['task'])
    next.w.unmount()
  })

  it('merges a provisional handle into a cached logical row without losing its draft', async () => {
    vi.useFakeTimers()
    seed(['saved', 5])
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:saved': { draft: 'unsent', at: 1 } }, logicalTabs: [],
    }))
    const handle = live('fresh', '', 'working', { phase: 'starting' })
    const env = await bootTestPage({}, { keepStorage: true, live: [handle] })
    await env.reply(Methods.SessionsList, { sessions: [row('saved', 10)] })
    env.sock().event('sessions.live', { sessions: [{ ...handle, logicalId: 'saved', phase: 'live' }] })
    await flush()
    expect(env.sessions.activeTabs.value.map(tab => tab.logicalId)).toEqual(['saved'])
    expect(env.sessions.activeTabs.value[0].draft).toBe('unsent')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
  })

  it('refreshes cached titles and prunes newly archived sessions on history changes', async () => {
    vi.useFakeTimers()
    seed(['keep', 3], ['cold', 2], ['archive', 1])
    const env = await bootTestPage({}, { keepStorage: true })
    await env.reply(Methods.SessionsList, {
      titlesPending: true, sessions: [row('keep'), { ...row('cold'), name: '' }, row('archive')],
    })
    expect(env.sessions.activeTabs.value[1].listTitle).toBe('')
    await vi.advanceTimersByTimeAsync(160)
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    // An incomplete result cannot establish that a missing card was archived.
    await env.reply(Methods.SessionsList, { total: 3, sessions: [row('keep')] })
    expect(env.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['keep', 'cold', 'archive'])
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    await env.reply(Methods.SessionsList, { sessions: [
      { ...row('keep'), name: 'Renamed' }, { ...row('cold'), name: '', firstMessage: 'Loaded' },
    ] })
    expect(env.sessions.activeTabs.value.map(env.sessions.tabTitle)).toEqual(['Renamed', 'Loaded'])
    expect(read()).toEqual([{ logicalId: 'keep', at: 3 }, { logicalId: 'cold', at: 2 }])
    expect(env.sock().methods()).not.toContain(Methods.SessionOpen)
  })

  it('sorts the viewed session by validated activity without reopening the rest', async () => {
    vi.useFakeTimers()
    seed(['viewed', 1], ['idle', 2])
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, drafts: {}, viewed: 'viewed', logicalTabs: [{ logicalId: 'viewed', cwd: '/p' }],
    }))
    const env = await bootTestPage({}, { keepStorage: true })
    await env.reply(Methods.SessionsList, { sessions: [row('idle', 10), row('viewed', 20)] })
    expect(env.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['viewed', 'idle'])
    expect(env.sessions.activeTab.value?.logicalId).toBe('viewed')
    expect(env.sock().sent.filter(f => f.method === Methods.SessionOpen).map(f => f.params)).toEqual([{ logicalId: 'viewed' }])
  })

  it('drops a closed task’s question when it resolves without a second dismissal', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage({}, { live: [run('task', 10)] })
    env.sessions.closeSession(env.sessions.activeTabs.value[0].id)
    env.sock().event('sessions.live', { sessions: [run('task', 11, 'waiting')] })
    await flush()
    expect(env.sessions.activeTabs.value.map(t => t.summary)).toMatchObject([{ logicalId: 'task', status: 'waiting' }])
    env.sock().event('sessions.live', { sessions: [run('task', 12, 'idle')] })
    await flush()
    expect(env.sessions.activeTabs.value).toHaveLength(0)
    expect(read()).toEqual([])
  })

  it('uses the first valid live snapshot and keeps changes made during validation', async () => {
    vi.useFakeTimers()
    seed(['old', 10], ['task', 8])
    const env = await bootTestPage({}, { keepStorage: true, live: null })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await env.fail(Methods.SessionsLive, 'unavailable')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.live', { sessions: [run('task', 20), run('later', 1)] })
    await flush()
    env.sessions.closeSession(env.sessions.tabByLogicalId('task')!.id)
    env.sock().event('sessions.live', { sessions: [run('later', 200), run('new', 2)] })
    await flush()
    await env.reply(Methods.SessionsList, { sessions: [row('old', 10), row('task', 20)] })
    expect(env.sessions.activeTabs.value.map(tab => tab.logicalId)).toEqual(['new', 'old', 'later'])
    expect(read().map((r: { logicalId: string }) => r.logicalId)).not.toContain('task')
  })

  it('does not cap the merged startup list when new work displaces older cached IDs', async () => {
    vi.useFakeTimers()
    const saved = Array.from({ length: 200 }, (_, i): [string, number] => ['old' + i, i + 1])
    seed(...saved)
    const env = await bootTestPage({}, { keepStorage: true, live: [run('new', 300)] })
    await env.reply(Methods.SessionsList, { sessions: saved.map(([id, at]) => row(id, at)) })
    expect(env.sessions.activeTabs.value).toHaveLength(201)
    expect(env.sessions.activeTabs.value.at(-1)?.logicalId).toBe('old0')
    expect(read()).toHaveLength(200)
    expect(read().at(-1)).toEqual({ logicalId: 'old1', at: 2 })
  })

  it('retains at most 200 logical IDs by activity, even with more live work', async () => {
    vi.useFakeTimers()
    const work = Array.from({ length: 210 }, (_, i) => run('id' + i, i + 1))
    const env = await bootTestPage({}, { live: work })
    expect(env.sessions.activeTabs.value).toHaveLength(210)
    expect(read()).toEqual(work.slice(10).reverse().map(s => ({ logicalId: s.logicalId, at: s.modified })))
  })

  it('keeps Active usable when setItem throws', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage({})
    const write = vi.fn(() => { throw new Error('quota') })
    const storage = Object.create(window.localStorage, { setItem: { value: write } })
    const denied = vi.spyOn(window, 'localStorage', 'get').mockReturnValue(storage)
    try {
      const opened = env.sessions.openSession(row('local', 5))!
      await flush()
      expect(write).toHaveBeenCalledWith(key, expect.any(String))
      expect(env.sessions.activeTabs.value).toEqual([opened])
      env.sessions.closeSession(opened.id)
      expect(env.sessions.activeTabs.value).toEqual([])
    } finally { denied.mockRestore() }
  })

  it('prepends new work and manually opened sessions without moving existing rows', async () => {
    vi.useFakeTimers()
    const env = await bootTestPage({}, { live: [run('a', 30), run('b', 20)] })
    const { w, ids } = await render()
    expect(ids()).toEqual(['a', 'b'])
    env.sock().event('sessions.live', { sessions: [run('b', 60), run('c', 1), run('a', 30)] })
    await flush()
    expect(ids()).toEqual(['c', 'a', 'b'])
    env.sessions.openSession(row('d', 5))
    env.sessions.openSession(row('a'))
    await flush()
    expect(ids()).toEqual(['d', 'c', 'a', 'b'])
    w.unmount()
  })
})
