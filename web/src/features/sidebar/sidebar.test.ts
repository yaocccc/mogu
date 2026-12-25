import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { storageKey } from '@/lib/storage'
import { Methods } from '@/protocol/types'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { bootTestPage, flush, info, snapshot } from '../../../tests/helpers'
import {
  GAUGE_WIDTH,
  barFillPercent,
  dirCandidates,
  keepHighlight,
  mergeRecents,
  projectIndex,
  stateOf,
  threadRows,
  unsavedLive,
  visibleBars,
} from './history'

const sum = (file: string, over: Partial<SessionSummary> = {}): SessionSummary => ({ file, nativeId: 'n' + file, cwd: '/p', modified: 1, ...over })
const live = (session: string, file: string, status: SessionInfo['status'], over: Partial<SessionInfo> = {}): SessionInfo => ({
  session,
  nativeId: '',
  file,
  name: '',
  title: '',
  cwd: '/p',
  phase: 'live',
  status,
  modified: 0,
  ...over,
})

describe('RECENTS threads', () => {
  it('puts forks under their parent, keeps the daemon order and caps the indent', () => {
    const list = [
      sum('/s/c.jsonl', { parentFile: '/s/a.jsonl' }),
      sum('/s/b.jsonl'),
      sum('/s/a.jsonl'),
      sum('/s/d.jsonl', { parentFile: '/s/c.jsonl' }),
      sum('/s/orphan.jsonl', { parentFile: '/gone.jsonl' }),
    ]
    const rows = threadRows(list, [])
    expect(rows.map((r) => [r.summary.file, r.depth])).toEqual([
      ['/s/b.jsonl', 0],
      ['/s/a.jsonl', 0],
      ['/s/c.jsonl', 1],
      ['/s/d.jsonl', 2],
      ['/s/orphan.jsonl', 0],
    ])
    // A long chain stops indenting at 4; a cycle never loses a row.
    const chain = Array.from({ length: 7 }, (_, i) => sum(`/c${i}`, i ? { parentFile: `/c${i - 1}` } : {}))
    expect(threadRows(chain, []).map((r) => r.depth)).toEqual([0, 1, 2, 3, 4, 4, 4])
    const cycle = [sum('/x', { parentFile: '/y' }), sum('/y', { parentFile: '/x' })]
    expect(threadRows(cycle, []).map((r) => r.summary.file).sort()).toEqual(['/x', '/y'])
  })

  it('merges running state from sessions.live over the listed status', () => {
    const list = [sum('/a', { status: 'idle' }), sum('/b', { status: 'working' }), sum('/c'), sum('/d')]
    const rows = threadRows(list, [live('h1', '/a', 'working'), live('h2', '/b', 'idle'), live('h3', '/c', 'waiting')])
    expect(rows.map((r) => [r.summary.file, r.state, r.session])).toEqual([
      ['/a', 'working', 'h1'],
      ['/b', '', 'h2'], // live says idle now: no marker
      ['/c', 'waiting', 'h3'],
      ['/d', '', ''],
    ])
    expect(stateOf('idle', 1)).toBe('waiting') // an open dialog means waiting
    expect(stateOf('error')).toBe('')
  })

  it('lists only the project: views are matched onto its rows, never added', () => {
    const rows = threadRows([sum('/s/b.jsonl'), sum('/s/a.jsonl'), sum('/s/c.jsonl', { parentFile: '/s/a.jsonl' })], [live('h9', '/s/c.jsonl', 'working')])
    const tabs = [
      { id: 't1', session: 'h1', file: '/s/a.jsonl' }, // saved, in history
      { id: 't3', session: 'h9', file: '' }, // matched by handle (snapshot not loaded yet)
      { id: 't4', session: 'h4', file: '/other/x.jsonl' }, // another project: not in RECENTS
      { id: 't5', session: 'h5', file: '/s/a.jsonl' }, // a second view of one file: not added
      { id: 't7', session: 'h7', file: '' }, // this page's unsaved run of the project
    ]
    const fresh = [live('h7', '', 'working', { title: 'Unsaved run' }), live('h1', '', 'idle'), live('h7', '', 'working')]
    const out = mergeRecents(tabs, rows, fresh)
    expect(out.map((e) => [e.key, e.tab, e.row?.depth ?? null])).toEqual([
      ['live:h7', 't7', null], // the project's unsaved run, once, matched to its view
      ['file:/s/b.jsonl', '', 0],
      ['file:/s/a.jsonl', 't1', 0], // the view takes its history row
      ['file:/s/c.jsonl', 't3', 1],
    ])
    const keys = out.map((e) => e.key)
    expect(new Set(keys).size).toBe(keys.length)
  })

  it('lists running sessions without a file in the same directory only', () => {
    const l = [live('h1', '', 'working', { cwd: '/p/' }), live('h2', '/f', 'working'), live('h3', '', 'idle', { cwd: '/other' })]
    expect(unsavedLive(l, '/p').map((x) => x.session)).toEqual(['h1'])
  })

  it('keeps a reserved logical ID unsaved until the live session has an owner', () => {
    const draft = live('draft', '', 'working', { logicalId: 'reserved', nativeId: 'allocated' })
    const saved = live('saved', '', 'idle', { logicalId: 'published', source: 'other', availability: 'available' })
    const native = live('native', '', 'waiting', { logicalId: 'owned', nativeDelete: true })
    expect(unsavedLive([draft, saved, native], '/p')).toEqual([draft])
  })
})

describe('projects', () => {
  it('keeps the highlighted project by name and directory when the list reorders', () => {
    const a = { name: 'A', cwd: '/a' }
    const b = { name: 'B', cwd: '/b' }
    const c = { name: 'C', cwd: '/c' }
    expect(keepHighlight([c, a, b], b, 0)).toBe(2)
    // Same name in another directory is another project.
    expect(projectIndex([{ name: 'B', cwd: '/x' }], b)).toBe(-1)
    // Gone: the same position, clamped.
    expect(keepHighlight([a], b, 3)).toBe(0)
    expect(keepHighlight([], b, 3)).toBe(0)
  })

  it('completes typed paths from fs.dirs, hiding dot directories', () => {
    expect(dirCandidates('~/co', '/home/u', ['code', 'conf'], '/home/u')).toEqual(['~/code/', '~/conf/'])
    expect(dirCandidates('/srv/', '/srv', ['.git', 'app'])).toEqual(['/srv/app/'])
    expect(dirCandidates('/srv/.c', '/srv', ['.cache'])).toEqual(['/srv/.cache/'])
    expect(dirCandidates('/', '/', ['etc'])).toEqual(['/etc/'])
  })
})

// ---- components on the real stores, driven by a scripted daemon ----

async function boot(projects: unknown[] = [], over: Record<string, unknown> = {}, holdLive = false) {
  return bootTestPage(over, { projects, live: holdLive ? null : [] })
}

/** Boots a logical-sessions daemon and opens the resume dialog for /p. */
async function bootResume() {
  const env = await boot([], { })
  return { ...env, picker: mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } }) }
}

/** Mounts the sidebar attached to the page and lets its first list request go out. */
async function mountSidebar() {
  const w = mount((await import('./Sidebar.vue')).default, { attachTo: document.body })
  await vi.advanceTimersByTimeAsync(200)
  return w
}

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
    const w = mount((await import('./Sidebar.vue')).default, { attachTo: document.body })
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
    expect(read().map((r: {logicalId: string}) => r.logicalId).sort()).toEqual(['fallback', 'idle', 'start', 'wait', 'work'])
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
    expect(read().map((r: {logicalId: string}) => r.logicalId)).not.toContain('task')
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

  it('applies only local membership changes across two pages, including during validation', async () => {
    vi.useFakeTimers()
    const a = await bootTestPage({}, { live: [run('first', 1), run('second', 2)] })
    const b = await bootTestPage({}, { keepStorage: true })
    a.sessions.closeSession(a.sessions.tabByLogicalId('first')!.id)
    a.sessions.openSession(row('third', 3))
    await flush()
    await b.reply(Methods.SessionsList, { sessions: [row('first'), row('second')] })
    expect(b.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['second'])
    b.sessions.openSession(row('fourth', 4))
    await flush()
    expect(read().map((r: {logicalId: string}) => r.logicalId)).toEqual(['fourth', 'third', 'second'])
    b.sessions.closeSession(b.sessions.tabByLogicalId('second')!.id)
    a.sessions.openSession(row('fifth', 5))
    await flush()
    expect(read().map((r: {logicalId: string}) => r.logicalId)).toEqual(['fifth', 'fourth', 'third'])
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

it('drops both the stale status and handle once the live list is authoritative', () => {
  const list = [sum('/a', { session: 'h', status: 'working' })]
  for (const [snapshot, state, handle] of [
    [null, 'working', 'h'], [[live('h', '/a', 'working')], 'working', 'h'],
    [[live('h', '/a', 'idle')], '', 'h'], [[], '', ''],
  ] as const) {
    const [row] = threadRows(list, snapshot && [...snapshot])
    expect([row.state, row.session]).toEqual([state, handle])
  }
})

it.each(['cancel', 'confirm', 'noId', 'other', 'reconnect'])('logical delete refusal: %s', async (action) => {
  const env = await boot()

  const { deleteSession } = await import('./actions')
  const { closeLayer, ui } = await import('@/stores/ui')
  const { connection } = await import('@/stores/connection')
  const before = env.daemonStore.daemon.historyVersion
  const done = deleteSession({ logicalId: action === 'noId' ? undefined : 'logical-A', file: '/history', title: 'A' })
  const req = env.sock().request(Methods.SessionsDelete)!
  expect(req.params).toEqual({ file: '/history' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason: action === 'other' ? 'unverified_identity' : 'logical_session_required', message: 'refused' } })
  await done
  if (action === 'other' || action === 'noId') {
    expect(ui.layers).toHaveLength(0)
    expect(env.daemonStore.daemon.historyVersion).toBe(before + Number(action === 'noId'))
  } else {
    expect(ui.layers).toHaveLength(1)
    const run = ui.layers[0].props.run as () => Promise<void>
    closeLayer()
    if (action === 'confirm') {
      const hiding = run()
      expect(env.sock().request(Methods.SessionsHide)?.params).toEqual({ logicalId: 'logical-A' })
      await env.reply(Methods.SessionsHide, {})
      await hiding
    } else if (action === 'reconnect') {
      connection.generation++
      await run()
    }
  }
  expect(env.sock().methods().filter(m => m === Methods.SessionsHide)).toHaveLength(Number(action === 'confirm'))
})

it.each([
  ['file', '/p/A', true, Methods.SessionsDelete],
  ['fileless native Pi', '', true, Methods.SessionsDelete],
  ['hide-only logical', '', undefined, Methods.SessionsHide],
] as const)('confirms and addresses the selected row: %s', async (_, file, nativeDelete, method) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
  const { ui } = await import('@/stores/ui')
  const logicalId = 'logical-A'
  const sidebar = await mountSidebar()
  await env.reply(Methods.SessionsList, { sessions: [sum(file, { logicalId, nativeDelete, name: 'A' })] })
  await sidebar.get('[data-testid="history-more"]').trigger('click')
  const hiding = method === Methods.SessionsHide
  const remove = document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!
  expect(remove.disabled).toBe(hiding)
  if (hiding) {
    remove.click()
    expect(ui.layers).toHaveLength(0)
    document.querySelector<HTMLButtonElement>('[data-testid="menu-archive"]')!.click()
  } else remove.click()
  const tab = env.sessions.openSession({ logicalId, file, cwd: '/p' })!
  const dialog = ui.layers[0].props
  expect([dialog.title, dialog.message, dialog.confirm]).toEqual(hiding
    ? ['Archive this session?', 'The native history is kept. Restore the session from Archived in the session picker.', 'Archive']
    : ['Delete session?', '“A” and its file are deleted permanently.', 'Delete'])
  expect(env.sock().methods()).not.toContain(method)
  const done = (dialog.run as () => Promise<void>)()
  expect(env.pending(method)?.params).toEqual(file ? { file } : { logicalId })
  await env.reply(method, {})
  await done
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
  sidebar.unmount()
})

it.each(['hide_only', 'delete_referenced'])('confirms all histories and offers hiding separately for %s', async (reason) => {
  const env = await boot([], { })
  const { askDelete, tabTarget } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { daemon } = await import('@/stores/daemon')
  const logicalId = 'mixed'
  const tab = env.sessions.openSession({ logicalId, file: '', cwd: '/p' })!
  daemon.live = [live('handle', '', 'idle', { logicalId, deleteAll: 'members' })]
  askDelete(tabTarget(tab, 'A'))
  const layer = ui.layers[0]
  expect(layer.props.message).toContain('all native histories')
  expect(layer.props.message).toContain('subthreads')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  closeLayer()
  const deleting = (layer.props.run as () => Promise<void>)()
  const request = env.pending(Methods.SessionsDelete)!
  expect(request.params).toEqual({ logicalId, deleteAll: 'members' })
  env.sock().push({ id: request.id, error: { code: 'unavailable', reason, message: 'refused' } })
  await deleting
  if (reason === 'delete_referenced') expect(ui.layers[0].props.message).toContain('fork')
  expect(ui.layers[0].props.confirm).toBe('Archive')
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
  expect(env.sessions.getTab(tab.id)).toBeDefined()
})

it('archives the selected file-backed row by logical ID without deleting it', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
  const { ui } = await import('@/stores/ui')
  const sidebar = await mountSidebar()
  await env.reply(Methods.SessionsList, { sessions: [sum('/p/A', { logicalId: 'A' }), sum('/p/B', { logicalId: 'B' })] })
  await sidebar.findAll('[data-testid="history-more"]')[1].trigger('click')
  const menu = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
  expect(menu.map(item => item.dataset.testid)).toEqual(['menu-rename', 'menu-archive', 'menu-delete'])
  menu[1].click()
  expect(ui.layers[0].props.confirm).toBe('Archive')
  expect(env.pending(Methods.SessionsHide)).toBeUndefined()
  const done = (ui.layers[0].props.run as () => Promise<void>)()
  expect(env.pending(Methods.SessionsHide)?.params).toEqual({ logicalId: 'B' })
  await env.reply(Methods.SessionsHide, {})
  await done
  expect(env.sock().methods()).not.toContain(Methods.SessionsDelete)
  sidebar.unmount()
})

it('shows the linked checkout in current project history and opens by identity', async () => {
  const { picker, ...env } = await bootResume()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20 })
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/a', { logicalId: 'linked', cwd: '/tree', projectCwd: '/p', name: 'Topic' }),
  ] })
  const row = picker.get('[role="option"]')
  expect(row.text()).toContain('/tree')
  await row.trigger('mousedown')
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'linked' })
  expect(env.sock().methods()).not.toContain(Methods.WorktreesList)
  picker.unmount()
})

it('debounces indexed search, scopes it on the daemon and refreshes title matches in place', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20 })
  await env.reply(Methods.SessionsList, { total: 601, sessions: [sum('/a')], next: 'more', discovery: [{ instance: 'pi' }, { instance: 'cx' }] })
  // Neither a loaded/total count nor a load button: scrolling fetches more.
  expect(picker.find('[data-testid="resume-count"]').exists()).toBe(false)
  expect(picker.find('[data-testid="resume-load-more"]').exists()).toBe(false)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await input.setValue('need')
  await input.setValue(' needle ')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await vi.advanceTimersByTimeAsync(220)
  const stale = env.pending(Methods.SessionsList)!
  expect(stale.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20, query: 'needle' })
  await picker.get('[data-backend="pi"]').trigger('click')
  const last = env.sock().sent.at(-1)!
  const params = { cwd: '', indexed: true, limit: 20, query: 'needle', source: 'pi' }
  expect(last.params).toEqual(params)
  env.sock().reply(last.id!, { total: 0, sessions: [], titlesPending: true })
  env.sock().reply(stale.id!, { total: 1, sessions: [sum('/stale')] })
  await flush()
  expect(picker.text()).toContain('Searching')
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  const before = env.sock().sent.length
  env.sock().event('sessions.changed', {})
  await flush()
  env.sock().event('sessions.changed', {})
  await vi.advanceTimersByTimeAsync(200)
  expect(env.sock().sent.slice(before).filter(f => f.method === Methods.SessionsList).map(f => f.params)).toEqual([params])
  // A server match on ID/first prompt need not have the query in its title.
  env.sock().reply(env.sock().sent.at(-1)!.id!, { total: 1, sessions: [sum('/other', { logicalId: 'needle', source: 'pi', name: 'A result' })] })
  await flush()
  expect(picker.get('[role="option"]').text()).toContain('A result')
  expect(picker.text()).not.toContain('Searching')
  picker.unmount()
})

it('keeps the resume selection until a complete title page arrives and releases a truly untitled row', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const change = async () => {
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
  }
  const a = sum('', { logicalId: 'a', name: 'First' })
  const b = sum('', { logicalId: 'b' })
  await env.reply(Methods.SessionsList, { total: 4, next: 'two', titlesPending: true, sessions: [a, b] })
  expect(picker.find('[data-testid="resume-skeleton"]').exists()).toBe(true)
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  await change()
  const head = { total: 4, next: 'two', sessions: [a, { ...b, firstMessage: 'Second' }] }
  await env.reply(Methods.SessionsList, head)
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'ArrowDown' })
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
  const tail = { total: 4, sessions: [sum('', { logicalId: 'c', name: 'Third' }), sum('', { logicalId: 'd' })] }
  await env.reply(Methods.SessionsList, { ...tail, titlesPending: true })
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(picker.get('[aria-selected="true"]').text()).toContain('Second')
  await input.trigger('keydown', { key: 'ArrowDown' })
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await change()
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
  await env.reply(Methods.SessionsList, tail)
  expect(picker.get('[aria-selected="true"]').text()).toContain('Second')
  expect(picker.findAll('[role="option"]')).toHaveLength(4)
  expect(picker.text()).toContain('Untitled session')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  picker.unmount()
})

it('appends pages on demand, preserves them on background refresh and restarts a stale cursor once', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const params = { projectCwd: '/p', indexed: true, limit: 20 }
  const first = { total: 3, next: 'page2', sessions: [sum('/a')] }
  await env.reply(Methods.SessionsList, first)
  // Opening the dialog fetches one page only. Scrolling to the end appends
  // the next one, once, however many scroll events arrive meanwhile.
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const box = picker.get('[role="listbox"]')
  await box.trigger('wheel', { deltaY: -40 })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const before = env.sock().sent.length
  await box.trigger('scroll')
  await box.trigger('scroll')
  await box.trigger('wheel', { deltaY: 40 })
  expect(env.sock().sent.slice(before).filter(f => f.method === Methods.SessionsList)).toHaveLength(1)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'page2' })
  env.sock().event('sessions.changed', {})
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { total: 3, sessions: [sum('/b')], next: 'page3' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  await env.reply(Methods.SessionsList, first)
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  // Down at the last row fetches the next page rather than wrapping to the top.
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'ArrowDown' })
  await input.trigger('keydown', { key: 'ArrowDown' })
  expect(picker.get('[aria-selected="true"]').attributes('data-index')).toBe('1')
  const third = env.pending(Methods.SessionsList)!
  expect(third.params).toEqual({ ...params, cursor: 'page3' })
  await env.fail(Methods.SessionsList, 'unavailable', 'list_changed')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  await env.reply(Methods.SessionsList, { total: 1, sessions: [sum('/latest')] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('latest')
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  picker.unmount()
})

it('keeps the selected session when loading an older parent moves a fork', async () => {
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  const sessions = Array.from({ length: 20 }, (_, i) => sum('', {
    logicalId: 's' + i, name: 'Session ' + i, parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  await env.reply(Methods.SessionsList, { total: 21, sessions, next: 'page2' })
  for (let i = 0; i < 17; i++) await input.trigger('keydown', { key: 'ArrowDown' })
  const selected = () => picker.get('[aria-selected="true"]').text()
  expect(selected()).toContain('Session 17')
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'page2' })
  await env.reply(Methods.SessionsList, { total: 21, sessions: [sum('', { logicalId: 'parent', name: 'Parent' })] })
  expect(selected()).toContain('Session 17')
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 's17' })
  picker.unmount()
})

it('only enumerates the full archive for explicit clear, never confirming a partial or filtered set', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { total: 0, sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const a = sum('/a', { logicalId: 'a' })
  const b = sum('/b', { logicalId: 'b' })
  const head = { total: 2, sessions: [a], next: 'archive2' }
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await picker.get('[data-testid="resume-filter"]').setValue('unmatched')
  await vi.advanceTimersByTimeAsync(220)
  const scope = { cwd: '', indexed: true, limit: 20, hidden: true }
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, query: 'unmatched' })
  await env.reply(Methods.SessionsList, { total: 0, sessions: [] })
  const clear = picker.get('[data-testid="resume-clear"]')
  await clear.trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'archive2' })
  await env.reply(Methods.SessionsList, { total: 2, sessions: [] })
  expect(ui.layers).toHaveLength(0)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await clear.trigger('click')
  await env.reply(Methods.SessionsList, head)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [b] })
  expect(ui.layers[0].props.message).toMatch(/2 archived sessions/)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  closeLayer()
  picker.unmount()
})

it('preserves the query and ignores late results when switching resume scopes', async () => {
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('find')
  await input.trigger('keydown', { key: 'Tab' })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const requests = env.sock().sent.filter(f => f.method === Methods.SessionsList)
  expect(requests.map(f => f.params)).toEqual([
    { projectCwd: '/p', limit: 20, indexed: true }, { cwd: '', limit: 20, indexed: true, query: 'find' },
    { cwd: '', hidden: true, limit: 20, indexed: true, query: 'find' },
  ])
  env.sock().reply(requests[2].id!, { total: 1, sessions: [
    sum('', { logicalId: 'wanted', cwd: '/other', name: 'Find this' }),
  ] })
  for (const req of requests.slice(0, 2)) env.sock().reply(req.id!, { sessions: [
    sum('', { logicalId: 'unrelated', name: 'Find stale' }),
  ] })
  await flush(10)
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('/other')
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({ logicalId: 'wanted' })
  expect(env.pending(Methods.SessionOpen)).toBeUndefined()
  await env.reply(Methods.SessionsRestore, {})
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'wanted' })
  expect(env.sessions.activeTab.value?.cwd).toBe('/other')
  picker.unmount()
})

it('groups by exact source across pages and projects, retaining search and isolating cursor chains', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { loadPreview } = await import('@/stores/modelPreviews')
  const loaded = loadPreview(env.sessions.newDraft('/p'))
  await env.reply(Methods.ModelsPreview, { routes: [
    { backendId: 'archived', backendName: 'Pi', routeId: 'r1' },
    { backendId: 'archived', backendName: 'Pi', routeId: 'r2' },
    { backendId: 'pi', backendName: 'Pi', routeId: 'r3' },
  ] })
  await loaded
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, {
    discovery: [{ instance: 'pi' }, { instance: 'cx' }],
    sessions: [sum('/legacy', { source: 'mixed' }), sum('/old', { source: 'inactive' }), sum('/empty')],
  })
  const backends = () => picker.findAll('[data-testid="resume-backend"]')
  expect(backends().map(b => b.text())).toEqual(['Pi (archived)', 'Pi (pi)', 'cx', 'inactive'])
  // One inert divider sits between Archived and the first backend.
  const separators = picker.findAll('[data-testid="resume-scope-separator"]')
  expect(separators).toHaveLength(1)
  expect(separators[0].attributes('aria-hidden')).toBe('true')
  expect(separators[0].element.tagName).toBe('SPAN')
  expect((separators[0].element.previousElementSibling as HTMLElement).dataset.testid).toBe('resume-archived')
  expect(separators[0].element.nextElementSibling).toBe(backends()[0].element)
  expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('find')
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [sum('/archive', { name: 'Find deleted', source: 'archived' })] })
  await input.trigger('keydown', { key: 'Tab' })
  expect(backends()[0].attributes('aria-pressed')).toBe('true')
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  const scope = { cwd: '', limit: 20, indexed: true, query: 'find' }
  const pi = sum('/pi', { logicalId: 'one', source: 'pi', name: 'Find Pi' })
  const pi2 = sum('/pi2', { logicalId: 'two', cwd: '/r', source: 'pi', name: 'Find Pi 2' })
  const cross = sum('/elsewhere', { logicalId: 'three', cwd: '/q', source: 'archived', name: 'Find cross-project' })
  const prefix = sum('/prefix', { logicalId: 'four', source: 'pi-secondary', name: 'Find prefix' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived' })
  await env.reply(Methods.SessionsList, { next: 'more', sessions: [cross] })
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived', cursor: 'more' })
  // Each source has its own chain. A late page cannot replace the new results.
  await input.trigger('keydown', { key: 'Tab' })
  await env.reply(Methods.SessionsList, { sessions: [sum('/stale', { source: 'archived', name: 'Find stale' })] })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi' })
  await env.reply(Methods.SessionsList, { next: 'pi-more', sessions: [pi, prefix] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('Find Pi')
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi', cursor: 'pi-more' })
  await env.reply(Methods.SessionsList, { sessions: [pi2] })
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(picker.text()).toContain('Find Pi 2')
  await input.trigger('keydown', { key: 'Tab', shiftKey: true })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived' })
  await env.reply(Methods.SessionsList, { sessions: [cross] })
  expect(picker.get('[role="option"]').text()).toContain('Find cross-project')
  expect(picker.get('[role="option"]').text()).toContain('/q')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect((input.element as HTMLInputElement).value).toBe('find')
  await picker.get('[data-testid="resume-all"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { sessions: [pi, pi2, cross, prefix] })
  expect(picker.findAll('[role="option"]')).toHaveLength(4)
  await backends()[1].trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi' })
  await env.reply(Methods.SessionsList, { sessions: [pi, pi2] })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { sessions: [sum('/updated', { name: 'Find updated', source: 'pi' })] })
  expect(picker.get('[role="option"]').text()).toContain('Find updated')
  expect(backends().map(b => b.text())).toEqual(['Pi (archived)', 'Pi (pi)', 'cx', 'inactive', 'pi-secondary'])
  picker.unmount()
})

it('shows no backend filter for a single instance, however many routes or sources name it', async () => {
  const env = await boot([], { })
  const { loadPreview } = await import('@/stores/modelPreviews')
  const loaded = loadPreview(env.sessions.newDraft('/p'))
  await env.reply(Methods.ModelsPreview, { routes: [
    { backendId: 'pi', backendName: 'Pi', routeId: 'r1' },
    { backendId: 'pi', backendName: 'Pi', routeId: 'r2' },
  ] })
  await loaded
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, {
    discovery: [{ instance: 'pi' }, { instance: '' }],
    sessions: [sum('/a', { source: 'pi' }), sum('/b', { source: 'mixed' }), sum('/c')],
  })
  const backends = () => picker.findAll('[data-testid="resume-backend"]')
  expect(backends()).toHaveLength(0)
  expect(picker.find('[data-testid="resume-scope-separator"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [] })
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'Tab' })
  expect(picker.get('[data-testid="resume-current"]').attributes('aria-pressed')).toBe('true')
  await env.reply(Methods.SessionsList, { sessions: [sum('/d', { source: 'codex' })] })
  expect(backends().map(b => b.attributes('data-backend'))).toEqual(['pi', 'codex'])
  expect(picker.findAll('[data-testid="resume-scope-separator"]')).toHaveLength(1)
  picker.unmount()
})

it('forgets the old backend selection and results on reconnect', async () => {
  const { picker, ...env } = await bootResume()
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'all' }, { instance: 'second' }], sessions: [] })
  await picker.get('[data-backend="all"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [sum('/old', { name: 'Old row', source: 'all' })] })
  expect(picker.text()).toContain('Old row')
  const { connection } = await import('@/stores/connection')
  connection.generation++
  await nextTick()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'current' }, { instance: 'other' }], sessions: [] })
  expect(picker.find('[data-backend="all"]').exists()).toBe(false)
  await picker.get('[data-backend="current"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, source: 'current' })
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect(picker.text()).not.toContain('Old row')
  picker.unmount()
})

it('clears the confirmed archive snapshot across pages, not just matches, and refreshes once', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  const skeleton = '[data-testid="resume-skeleton"]'
  expect(picker.find(skeleton).exists()).toBe(true)
  await env.reply(Methods.SessionsList, { sessions: [sum('/active', { logicalId: 'active' })] })
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const clear = picker.get('[data-testid="resume-clear"]')
  const filter = picker.get('[data-testid="resume-filter"]')
  const scope = { cwd: '', limit: 20, indexed: true, hidden: true }
  const search = { ...scope, query: 'Alpha' }
  const first = sum('/a', { logicalId: 'A', name: 'Alpha' })
  const second = sum('', { logicalId: 'B', name: 'Beta', cwd: '/other', deleteAll: 'members' })
  const unsupported = sum('', { logicalId: 'C', name: 'Gamma' })
  await env.reply(Methods.SessionsList, { sessions: [first], next: 'page2' })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  expect(picker.find(skeleton).exists()).toBe(false)
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(clear.attributes('disabled')).toBeDefined()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, hidden: true, cursor: 'page2' })
  await env.reply(Methods.SessionsList, { sessions: [first, second, unsupported] })
  expect(picker.find(skeleton).exists()).toBe(false)
  expect(picker.findAll('[role="option"]')).toHaveLength(3)
  await filter.setValue('Alpha')
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [first] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  async function prepareClear() {
    await clear.trigger('click')
    expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
    await env.reply(Methods.SessionsList, { total: 3, sessions: [first], next: 'all2' })
    expect(ui.layers).toHaveLength(0)
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'all2' })
    await env.reply(Methods.SessionsList, { total: 3, sessions: [second, unsupported] })
  }
  await prepareClear()
  expect(ui.layers[0].props.message).toMatch(/3 archived sessions across all projects.*outside the current search.*native histories and all spawned subthreads.*Unsupported sessions are skipped.*cannot be undone/)
  closeLayer() // Cancel
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()

  await prepareClear()
  const confirm = ui.layers[0].props.run as () => Promise<void>
  const added = sum('/added', { logicalId: 'new', name: 'Alpha added' })
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [first, added] })
  const listCount = () => env.sock().methods().filter(m => m === Methods.SessionsList).length
  const beforeClear = listCount()
  expect(beforeClear).toBe(9)
  closeLayer()
  const done = confirm()
  await nextTick()
  expect(clear.attributes('disabled')).toBeDefined()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: 'A' })
  env.daemonStore.daemon.historyVersion++
  await env.reply(Methods.SessionsDelete, {})
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual({ archivedId: 'B', deleteAll: 'members' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason: 'delete_changed', message: 'restored elsewhere' } })
  await done
  await nextTick()
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(2)
  expect(listCount()).toBe(beforeClear + 1)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect((filter.element as HTMLInputElement).value).toBe('Alpha')
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toMatch(/1 of 3.*1 skipped \(unsupported\).*1 refused.*restored or changed/)
  picker.unmount()
})

it('reports all refused archive deletions without exposing native errors or identifiers', async () => {
  const env = await boot([], { })
  const { clearArchive } = await import('./actions')
  const { connection } = await import('@/stores/connection')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const targets = Array.from({ length: 34 }, (_, i) => ({ archived: true, logicalId: `private-${i}`, file: '/private/file', title: 'private' }))
  const done = clearArchive(targets, connection.generation)
  for (const target of targets) {
    const req = env.sock().request(Methods.SessionsDelete)!
    expect(req.params).toEqual({ archivedId: target.logicalId })
    env.sock().push({ id: req.id, error: { code: 'unavailable', reason: 'unverified_identity', message: 'private /private/file' } })
    await flush()
  }
  await done
  const summary = ui.toasts.at(-1)!
  expect(summary.level).toBe('warning')
  expect(summary.text).toMatch(/共 34 个归档会话，已确认删除 0 个.*被拒绝 34 个.*无法核验会话身份/)
  expect(summary.text).not.toMatch(/private|未尝试|跳过|结果未知|部分删除/)
})

it.each([
  ['bad_request', '', /1 refused; 1 not attempted.*daemon may not support safe clearing/],
  ['unknown', '', /1 outcome unknown; 1 not attempted.*Check native history/],
  ['unavailable', 'delete_unknown', /1 outcome unknown; 1 not attempted.*Check native history/],
])('distinguishes a partial deletion from a stop on %s/%s, without retrying', async (code, reason, summary) => {
  const env = await boot([], { })
  const { clearArchive } = await import('./actions')
  const { connection } = await import('@/stores/connection')
  const { ui } = await import('@/stores/ui')
  const targets = ['A', 'B', 'C'].map(logicalId => ({ archived: true, logicalId, file: '', title: '', deleteAll: 'members' }))
  const done = clearArchive(targets, connection.generation)
  const socket = env.sock()
  socket.push({ id: socket.request(Methods.SessionsDelete)!.id, error: { code: 'unavailable', reason: 'delete_partial', message: 'private' } })
  await flush()
  socket.push({ id: socket.request(Methods.SessionsDelete)!.id, error: { code, reason, message: 'private' } })
  await done
  expect(socket.sent.filter(f => f.method === Methods.SessionsDelete).map(f => f.params)).toEqual([
    { archivedId: 'A', deleteAll: 'members' }, { archivedId: 'B', deleteAll: 'members' },
  ])
  const text = ui.toasts.at(-1)?.text
  expect(text).toMatch(/0 of 3.*1 partially deleted/)
  expect(text).toMatch(summary)
  expect(text).not.toContain('private')
})

it('stops clearing archives on a connection generation change', async () => {
  const env = await boot([], { })
  const { connection } = await import('@/stores/connection')
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [
    sum('', { logicalId: 'A', nativeDelete: true }),
    sum('/b', { logicalId: 'B' }),
  ] })
  await picker.get('[data-testid="resume-clear"]').trigger('click')
  const confirm = ui.layers[0].props.run as () => Promise<void>
  closeLayer()
  const done = confirm()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: 'A' })
  connection.generation++
  await env.reply(Methods.SessionsDelete, {})
  await done
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  picker.unmount()
})

it('restores only the targeted archived result without opening it or leaving search', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' }, attachTo: document.body })
  await env.reply(Methods.SessionsList, { sessions: [] })
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('Test')
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const first = sum('/p/a', { logicalId: 'A', name: 'Test one' })
  await env.reply(Methods.SessionsList, { sessions: [first, sum('', { logicalId: 'B', name: 'Test two', cwd: '/elsewhere' })] })
  const more = picker.findAll('[data-testid="resume-more"]')[1]
  await more.trigger('mousedown')
  await more.trigger('click')
  expect(env.pending(Methods.SessionsRestore)).toBeUndefined()
  const menu = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
  expect(menu.map(item => item.dataset.testid)).toEqual(['menu-rename', 'menu-restore', 'menu-delete'])
  expect(menu[2].disabled).toBe(true)
  menu[1].click()
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({ logicalId: 'B' })
  await env.reply(Methods.SessionsRestore, {})
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', hidden: true, limit: 20, indexed: true, query: 'Test' })
  await env.reply(Methods.SessionsList, { sessions: [first] })
  expect((input.element as HTMLInputElement).value).toBe('Test')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.emitted('close')).toBeUndefined()
  expect(env.pending(Methods.SessionOpen)).toBeUndefined()
  picker.unmount()
})

it.each(['logical_session_required', 'hide_only', 'delete_referenced'])('never re-archives an archived row on delete refusal: %s', async reason => {
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const pi = reason === 'logical_session_required'
  const logicalId = 'archived'
  await env.reply(Methods.SessionsList, { sessions: [
    sum(pi ? '/file' : '', { logicalId, name: 'Test', deleteAll: pi ? undefined : 'members' }),
  ] })
  await picker.get('[data-testid="resume-more"]').trigger('click')
  document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.click()
  const dialog = ui.layers[0].props
  expect(dialog.confirm).toBe(pi ? 'Delete' : 'Delete all')
  closeLayer()
  const done = (dialog.run as () => Promise<void>)()
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual(pi ? { logicalId } : { logicalId, deleteAll: 'members' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason, message: 'refused' } })
  await done
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain('still archived')
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
  expect(env.sock().methods()).not.toContain(Methods.SessionsRestore)
  picker.unmount()
})

it('keeps the logical draft through archive and restore; permanent deletion clears it', async () => {
  const env = await boot([], {})
  const { askDelete, deleteSession } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { installComposerState, updateImages, attachmentsOf } = await import('@/features/composer/state')
  installComposerState()
  const logicalId = 'logical-A'
  const target = {logicalId, cwd:'/p', file:'', title:'A'}
  const tab = env.sessions.openSession(target)!
  tab.draft = 'unsent edit'
  const images = [{id:'img',name:'sample',size:3,mimeType:'image/png',data:'AAAA'}]
  updateImages(tab, images)
  askDelete(target)
  const confirm = ui.layers[0].props.run as () => Promise<void>
  closeLayer()
  const hiding = confirm()
  await env.reply(Methods.SessionsHide, {})
  await hiding
  expect(env.sessions.getTab(tab.id)).toBeUndefined()

  const picker = mount((await import('./ResumeDialog.vue')).default, { props:{cwd:'/p'} })
  await env.reply(Methods.SessionsList, {sessions:[]})
  expect(picker.find('[role="option"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({hidden:true})
  await env.reply(Methods.SessionsList, {sessions:[sum('', {logicalId, name:'A'})]})
  await picker.get('[role="option"]').trigger('mousedown')
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({logicalId})
  await env.reply(Methods.SessionsRestore, {})
  const reopened = env.sessions.activeTab.value!
  expect(reopened.logicalId).toBe(logicalId)
  expect(reopened.draft).toBe('unsent edit')
  expect(attachmentsOf(reopened.id)).toEqual(images)
  picker.unmount()

  env.sessions.closeSession(reopened.id)
  const deleting = deleteSession({...target, nativeDelete:true})
  await env.reply(Methods.SessionsDelete, {})
  await deleting
  const fresh = env.sessions.openSession(target)!
  await nextTick()
  expect(fresh.draft).toBe('')
  expect(attachmentsOf(fresh.id)).toEqual([])
})

it.each(['', '/p/file'])('busy deletion never offers a retry or stops the session (%s)', async file => {
  const env = await boot([], {})
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const target = { logicalId: 'logical-A', file, nativeDelete: true, title: 'A' }
  const deleting = deleteSession(target)
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual(file ? { file } : { logicalId: target.logicalId })
  env.sock().push({ id: req.id, error: { code: 'busy', message: 'writer busy' } })
  await deleting
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toMatch(/writer busy.*stop it separately.*retry deletion/)
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  expect(env.sock().methods()).not.toContain(Methods.SessionClose)
})

it('reports hide_only in the current language without hiding or closing the tab', async () => {
  const env = await boot([], { })
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const target = { logicalId: 'logical-A', file: '', nativeDelete: true, title: 'A' }
  const tab = env.sessions.openSession(target)!
  const done = deleteSession(target)
  env.sock().push({ id: env.pending(Methods.SessionsDelete)!.id, error: { code: 'unavailable', reason: 'hide_only', message: 'refused' } })
  await done
  expect(ui.toasts.at(-1)?.text).toBe('该会话只能归档。')
  expect(env.sessions.getTab(tab.id)).toBeDefined()
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
})


describe('project selection', () => {
  it('starts on the remembered project, else the first, and keeps it by identity on changes', async () => {
    const a = { name: 'A', cwd: '/a', lastUsed: 2 }
    const b = { name: 'B', cwd: '/b', lastUsed: 1 }
    let env = await boot([a, b])
    expect(env.workspace.workspace.project).toEqual({ name: 'A', cwd: '/a' })
    env.workspace.selectProject(b)
    // Another client uses A and renames nothing: the list reorders, we stay on B.
    env.sock().event('projects.changed', { projects: [{ ...a, lastUsed: 3 }, b] })
    await flush()
    expect(env.workspace.workspace.project).toEqual({ name: 'B', cwd: '/b' })
    expect(env.workspace.workspace.cwd).toBe('/b')
    // Renamed elsewhere: the same directory is followed.
    env.sock().event('projects.changed', { projects: [a, { name: 'B2', cwd: '/b' }] })
    await flush()
    expect(env.workspace.workspace.project).toEqual({ name: 'B2', cwd: '/b' })

    // A new page of the same daemon remembers the last choice of this browser.
    const remembered = JSON.parse(JSON.stringify(localStorage))
    env = await boot([a, { name: 'B2', cwd: '/b' }])
    expect(env.workspace.workspace.project).toEqual({ name: 'A', cwd: '/a' }) // storage was cleared by boot
    for (const [k, v] of Object.entries(remembered)) localStorage.setItem(k, v as string)
    env.workspace.workspace.project = null
    env.workspace.reconcileWorkspace()
    expect(env.workspace.workspace.project).toEqual({ name: 'B2', cwd: '/b' })
  })


})

describe('Sidebar component', () => {
  it('publishes whole recent pages, retaining known titles through a pending refresh', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const w = mount((await import('./Sidebar.vue')).default)
    const titles = () => w.findAll('[data-testid="history-title"]').map(item => item.text())
    const refresh = async () => {
      env.sock().event('sessions.changed', {})
      await vi.advanceTimersByTimeAsync(200)
    }
    await vi.advanceTimersByTimeAsync(200)
    const cold = { total: 3, next: 'two', titlesPending: true, sessions: [sum('/a', { logicalId: 'a', name: 'Known' }), sum('/b', { logicalId: 'b' })] }
    await env.reply(Methods.SessionsList, cold)
    expect(w.find('[data-testid="history-skeleton"]').exists()).toBe(true)
    expect(titles()).toEqual([])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.live', { sessions: [
      live('h1', '/unnamed', 'working'),
      live('h2', '/active', 'working', { title: 'In progress' }),
    ] })
    await flush()
    expect(titles()).toEqual(['In progress'])
    env.sock().event('sessions.live', { sessions: [] })
    const warm = { ...cold, titlesPending: false, sessions: [cold.sessions[0], { ...cold.sessions[1], firstMessage: 'Resolved' }] }
    await refresh()
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ projectCwd: '/p' })
    await env.reply(Methods.SessionsList, warm)
    expect(titles()).toEqual(['Known', 'Resolved'])
    await refresh()
    await env.reply(Methods.SessionsList, cold)
    expect(titles()).toEqual(['Known', 'Resolved'])
    await refresh()
    await env.reply(Methods.SessionsList, warm)
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    const last = sum('/c', { logicalId: 'c' })
    await env.reply(Methods.SessionsList, { total: 3, titlesPending: true, sessions: [last] })
    expect(titles()).toEqual(['Known', 'Resolved'])
    expect(button.attributes('disabled')).toBeDefined()
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await refresh()
    await env.reply(Methods.SessionsList, warm)
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
    await env.reply(Methods.SessionsList, { total: 3, sessions: [{ ...last, name: 'Ready' }] })
    expect(titles()).toEqual(['Known', 'Resolved', 'Ready'])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // A different native version cannot inherit the old title.
    await refresh()
    await env.reply(Methods.SessionsList, { total: 1, titlesPending: true, sessions: [{ ...cold.sessions[1], modified: 2 }] })
    expect(titles()).toEqual([])
    await refresh()
    await env.reply(Methods.SessionsList, { total: 1, sessions: [{ ...cold.sessions[1], modified: 2 }] })
    expect(titles()).toEqual(['Untitled session'])
    w.unmount()
  })

  it.each([0, 100, 151])('handles a history hint %i ms after scheduling a sidebar attach', async (delay) => {
    vi.useFakeTimers()
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }])
    const { connection } = await import('@/stores/connection')
    const w = await mountSidebar()
    const page = { total: 1, sessions: [sum('/p/a')] }
    await env.reply(Methods.SessionsList, page)
    const requests = () => env.sock().sent.filter(f => f.method === Methods.SessionsList).length
    const initial = requests()
    connection.generation++
    if (delay) await vi.advanceTimersByTimeAsync(delay)
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(Math.max(150 - delay, 0))
    expect(requests() - initial).toBe(1)
    // Hold the reply beyond the hint debounce. Only a post-send hint needs another request.
    await vi.advanceTimersByTimeAsync(200)
    expect(requests() - initial).toBe(1)
    await env.reply(Methods.SessionsList, page)
    await vi.advanceTimersByTimeAsync(200)
    expect(requests() - initial).toBe(delay < 150 ? 1 : 2)
    w.unmount()
  })

  it('keeps expanded pages across chat switches and rejects replies from the previous connection', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const { connection } = await import('@/stores/connection')
    const w = mount((await import('./Sidebar.vue')).default)
    await vi.advanceTimersByTimeAsync(200)
    const first = { total: 22, sessions: Array.from({ length: 20 }, (_, i) => sum('/p/' + i)), next: 'more' }
    await env.reply(Methods.SessionsList, first)
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    await button.trigger('click')
    await env.reply(Methods.SessionsList, { total: 22, sessions: [sum('/p/20'), sum('/p/21')] })
    const count = () => w.findAll('[data-testid="history-row"]').length
    expect(count()).toBe(22)
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeDefined()
    env.workspace.pinWorkspace(connection.url, false)
    await nextTick()
    expect(count()).toBe(22)
    await env.reply(Methods.SessionsList, { total: 1, sessions: [sum('/stale')] })
    expect(count()).toBe(22)
    let resolve!: (page: typeof first) => void
    const background = vi.fn().mockReturnValue(new Promise<typeof first>(done => { resolve = done }))
    env.workspace.pinned.value!.call = background
    await vi.advanceTimersByTimeAsync(200)
    // A guest reconnect does not replace the pinned workspace socket.
    connection.generation++
    resolve({ ...first, sessions: [sum('/p/updated'), ...first.sessions.slice(1)] })
    await vi.advanceTimersByTimeAsync(200)
    expect(background).toHaveBeenCalledTimes(1)
    expect(count()).toBe(22)
    expect(w.get('[data-testid="history"]').text()).toContain('updated')
    env.workspace.pinned.value = null
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, first)
    expect(count()).toBe(22)
    env.workspace.setCwd('/other')
    await nextTick()
    expect(count()).toBe(0)
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ projectCwd: '/other' })
    await env.reply(Methods.SessionsList, first)
    expect(count()).toBe(5)
    w.unmount()
  })

  it.each([
    ['/p/running', 'working', false, undefined],
    ['/p/running', 'working', false, 'saved'],
    ['', 'working', true, 'saved'],
    ['', 'waiting', false, 'saved'],
  ] as const)('paginates recents by 20 without hiding a running session on a later page (file=%s, %s, delete=%s, id=%s)', async (file, status, nativeDelete, logicalId) => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const w = await mountSidebar()
    const { ui, closeLayer } = await import('@/stores/ui')
    const params = { projectCwd: '/p', indexed: true, limit: 20 }
    expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
    const owner = { source: status === 'waiting' ? 'other' : undefined, availability: 'available', nativeDelete }
    const running = sum(file, { ...owner, logicalId, name: status === 'waiting' ? '' : 'In progress' })
    const idle = sum(file ? '/p/last' : '', { ...owner, logicalId: 'last', name: 'Later idle' })
    env.sock().event('sessions.live', { sessions: [
      live('h', file, status, { ...running, title: 'In progress' }),
      live('other', idle.file, 'idle', { ...idle, title: 'Later idle' }),
    ] })
    await env.reply(Methods.SessionsList, { sessions: Array.from({ length: 20 }, (_, i) => sum('/p/' + i)), next: 'more', total: 22 })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)
    expect(w.text()).toContain('In progress')
    const history = w.get('[data-testid="history"]')
    expect(history.text()).not.toContain('Later idle')
    const button = w.get('[data-testid="recent-load-more"]')
    expect(button.text()).toBe('Load more')
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    const list = w.get('[data-testid="recent-list"]')
    const el = list.element as HTMLElement
    // Reaching the bottom never fetches a page; only the button does.
    el.scrollTop = 100
    await list.trigger('scroll')
    await list.trigger('wheel', { deltaY: 40 })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await button.trigger('click')
    const assertRunning = async () => {
      const matches = history.findAll('li').filter(li => li.text().includes('In progress'))
      expect(matches).toHaveLength(1)
      expect(matches[0].get('[data-testid="session-entry"]').attributes('title')).toBe(file || running.logicalId)
      expect(matches[0].attributes('data-state')).toBe(status)
      const more = matches[0].find('[data-testid="history-more"]')
      expect(more.exists()).toBe(true)
      await more.trigger('click')
      expect(document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.disabled).toBe(!file && !nativeDelete)
      document.querySelector<HTMLButtonElement>('[data-testid="menu-rename"]')!.click()
      expect(ui.layers[0].props.target).toMatchObject({ logicalId, file, title: 'In progress' })
      closeLayer()
    }
    await assertRunning()
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(21)
    expect(button.text()).toBe('Load more')
    const collapse = '[data-testid="recent-collapse"]'
    expect(w.get(collapse).text()).toBe('Show less')
    expect(w.get(collapse).find('svg').exists()).toBe(false)
    await w.get(collapse).trigger('click')
    expect(el.scrollTop).toBe(0)
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    expect(w.find(collapse).exists()).toBe(false)
    await button.trigger('click')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await button.trigger('click')
    await button.trigger('click')
    expect(env.sock().sent.filter(f => f.method === Methods.SessionsList && (f.params as { cursor?: string } | undefined)?.cursor)).toHaveLength(1)
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'more' })
    expect(button.attributes('disabled')).toBeDefined()
    await env.reply(Methods.SessionsList, { sessions: [running, idle], total: 22 })
    await assertRunning()
    expect(history.text()).toContain('Later idle')
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(22)
    expect(w.find(collapse).exists()).toBe(false)
    expect(button.text()).toBe('Show less')
    expect(button.get('svg').classes()).toContain('rotate-180')
    await button.trigger('click')
    expect(el.scrollTop).toBe(0)
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    expect(w.text()).toContain('In progress')
    expect(button.text()).toBe('Load more')
    await list.trigger('scroll')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Reveal the first page again, then request the next page.
    await button.trigger('click')
    await button.trigger('click')
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'more' })
    await env.reply(Methods.SessionsList, { sessions: [running, idle], total: 22 })
    expect(button.text()).toBe('Show less')
    w.unmount()
  })

  it('shows incoming questions directly in Active and drops their markers when answered elsewhere', async () => {
    const env = await boot([{ name: 'Platform', cwd: '/p', lastUsed: 1 }])
    const Sidebar = (await import('./Sidebar.vue')).default
    const w = mount(Sidebar, { attachTo: document.body })
    const first = live('one', '/p/a', 'waiting', { title: 'First question' })
    const second = live('two', '/q/b', 'waiting', { title: 'Second approval', cwd: '/q' })
    const hidden = live('hidden', '/p/c', 'waiting', { hidden: true, title: 'Archived question' })
    const current = env.sessions.activeTab.value
    env.sock().event('sessions.live', { sessions: [first, second, hidden] })
    await nextTick()
    const waiting = () => w.findAll('[data-testid="active-row"][data-state="waiting"]')
    expect(waiting().map(row => row.get('[data-testid="active-title"]').text())).toEqual(['First question', 'Second approval'])
    expect(waiting().map(row => row.get('[data-testid="active-title"] + [data-testid="waiting-mark"]').text())).toEqual(['?', '?'])
    env.sock().event('sessions.live', { sessions: [first, { ...second, status: 'idle' }, hidden] })
    await nextTick()
    expect(waiting()).toHaveLength(1)
    expect(env.sessions.activeTab.value).toBe(current)
    expect(env.sock().methods()).not.toContain(Methods.SessionDialog)
    w.unmount()
  })

  it('renders threads with live state markers and reloads after sessions.changed', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const list = env.pending(Methods.SessionsList)!
    expect(list.params).toMatchObject({ projectCwd: '/home/u/proj' })
    env.sock().event('sessions.live', {
      sessions: [live('h1', '/s/child.jsonl', 'working'), live('h2', '/s/root.jsonl', 'waiting'), live('h3', '', 'working', { cwd: '/home/u/proj', title: 'Fresh run' })],
    })
    await env.reply(Methods.SessionsList, {
      sessions: [sum('/s/child.jsonl', { parentFile: '/s/root.jsonl', name: 'Child' }), sum('/s/root.jsonl', { name: 'Root' }), sum('/s/idle.jsonl', { name: 'Idle' })],
    })
    await nextTick()
    const rows = w.findAll('[data-testid="history-row"]')
    expect(rows.map((r) => [r.find('[data-testid="history-title"]').text(), r.attributes('data-depth'), r.attributes('data-state')])).toEqual([
      ['Root', '0', 'waiting'],
      ['Child', '1', 'working'],
      ['Idle', '0', ''],
    ])
    expect(rows[0].text()).toContain('?')
    expect(rows[1].find('.mg-sweep').exists()).toBe(true)
    expect(rows[2].find('.mg-sweep').exists()).toBe(false)
    expect(rows[2].text()).not.toContain('?')
    expect(w.find('[data-testid="history-live"]').text()).toContain('Fresh run')
    // Live work joins ACTIVE in the background, without a separate "Open" group.
    expect(w.text()).not.toMatch(/\bOpen\b|已打开/)
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['Active', 'Recent'])
    expect(w.findAll('[data-testid="active-row"]').map(r => r.attributes('data-state'))).toEqual(['working', 'waiting', 'working'])
    // RECENTS is paged: its heading shows no count.
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)

    // Viewing Root adds no second row to RECENTS, and RECENTS never marks the
    // viewed session: only its ACTIVE row is highlighted.
    expect(w.get('[data-testid="open-home"]').attributes('data-active')).toBe('true')
    await w.get('[data-testid="new-session"]').trigger('click')
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('true')
    env.sessions.openSession({ session: 'h2', file: '/s/root.jsonl', cwd: '/home/u/proj' })
    await nextTick()
    const merged = w.findAll('[data-testid="history-row"]')
    expect(merged).toHaveLength(3)
    expect(merged.some((r) => r.classes().includes('bg-selected'))).toBe(false)
    expect(w.get('[data-testid="history"]').find('[aria-current]').exists()).toBe(false)
    expect(merged[0].attributes('data-state')).toBe('waiting')
    const active = w.findAll('[data-testid="active-row"]')
    expect(active.map(r => r.classes().includes('bg-selected'))).toEqual([false, true, false])
    const selected = active[1].get('[data-testid="active-entry"]')
    expect(selected.attributes('title')).toBe('/s/root.jsonl')
    expect(selected.attributes('data-active')).toBe('true')
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('false')
    // The New session draft is not a row; nothing can be opened or closed.
    expect(w.findAll('[data-testid="pinned-row"]')).toHaveLength(0)
    expect(w.findAll('[data-testid="tab-close"], [data-testid="open-dot"], [data-testid="open-tab"]')).toHaveLength(0)
    expect(w.text()).not.toMatch(/\btabs?\b|标签/i)

    // sessions.changed reloads once, debounced.
    env.sock().event('sessions.changed', {})
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.sock().sent.filter((f) => f.method === Methods.SessionsList)).toHaveLength(2)
    w.unmount()
  })

  it('follows many live sessions with bounded subscriptions and opens an overflow question on demand', async () => {
    const env = await boot()
    vi.useFakeTimers()
    const w = await mountSidebar()
    const sessions = Array.from({ length: 100 }, (_, i) => live('work' + i, '/work/' + i, 'working'))
    const publish = async () => { env.sock().event('sessions.live', { sessions }); await flush() }
    const count = () => env.sock().methods().filter(m => m === Methods.SessionSubscribe).length
    const rows = () => w.findAll('[data-testid="active-row"]')
    await publish()
    expect(count()).toBe(env.sessions.MAX_BACKGROUND)
    expect(rows()).toHaveLength(100)
    sessions[99].status = 'waiting'
    await publish()
    expect(env.sessions.activeTabs.value.at(-1)?.summary?.status).toBe('waiting')
    expect(count()).toBe(env.sessions.MAX_BACKGROUND)
    await rows().at(-1)!.get('[data-testid="active-entry"]').trigger('click')
    expect(env.sessions.activeTab.value?.session).toBe('work99')
    expect(count()).toBe(env.sessions.MAX_BACKGROUND + 1)
    expect(rows()).toHaveLength(100)
    w.unmount()
  })

  it('previews five recent sessions and expands a single page without another request', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const names = Array.from({ length: 14 }, (_, i) => 'S' + (i + 1))
    env.sock().event('sessions.live', { sessions: [live('h13', '/s/S13.jsonl', 'working', { logicalId: 'id-S13', name: 'S13' })] })
    await env.reply(Methods.SessionsList, { sessions: names.map((n) => sum('/s/' + n + '.jsonl', { name: n, logicalId: 'id-' + n })) })
    await nextTick()
    const titles = () => w.findAll('[data-testid="history-title"]').map((r) => r.text())
    expect(titles()).toEqual(names.slice(0, 5))
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    expect(titles()).toEqual(names)
    expect(button.text()).toBe('Show less')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Viewing one adds no second RECENTS row: it is in ACTIVE.
    env.sessions.openSession({ session: '', logicalId: 'id-S12', file: '/s/S12.jsonl', cwd: '/home/u/proj' })
    expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'id-S12' })
    await nextTick()
    expect(titles()).toEqual(names)
    // Each section folds from its heading and remembers it.
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(w.find('[data-testid="history"]').exists()).toBe(false)
    expect(w.get('[data-testid="recent-fold"]').attributes('aria-expanded')).toBe('false')
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(2)
    await w.get('[data-testid="active-fold"]').trigger('click')
    expect(w.find('[data-testid="active"]').exists()).toBe(false)
    expect(w.get('[data-testid="active-fold"]').text()).toContain('2') // the count while folded
    await w.get('[data-testid="active-fold"]').trigger('click')
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(titles()).toEqual(names)
    // A refresh replaces the loaded rows.
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(400)
    // The active tab still opening also looks up its title by logical ID.
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, logicalIds: ['id-S12'] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/s/S12.jsonl', { name: 'S12', logicalId: 'id-S12' })] })
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, projectCwd: '/home/u/proj', limit: 20 })
    await env.reply(Methods.SessionsList, { sessions: names.slice(0, 10).map((n) => sum('/s/' + n + '.jsonl', { name: n, logicalId: 'id-' + n })) })
    await nextTick()
    expect(w.findAll('[data-testid="session-entry"]')).toHaveLength(10)
    // Both the background run and the viewed session stay in ACTIVE after leaving history.
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['S12', 'S13'])
    w.unmount()
    vi.useRealTimers()
  })

  it('ACTIVE lists viewed sessions above RECENTS with temporary marks and project prefixes; × closes at once', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([
      { name: 'P', cwd: '/home/u/proj', lastUsed: 2 },
      { name: 'alpha', cwd: '/home/u/alpha', lastUsed: 1 },
    ], { hostname: 'devbox' })
    const w = await mountSidebar()
    expect(w.find('[data-testid="active"]').exists()).toBe(false) // empty: no section
    env.sock().event('sessions.live', { sessions: [live('h1', '/s/run.jsonl', 'working', { cwd: '/home/u/proj' }), live('h2', '/a/idle.jsonl', 'idle', { cwd: '/home/u/alpha' })] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/s/run.jsonl', { name: 'Run', cwd: '/home/u/proj' })] })
    await nextTick()
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(1)
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('working')
    expect(w.get('[data-testid="active-entry"]').attributes('data-active')).toBe('false')
    expect(env.pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h1' })
    env.sessions.openSession({ session: 'h1' })
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', name: 'Run', busy: true, status: 'working', working: { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } }))
    env.sessions.openSession({ session: 'h2' })
    await env.reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { file: '/a/idle.jsonl', cwd: '/home/u/alpha', name: 'Elsewhere' }))
    await nextTick()
    // ACTIVE comes first and shows the number of sessions.
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['Active', 'Recent'])
    expect(w.get('[data-testid="active-count"]').text()).toBe('2')
    const rows = w.findAll('[data-testid="active-row"]')
    expect(rows.map((r) => r.get('[data-testid="active-title"]').text())).toEqual(['Elsewhere', 'Run'])
    expect(w.findAll('[data-testid="row-daemon"]')).toHaveLength(0)
    expect(rows.map((r) => r.get('[data-testid="active-row-label"]').attributes('title'))).toEqual(['alpha/Elsewhere', 'P/Run'])
    const [elsewhere, run] = rows
    // Only the running row has a spinner after its title.
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(run.get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    expect(run.find('[data-testid="active-title"] + [data-testid="active-spinner"]').exists()).toBe(true)
    expect(elsewhere.find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    // A run that ends while another session is viewed gets a green check where
    // the spinner was, until it is viewed.
    env.sock().event('session.patch', { session: 'h1', revision: 2, meta: { ...snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', name: 'Run' }).meta, busy: false, status: 'idle', working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await nextTick()
    await nextTick()
    expect(run.find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(run.find('[data-testid="state-dot"]').attributes('data-dot')).toBe('done')
    expect(run.find('[data-testid="active-title"] + [data-testid="state-dot"]').exists()).toBe(true)
    expect(run.find('[data-testid="state-dot"]').classes()).toContain('text-status-done')
    expect(run.find('[data-testid="state-dot"] svg').exists()).toBe(true)
    expect(elsewhere.find('[data-testid="state-dot"]').exists()).toBe(false)
    await run.get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    await elsewhere.get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(run.get('[data-testid="row-project"]').text()).toBe('P')
    expect(elsewhere.get('[data-testid="row-project"]').text()).toBe('alpha')
    expect(elsewhere.get('[data-testid="active-entry"]').attributes('data-active')).toBe('true')
    expect(elsewhere.get('[data-testid="active-title"]').classes()).toContain('text-selected-fg')
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('font-semibold')
    // RECENTS has no dots and no other project's session.
    const recent = w.get('[data-testid="history"]')
    expect(recent.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(recent.text()).not.toContain('Elsewhere')
    // × closes at once: no dialog, only an unsubscribe.
    await elsewhere.get('[data-testid="active-close"]').trigger('click')
    await nextTick()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['Run'])
    // Only this project's sessions are left: no repeated project prefix.
    expect(w.findAll('[data-testid="row-project"]')).toHaveLength(0)
    expect(w.get('[data-testid="active-row-label"]').attributes('title')).toBe('P/Run')
    const sent = env.sock().sent.map((f) => f.method)
    expect(sent).toContain(Methods.SessionUnsubscribe)
    expect(sent).not.toContain(Methods.SessionClose)
    expect(env.sessions.activeTab.value!.session).toBe('h1') // the closed one was viewed: its neighbor now
    w.unmount()
  })

  it('renders icon-above-percentage footer meters and opens the structured detail popover on tap', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    // No plugin contribution, no meters. The client never subscribes to raw usage.
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    // Custom plugin meters follow supplied tones strictly, whatever the percentage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', titleZh: '套餐用量', meters: [
      { label: 'Codex', short: 'Cx', percent: 8, tone: 'danger', resetAt: env.daemonStore.daemonNow() + 3 * 3_600_000 },
      { label: 'Opus', short: 'Op', percent: 20, tone: 'warning' },
      { label: 'Fable', percent: 60 },
      { label: 'Empty', short: 'Em', percent: 0, tone: 'danger' },
      { label: 'Calm', short: 'Ca', percent: 5 },
      { label: 'Idle', percent: 0 },
    ] } })
    await nextTick()
    const meters = w.findAll('[data-testid="plugin-meter"]')
    expect(meters.map((r) => r.attributes('data-tone'))).toEqual(['danger', 'warning', 'ok', 'danger', 'ok', 'ok'])
    expect(meters.every((r) => r.attributes('data-style') === 'gauge')).toBe(true)
    const value = (i: number) => meters[i].find('[data-testid="plugin-meter-value"]')
    expect(value(0).text()).toBe('8%')
    expect(value(0).classes()).toContain('text-danger')
    expect(value(1).text()).toBe('20%')
    expect(value(1).classes()).toContain('text-warning')
    expect(value(2).text()).toBe('60%')
    expect(value(2).classes()).toContain('text-muted')
    expect(w.html()).not.toContain('bg-accent')
    expect(value(3).text()).toBe('0%')
    expect(value(3).classes()).toContain('text-danger')
    expect(value(4).text()).toBe('5%')
    expect(value(4).classes()).toContain('text-muted')
    expect(value(5).text()).toBe('0%')
    expect(value(5).classes()).toContain('text-muted')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 8%')

    await w.find('button').trigger('click')
    await nextTick()
    // The detail is a Popover teleported to <body>.
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail().textContent).toMatch(/Plan usage|套餐用量/)
    expect(detail().textContent).toContain('Codex')
    expect(detail().textContent).toContain('8%')
    expect(detail().textContent).toMatch(/Resets in (?:3h|2h 59m)|(?:3h|2h 59m) 后重置/)
    expect(detail().querySelector('.bg-danger')).not.toBeNull()
    // Only the meter with a reset time carries a reset countdown tooltip.
    expect(detail().querySelectorAll('[title^="Resets in"], [title$="后重置"]')).toHaveLength(1)
    // A hot update replaces the meters and the title.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Budget', meters: [{ label: 'Team', percent: 42 }] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('42%')
    expect(detail().textContent).toContain('Budget')
    expect(detail().textContent).toContain('42%')
    // The browsed daemon's footer, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', hasDraft: false, info: { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'O', meters: [{ label: 'Other', short: 'Ot', percent: 10 }] } } }
    await nextTick()
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('10%')
    expect(w.find('button').attributes('aria-label')).toContain('Other 10%')
    env.workspace.pinned.value = null
    await nextTick()
    // Unloading (no footer in the replacement) hides the block.
    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps minimal meters compact and supports delayed hover, pin, keyboard, and disabled details', async () => {
    const env = await boot([], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter, { props: { max: 0 }, attachTo: document.body })
    vi.useFakeTimers()
    const publish = (popover?: string) => env.sock().event('plugins.sidebarChanged', { items: [], footer: {
      variant: 'minimal', title: 'Build', popover,
      meters: [{ label: 'First', percent: 24.6 }, { label: 'Second', percent: 60 }, { label: 'Third', percent: 70 }],
      details: [{ label: 'Cost', value: '<b>', spans: [{ text: '<b>', code: true, tone: 'success' }] }],
    } })
    const detail = () => document.querySelector<HTMLElement>('[data-testid="plugin-footer-detail"]')
    try {
      publish()
      await nextTick()
      const root = w.get('[data-testid="plugin-footer"]')
      const trigger = w.get<HTMLButtonElement>('button')
      expect(root.get('[data-testid="plugin-meter"]').text()).toBe('25%')
      expect(root.get('[data-testid="plugin-meter-more"]').text()).toBe('+2')
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(199)
      expect(detail()).toBeNull()
      await vi.advanceTimersByTimeAsync(1)
      expect(detail()!.querySelectorAll('.bg-meter-track')).toHaveLength(3)
      expect(detail()!.querySelector('code.text-success')!.textContent).toBe('<b>')
      expect(detail()!.querySelector('b')).toBeNull()
      await root.trigger('mouseleave')
      detail()!.dispatchEvent(new MouseEvent('mouseenter'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      detail()!.dispatchEvent(new MouseEvent('mouseleave'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(200)
      await trigger.trigger('click', { detail: 1 })
      await root.trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      await nextTick()
      expect(detail()).toBeNull()
      trigger.element.focus()
      await trigger.trigger('click', { detail: 0 })
      await nextTick()
      expect(document.activeElement).toBe(detail())
      expect(trigger.attributes('aria-controls')).toBe(detail()!.id)
      expect(detail()!.classList.contains('overflow-y-auto')).toBe(true)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(document.activeElement).toBe(trigger.element)
      expect(trigger.attributes('aria-expanded')).toBe('false')
      await root.trigger('mouseenter')
      publish('click')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await trigger.trigger('click', { detail: 1 })
      expect(detail()).not.toBeNull()
      publish('none')
      await nextTick()
      expect(w.find('button').exists()).toBe(false)
      expect(detail()).toBeNull()
      expect(w.text()).toContain('25%')
    } finally {
      w.unmount()
    }
  })

  it('shows plugin footer details only in the hover detail, one row each', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter, { attachTo: document.body })
    const reset = env.daemonStore.daemonNow() + 2 * 3_600_000
    // Meters plus details: the footer bars are the meters only.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [
      { label: 'Codex 7d', short: '7d', percent: 40 },
    ], details: [
      { label: 'Codex 5h', value: '12%', tone: 'warning', resetAt: reset },
      { label: 'Codex credits', value: '0' },
      { label: '\x1b[31mEvil\nrow', value: 'unlimited' },
      { label: '', value: 'dropped' },
    ] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-footer-details-entry"]').exists()).toBe(false)
    expect(w.text()).not.toContain('12%')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 5h 12%')
    await w.find('button').trigger('click')
    await nextTick()
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    const rows = () => Array.from(detail().querySelectorAll('[data-testid="plugin-footer-detail-row"]'))
    expect(rows()).toHaveLength(3)
    expect(rows()[0].textContent).toContain('Codex')
    expect(rows()[0].textContent).toContain('5h')
    expect(rows()[0].textContent).toContain('12%')
    expect(rows()[0].textContent).toMatch(/Resets in (?:2h|1h 59m)|(?:2h|1h 59m) 后重置/)
    expect(rows()[1].textContent).toContain('Codex credits')
    expect(rows()[1].textContent).toContain('0')
    expect(rows()[2].textContent).toContain('Evil row')
    expect(rows()[2].textContent).toContain('unlimited')
    expect(rows()[0].querySelector('[title^="Resets in"], [title$="后重置"]')).not.toBeNull()
    expect(rows()[1].querySelector('[title^="Resets in"], [title$="后重置"]')).toBeNull()
    expect(rows()[0].getAttribute('data-tone')).toBe('warning')
    expect(rows()[0].querySelector('.text-warning')).not.toBeNull()
    // Percentage detail rows share the bar layout; balance/text details have no bar.
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(2)
    expect(detail().innerHTML).not.toContain('\x1b')

    // Details only: a neutral gauge icon entry, no percentage, no bar.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [{ label: 'Codex credits', value: '3000' }] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(0)
    expect(w.find('[data-testid="plugin-footer-details-entry"] svg').exists()).toBe(true)
    expect(w.find('button').text()).not.toMatch(/%|3,000/)
    expect(rows()).toHaveLength(1)
    expect(rows()[0].textContent).toContain('Codex credits')
    expect(rows()[0].textContent).toContain('3,000')
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(0)
    // Nothing at all hides the block; details never subscribe to raw usage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    w.unmount()
  })


  it('clamps the remaining share for vertical quota bars', () => {
    expect(barFillPercent(100)).toBe(100)
    expect(barFillPercent(25)).toBe(25)
    expect(barFillPercent(0)).toBe(0)
    expect(barFillPercent(140)).toBe(100)
    expect(barFillPercent(-5)).toBe(0)
    expect(barFillPercent(Number.NaN)).toBe(0)
  })

  it('keeps composer rows free of todos extension views', async () => {
    const env = await boot()
    const { install } = await import('./index')
    install()
    const { loadPref, savePref } = await import('@/stores/prefs')
    const { loadUIPrefs } = await import('@/stores/ui')
    savePref('todosPosition', 'sidebar')
    loadUIPrefs()

    const { registerRegion } = await import('@/ext')
    const { h } = await import('vue')
    const rows = [['notice', 60], ['handoff', 190], ['working', 200]] as const
    const stubs = rows.map(([id, order]) =>
      registerRegion('composer.above', { render: () => h('div', id) }, { order }))
    const Region = (await import('@/ui/Region.vue')).default
    const tab = env.sessions.openSession({ session: 'a', cwd: '/home/u/proj' })!
    const steps = [{ id: '1', goal: 'Hidden task', status: 'in_progress' }]
    await env.reply(Methods.SessionSubscribe, snapshot('a', 1, []))
    const bottom = mount(Region, { props: { id: 'composer.above' } })
    expect(bottom.text()).toBe('noticehandoffworking')

    tab.snapshot = snapshot('a', 2, [], {
      extensions: [{ key: 'tasks', renderer: 'todos', revision: 1, data: { steps } }],
    })
    await nextTick()
    expect(bottom.text()).toBe('noticehandoffworking')
    expect(loadPref('todosPosition', '')).toBe('sidebar')
    bottom.unmount()
    stubs.forEach(off => off())
  })

  it('appends new sidebar registrations after the divider and keeps offline positions', async () => {
    const widget = (id: string) => ({ kind: 'sidebar' as const, id, title: id })
    const env = await boot([], { pluginWidgets: [widget('notes.z')] })
    const { sections, moveSection, normalizeOrder } = await import('./sections')
    const ids = () => sections.value.map(row => row.id)
    expect(ids()).toEqual(['active', 'recent', 'divider', 'sidebar:notes.z'])
    moveSection('sidebar:notes.z', 'active')
    const info = env.daemonStore.daemon.info!
    info.pluginWidgets = [widget('notes.a'), widget('notes.z')]
    await nextTick()
    expect(ids()).toEqual(['sidebar:notes.z', 'active', 'recent', 'divider', 'sidebar:notes.a'])
    info.pluginWidgets = [widget('notes.b'), widget('notes.a')]
    await nextTick()
    expect(ids()).toEqual(['active', 'recent', 'divider', 'sidebar:notes.a', 'sidebar:notes.b'])
    moveSection('divider', 'recent')
    info.pluginWidgets.push(widget('notes.z'))
    await nextTick()
    expect(ids()).toEqual(['sidebar:notes.z', 'active', 'divider', 'recent', 'sidebar:notes.a', 'sidebar:notes.b'])
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('sidebar.sectionOrder', [])).toEqual(ids())
    expect(normalizeOrder(['recent', 'todo', 'active', 'recent'])).toEqual(['recent', 'divider', 'active'])
    expect(normalizeOrder(['recent', 'sidebar:todo.tasks', 'active'])).toEqual(['recent', 'divider', 'sidebar:todo.tasks', 'active'])
    expect(normalizeOrder(null)).toEqual(['active', 'recent', 'divider'])
  })

  it('shows plugin sidebar items as plain text and follows full replacements', async () => {
    const env = await boot([], { pluginSidebar: [{ id: 'notes.note', title: 'Pinned\nnote', text: 'buy milk' }] })
    const PluginPanel = (await import('./PluginPanel.vue')).default
    const w = mount(PluginPanel, { attachTo: document.body })
    await nextTick()
    const titles = () => w.findAll('[data-testid="plugin-sidebar-title"]').map((e) => e.text())
    const lines = () => w.findAll('[data-testid="plugin-sidebar-text"] span').map((e) => e.text())
    expect(titles()).toEqual(['Pinned note'])
    expect(lines()).toEqual(['buy milk'])

    // Markup stays text; escapes are stripped; at most four lines show.
    env.sock().event('plugins.sidebarChanged', { items: [
      { id: 'a.x', title: 'A', text: '<b>bold</b>\n\x1b[31mred\n3\n4\n5' },
      { id: 'b.hidden', title: 'B', text: '' },
    ] })
    await nextTick()
    expect(titles()).toEqual(['A'])
    expect(lines()).toEqual(['<b>bold</b>', 'red', '3', '4'])
    expect(w.find('b').exists()).toBe(false)

    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)

    // The sidebar shows the browsed daemon's items, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', hasDraft: false, info: { ...env.daemonStore.daemon.info!, pluginSidebar: [{ id: 'o.x', title: 'Other', text: 'there' }] } }
    await nextTick()
    expect(titles()).toEqual(['Other'])
    env.workspace.pinned.value = null
    await nextTick()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)

    // A reconnect takes the new daemon.info; a disconnect clears everything.
    env.sock().event('plugins.sidebarChanged', { items: [{ id: 'a.x', title: 'A', text: 'x' }] })
    await nextTick()
    expect(titles()).toEqual(['A'])
    env.sock().drop()
    await flush()
    const connection = await import('@/stores/connection')
    connection.retryNow()
    env.sock().open()
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info({ pluginSidebar: [{ id: 'c.y', title: 'C', text: 'fresh' }] }))
    await flush()
    expect(titles()).toEqual(['C'])
    connection.disconnect()
    await flush()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)
    w.unmount()
  })


})

async function bootLoading(holdLive = false) {
  const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }], {}, holdLive)
  return { ...env, w: await mountSidebar() }
}

describe('Sidebar history loading', () => {
  it('shows an inert skeleton instead of loading or empty text until the first list arrives', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    const skeleton = env.w.get('[data-testid="history-skeleton"]')
    expect(skeleton.attributes('role')).toBe('status')
    const rows = skeleton.findAll('[aria-hidden="true"]')
    expect(rows).toHaveLength(6)
    expect(rows.slice(0, 5).every(row => row.element.children.length === 2)).toBe(true)
    expect(rows[5].element.children).toHaveLength(1) // Load more
    expect(skeleton.findAll('button, a, [tabindex]')).toHaveLength(0)
    expect(env.w.text()).not.toMatch(/No sessions found|暂未找到会话/)

    await env.reply(Methods.SessionsList, { sessions: [] })
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/No sessions found|暂未找到会话/)
    env.w.unmount()
  })

  it.each([true, false])('reserves active rows only until the first live request settles (success: %s)', async success => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading(true)
    const active = '[data-testid="active-skeleton"]'
    expect(env.w.get(active).findAll('[aria-hidden="true"]')).toHaveLength(2)
    await env.w.get('[data-testid="active-fold"]').trigger('click')
    expect(env.w.find(active).exists()).toBe(false)
    await env.w.get('[data-testid="active-fold"]').trigger('click')
    expect(env.w.find(active).exists()).toBe(true)
    if (success) await env.reply(Methods.SessionsLive, { sessions: [] })
    else await env.fail(Methods.SessionsLive, 'unavailable')
    expect(env.w.find('[data-testid="active-heading"]').exists()).toBe(false)
    env.w.unmount()
  })

  it('replaces the skeleton with the failure notice', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    await env.fail(Methods.SessionsList, 'backend')
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/History unavailable|历史不可用/)
    env.w.unmount()
  })

  it('keeps loaded rows while a background refresh is in flight', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    await env.reply(Methods.SessionsList, { sessions: [{ file: '/s/a.jsonl', nativeId: 'na', cwd: '/home/u/proj', modified: 1, name: 'Alpha' }] })
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.get('[data-testid="history-title"]').text()).toContain('Alpha')
    env.w.unmount()
  })
})

describe('sidebar footer', () => {
  it('fits inline (<3) and stacked (3+) footer quota items beside the daemon name and folds overflow into +N', () => {
    expect(visibleBars(0, 288)).toBe(0)
    expect(visibleBars(1, 211)).toBe(1) // inline: 1 item fits narrow sidebar
    expect(visibleBars(2, 211)).toBe(2) // inline: 2 items fit 220px sidebar
    expect(visibleBars(2, 288)).toBe(2) // inline: 2 items fit 288px sidebar
    expect(visibleBars(2, 100)).toBe(0) // ultra-narrow: only "+2"
    expect(visibleBars(3, 211)).toBe(3) // 220px sidebar fits 3 stacked items
    expect(visibleBars(4, 211)).toBe(2) // narrow sidebar folds to 2 + "+2"
    expect(visibleBars(3, 240)).toBe(3) // 320px phone drawer fits 3 items
    expect(visibleBars(5, 288)).toBe(5) // 288px sidebar fits 5 items
    expect(visibleBars(8, 288)).toBe(4) // 4 items plus "+4"
    expect(visibleBars(8, 279)).toBe(3) // default 288px sidebar (279px inner footer) shows 3 items plus "+5" to keep daemon name legible
    expect(visibleBars(8, 411)).toBe(8) // wide sidebar shows all 8 items
    expect(visibleBars(4, 100)).toBe(0) // only "+4"
  })

  it('uses horizontal inline layout for <3 meters and stacked layout for 3+ meters with +N overflow', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const PluginFooter = (await import('./PluginFooter.vue')).default
    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'QUOTA', meters: [
      { label: 'Codex', logo: 'hex-knot', percent: 62 },
      { label: 'Claude', logo: 'starburst', percent: 12 },
    ] } }
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    const pair = w.findAll('[data-testid="plugin-meter"]')
    expect(pair).toHaveLength(2)
    expect(pair.map((el) => el.attributes('data-style'))).toEqual(['inline', 'inline'])
    expect(pair.every((el) => el.classes().includes('flex-row'))).toBe(true)
    expect(pair.map((el) => el.find('[data-testid="plugin-meter-value"]').text())).toEqual(['62%', '12%'])
    w.unmount()

    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'Plan usage', meters: [
      { label: 'Codex', short: 'Cx', percent: 50 },
      { label: 'Claude', short: 'Cl', percent: 40 },
      { label: 'Opus', short: 'Op', percent: 30 },
    ] } }
    const w2 = mount(PluginFooter, { attachTo: document.body, props: { max: 1 } })
    await nextTick()
    const items = w2.findAll('[data-testid="plugin-meter"]')
    expect(items).toHaveLength(1)
    expect(items[0].attributes('data-style')).toBe('gauge')
    expect(items[0].classes()).toContain('flex-col')
    expect(items[0].attributes('style')).toContain(`min-width: ${GAUGE_WIDTH}px`)
    expect(items[0].find('[data-testid="plugin-meter-value"]').text()).toBe('50%')
    expect(w2.find('[data-testid="plugin-meter-more"]').text()).toBe('+2')
    expect(w2.find('button').text().replace(/\s+/g, '')).toBe('50%+2')
    await w2.find('button').trigger('click')
    await nextTick()
    const detail = document.querySelector('[data-testid="plugin-footer-detail"]')!
    for (const l of ['Codex', 'Claude', 'Opus']) expect(detail.textContent).toContain(l)
    w2.unmount()
  })
})

describe('commands', () => {
  it('registers project, resume, name and delete', async () => {
    vi.resetModules()
    const ext = await import('@/ext')
    const { install } = await import('./index')
    install()
    const names = ext.commands().map((c) => c.name)
    for (const n of ['project', 'resume', 'name', 'delete']) expect(names).toContain(n)
    expect(names).not.toContain('sidebar')
  })
})

it('cancels a pending historyVersion refresh timer when switching resume scope and retries archiveSnapshot once on list_changed', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], {})
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [sum('/a', { logicalId: 'a' })] })
  // Bump historyVersion on the previous scope (arming the 150ms debounce timer),
  // then switch directly to Archived before the timer fires.
  env.daemonStore.daemon.historyVersion++
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const scope = { cwd: '', limit: 20, indexed: true, hidden: true }
  const first = sum('/a', { logicalId: 'A', name: 'Alpha' })
  const second = sum('/b', { logicalId: 'B', name: 'Beta' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'p2' })

  // Advancing past 150ms must NOT fire a stale refresh from before the scope switch.
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()

  // Clicking Clear fetches archiveSnapshot; if page 2 fails with list_changed, it restarts cleanly once.
  const clear = picker.get('[data-testid="resume-clear"]')
  expect(clear.attributes('disabled')).toBeUndefined()
  await clear.trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'stale-cursor' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'stale-cursor' })
  await env.fail(Methods.SessionsList, 'conflict', 'list_changed', 'snapshot rotated')
  // Retried from page 1 cleanly.
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'fresh-cursor' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'fresh-cursor' })
  await env.reply(Methods.SessionsList, { total: 2, sessions: [second] })
  expect(ui.layers).toHaveLength(1)
  expect(ui.layers[0].props.message).toMatch(/2 archived sessions/)
  closeLayer()
  picker.unmount()
})
