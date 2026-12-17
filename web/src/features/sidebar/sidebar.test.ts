import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import type { SessionInfo, SessionSummary, PlanStep } from '@/protocol/types'
import { bootTestPage, flush, info, scriptedSockets, snapshot, startTestDaemon } from '../../../tests/helpers'
import {
  dirCandidates,
  keepHighlight,
  mergeRecents,
  planVisible,
  projectIndex,
  ringDash,
  RING_RADIUS,
  stateOf,
  stepTone,
  threadRows,
  TODO_ROWS,
  todoFocus,
  todoScrollRow,
  unsavedLive,
  visibleRings,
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

describe('Todo and plan usage', () => {
  it('shows non-empty plans even when all steps are done', () => {
    expect(planVisible(undefined)).toBe(false)
    expect(planVisible([])).toBe(false)
    expect(planVisible([{ id: '1', goal: 'a', status: 'completed' }])).toBe(true)
    expect(planVisible([{ id: '1', goal: 'a', status: 'completed' }, { id: '2', goal: 'b', status: 'pending' }])).toBe(true)
  })

  it('keeps the step in progress in sight, else the first not done', () => {
    const step = (status: string, i: number) => ({ id: String(i), goal: 'g' + i, status })
    const plan = (...st: string[]) => st.map(step)
    expect(todoFocus([])).toBe(-1)
    expect(todoFocus(plan('completed', 'completed', 'in_progress', 'pending'))).toBe(2)
    expect(todoFocus(plan('completed', 'pending', 'pending'))).toBe(1)
    expect(todoFocus(plan('completed', 'completed'))).toBe(1)
    expect(TODO_ROWS).toBe(5)
    // Center the focus unless the list starts or ends sooner.
    expect(todoScrollRow(0, 8)).toBe(0)
    expect(todoScrollRow(1, 8)).toBe(0)
    expect(todoScrollRow(4, 8)).toBe(2)
    expect(todoScrollRow(4, 8, 1)).toBe(4) // short viewport
    expect(todoScrollRow(7, 8)).toBe(3) // never past the last whole page
    expect(todoScrollRow(5, 4)).toBe(0) // fits: no scrolling
    expect(todoScrollRow(-1, 8)).toBe(0)
  })
})

// ---- components on the real stores, driven by a scripted daemon ----

async function boot(projects: unknown[] = [], over: Record<string, unknown> = {}, holdLive = false) {
  return bootTestPage(over, { projects, live: holdLive ? null : [] })
}

/** Boots a logical-sessions daemon and opens the resume dialog for /p. */
async function bootResume() {
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  env.daemonStore.daemon.info!.features = ['logicalSessionsV1']
  const { deleteSession } = await import('./actions')
  const { closeLayer, ui } = await import('@/stores/ui')
  const { connection } = await import('@/stores/connection')
  const before = env.daemonStore.daemon.historyVersion
  const done = deleteSession({ logicalId: action === 'noId' ? undefined : 'logical-A', file: '/history', title: 'A' }, false)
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
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { features: ['logicalSessionsV1'] })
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
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { features: ['logicalSessionsV1'] })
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

it('debounces indexed search, scopes it on the daemon and refreshes title matches in place', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '/p', indexed: true, limit: 20 })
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
  expect(stale.params).toEqual({ cwd: '/p', indexed: true, limit: 20, query: 'needle' })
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
  const params = { cwd: '/p', indexed: true, limit: 20 }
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
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
    { cwd: '/p', limit: 20, indexed: true }, { cwd: '', limit: 20, indexed: true, query: 'find' },
    { cwd: '', hidden: true, limit: 20, indexed: true, query: 'find' },
  ])
  env.sock().reply(requests[2].id!, { sessions: [
    sum('', { logicalId: 'wanted', cwd: '/other', name: 'Find this' }),
    sum('', { logicalId: 'unrelated', name: 'Not this' }),
  ] })
  for (const req of requests.slice(0, 2)) env.sock().reply(req.id!, { sessions: [] })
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

it('groups by exact source across pages and projects, retaining search and sharing the visible list', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { features: ['logicalSessionsV1', 'modelRoutesV1'] })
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
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { next: 'more', sessions: [
    sum('/pi', { source: 'pi', selectedRoute: 'r1', name: 'Find Pi' }),
    sum('/other', { source: 'archived', name: 'Other' }),
    sum('/prefix', { source: 'pi-secondary', name: 'Find prefix' }),
  ] })
  // Switching backend while following a cursor must not restart or lose the request.
  await input.trigger('keydown', { key: 'Tab' })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, cursor: 'more' })
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/elsewhere', { cwd: '/q', source: 'archived', selectedRoute: 'r3', name: 'Find cross-project' }),
    sum('/pi2', { cwd: '/r', source: 'pi', name: 'Find Pi 2' }),
  ] })
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(picker.text()).toContain('Find Pi 2')
  await input.trigger('keydown', { key: 'Tab', shiftKey: true })
  expect(picker.get('[role="option"]').text()).toContain('Find cross-project')
  expect(picker.get('[role="option"]').text()).toContain('/q')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect((input.element as HTMLInputElement).value).toBe('find')
  await picker.get('[data-testid="resume-all"]').trigger('click')
  expect(picker.findAll('[role="option"]')).toHaveLength(4)
  await backends()[1].trigger('click')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { sessions: [sum('/updated', { name: 'Find updated', source: 'pi' })] })
  expect(picker.get('[role="option"]').text()).toContain('Find updated')
  expect(backends().map(b => b.text())).toEqual(['Pi (archived)', 'Pi (pi)', 'cx', 'inactive', 'pi-secondary'])
  picker.unmount()
})

it('shows no backend filter for a single instance, however many routes or sources name it', async () => {
  const env = await boot([], { features: ['logicalSessionsV1', 'modelRoutesV1'] })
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
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '/p', limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'current' }, { instance: 'other' }], sessions: [] })
  expect(picker.find('[data-backend="all"]').exists()).toBe(false)
  await picker.get('[data-backend="current"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect(picker.text()).not.toContain('Old row')
  picker.unmount()
})

it('clears the confirmed archive snapshot across pages, not just matches, and refreshes once', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { features: ['logicalSessionsV1'] })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  const skeleton = '[data-testid="resume-skeleton"]'
  expect(picker.find(skeleton).exists()).toBe(true)
  await env.reply(Methods.SessionsList, { sessions: [sum('/active', { logicalId: 'active' })] })
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const clear = picker.get('[data-testid="resume-clear"]')
  const filter = picker.get('[data-testid="resume-filter"]')
  await filter.setValue('Alpha')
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
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  await clear.trigger('click')
  expect(ui.layers[0].props.message).toMatch(/3 archived sessions across all projects.*outside the current search.*Codex.*cannot be undone/)
  closeLayer() // Cancel
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()

  await clear.trigger('click')
  const confirm = ui.layers[0].props.run as () => Promise<void>
  const added = sum('/added', { logicalId: 'new' })
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { sessions: [first, second, unsupported, added] })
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
  expect(env.sock().methods().filter(m => m === Methods.SessionsList)).toHaveLength(5)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, hidden: true })
  await env.reply(Methods.SessionsList, { sessions: [unsupported, added] })
  expect((filter.element as HTMLInputElement).value).toBe('Alpha')
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toMatch(/1 of 3.*1 skipped \(unsupported\).*1 refused.*restored or changed/)
  picker.unmount()
})

it('reports all refused archive deletions without exposing native errors or identifiers', async () => {
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', hidden: true, limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { sessions: [first] })
  expect((input.element as HTMLInputElement).value).toBe('Test')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.emitted('close')).toBeUndefined()
  expect(env.pending(Methods.SessionOpen)).toBeUndefined()
  picker.unmount()
})

it.each(['logical_session_required', 'hide_only', 'delete_referenced'])('never re-archives an archived row on delete refusal: %s', async reason => {
  const env = await boot([], { features: ['logicalSessionsV1'] })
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
  const env = await boot([], {features:['logicalSessionsV1']})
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
  const deleting = deleteSession({...target, nativeDelete:true}, false)
  await env.reply(Methods.SessionsDelete, {})
  await deleting
  const fresh = env.sessions.openSession(target)!
  await nextTick()
  expect(fresh.draft).toBe('')
  expect(attachmentsOf(fresh.id)).toEqual([])
})

it.each(['','/p/file'])('offers force after busy only for a file address (%s)', async file => {
  const env = await boot([], {features:['logicalSessionsV1']})
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const target = {logicalId:'logical-A', file, nativeDelete:true, title:'A'}
  const deleting = deleteSession(target,false)
  const req = env.pending(Methods.SessionsDelete)!
  env.sock().push({id:req.id,error:{code:'busy',message:'writer busy'}})
  await deleting
  if (!file) {
    expect(ui.layers).toHaveLength(0)
    expect(ui.toasts.at(-1)?.text).toContain('writer busy')
    await deleteSession(target,true)
    expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  } else {
    expect(ui.layers[0].props.confirm).toBe('Force delete')
    const forced = (ui.layers[0].props.run as () => Promise<void>)()
    const retry = env.sock().sent.at(-1)!
    expect(retry.params).toEqual({file,force:true})
    env.sock().reply(retry.id!, {})
    await forced
  }
})

it('reports hide_only in the current language without hiding or closing the tab', async () => {
  const env = await boot([], { features: ['logicalSessionsV1'] })
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const target = { logicalId: 'logical-A', file: '', nativeDelete: true, title: 'A' }
  const tab = env.sessions.openSession(target)!
  const done = deleteSession(target, false)
  env.sock().push({ id: env.pending(Methods.SessionsDelete)!.id, error: { code: 'unavailable', reason: 'hide_only', message: 'refused' } })
  await done
  expect(ui.toasts.at(-1)?.text).toBe('该会话只能归档。')
  expect(env.sessions.getTab(tab.id)).toBeDefined()
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
})

it('does not offer archives or send logical deletion to a legacy daemon', async () => {
  const env = await boot()
  const { askArchive, askDelete, deleteSession } = await import('./actions')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  expect(picker.find('[data-testid="resume-archived"]').exists()).toBe(false)
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'legacy' }], sessions: [sum('/a', { source: 'legacy' })] })
  expect(picker.find('[data-testid="resume-backend"]').exists()).toBe(false)
  expect(picker.find('[data-testid="resume-scope-separator"]').exists()).toBe(false)
  picker.unmount()
  askArchive('logical-A')
  const { ui } = await import('@/stores/ui')
  const target = { logicalId: 'logical-A', file: '', nativeDelete: true, title: 'A' }
  askDelete(target)
  expect(ui.layers).toHaveLength(0)
  await deleteSession(target, false)
  expect(env.sock().methods()).not.toContain(Methods.SessionsDelete)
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

  it('falls back to the daemon directory on an older daemon without projects.*', async () => {
    vi.resetModules()
    localStorage.clear()
    const connection = await import('@/stores/connection')
    const daemonStore = await import('@/stores/daemon')
    const workspace = await import('@/stores/workspace')
    daemonStore.installDaemonStore()
    workspace.installWorkspaceStore()
    const { sock } = scriptedSockets(connection.setSocketFactory)
    await startTestDaemon(connection, sock, undefined, 'wss://x/ws')
    await flush()
    const f = sock().request(Methods.ProjectsList)!
    sock().fail(f.id!, 'unknown_method')
    await flush(10)
    expect(daemonStore.daemon.projectsSupported).toBe(false)
    expect(workspace.workspace.cwd).toBe('/home/u/proj')
  })
})

describe('Sidebar component', () => {
  it('publishes whole recent pages, retaining known titles through a pending refresh', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { features: ['logicalSessionsV1'] })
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
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cwd: '/p' })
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

  it('keeps expanded pages across chat switches and rejects replies from the previous connection', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { features: ['logicalSessionsV1'] })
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
    env.workspace.pinWorkspace(connection.url)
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
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cwd: '/other' })
    await env.reply(Methods.SessionsList, first)
    expect(count()).toBe(5)
    w.unmount()
  })

  it('paginates recents by 20 without hiding a running session on a later page', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { features: ['logicalSessionsV1'] })
    const w = mount((await import('./Sidebar.vue')).default)
    await vi.advanceTimersByTimeAsync(200)
    const params = { cwd: '/p', indexed: true, limit: 20 }
    expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
    env.sock().event('sessions.live', { sessions: [live('h', '/p/running', 'working', { cwd: '/p', title: 'In progress' })] })
    await env.reply(Methods.SessionsList, { sessions: Array.from({ length: 20 }, (_, i) => sum('/p/' + i)), next: 'more', total: 22 })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)
    expect(w.text()).toContain('In progress')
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
    await env.reply(Methods.SessionsList, { sessions: [sum('/p/running'), sum('/p/last')], total: 22 })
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
    await env.reply(Methods.SessionsList, { sessions: [sum('/p/running'), sum('/p/last')], total: 22 })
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
    expect(list.params).toMatchObject({ cwd: '/home/u/proj' })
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

  it('previews five recent sessions and expands a single page without another request', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const names = Array.from({ length: 14 }, (_, i) => 'S' + (i + 1))
    env.sock().event('sessions.live', { sessions: [live('h13', '/s/S13.jsonl', 'working')] })
    await env.reply(Methods.SessionsList, { sessions: names.map((n) => sum('/s/' + n + '.jsonl', { name: n })) })
    await nextTick()
    const titles = () => w.findAll('[data-testid="history-title"]').map((r) => r.text())
    expect(titles()).toEqual(names.slice(0, 5))
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    expect(titles()).toEqual(names)
    expect(button.text()).toBe('Show less')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Viewing one adds no second RECENTS row: it is in ACTIVE.
    env.sessions.openSession({ session: '', file: '/s/S12.jsonl', cwd: '/home/u/proj' })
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
    await env.reply(Methods.SessionsList, { sessions: names.slice(0, 10).map((n) => sum('/s/' + n + '.jsonl', { name: n })) })
    await nextTick()
    expect(w.findAll('[data-testid="session-entry"]')).toHaveLength(10)
    // Both the background run and the viewed session stay in ACTIVE after leaving history.
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['S13', 'S12'])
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
    expect(rows.map((r) => r.get('[data-testid="active-title"]').text())).toEqual(['Run', 'Elsewhere'])
    expect(w.findAll('[data-testid="row-daemon"]')).toHaveLength(0)
    expect(rows.map((r) => r.get('[data-testid="active-row-label"]').attributes('title'))).toEqual(['P/Run', 'alpha/Elsewhere'])
    // Only the running row has a spinner after its title.
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(rows[0].get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    expect(rows[0].find('[data-testid="active-title"] + [data-testid="active-spinner"]').exists()).toBe(true)
    expect(rows[1].find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(rows[1].get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    // A run that ends while another session is viewed gets a green check where
    // the spinner was, until it is viewed.
    env.sock().event('session.patch', { session: 'h1', revision: 2, meta: { ...snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', name: 'Run' }).meta, busy: false, status: 'idle', working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await nextTick()
    await nextTick()
    expect(rows[0].find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(rows[0].find('[data-testid="state-dot"]').attributes('data-dot')).toBe('done')
    expect(rows[0].find('[data-testid="active-title"] + [data-testid="state-dot"]').exists()).toBe(true)
    expect(rows[0].find('[data-testid="state-dot"]').classes()).toContain('text-status-done')
    expect(rows[0].find('[data-testid="state-dot"] svg').exists()).toBe(true)
    expect(rows[1].find('[data-testid="state-dot"]').exists()).toBe(false)
    await rows[0].get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    await rows[1].get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(rows[0].get('[data-testid="row-project"]').text()).toBe('P')
    expect(rows[1].get('[data-testid="row-project"]').text()).toBe('alpha')
    expect(rows[1].get('[data-testid="active-entry"]').attributes('data-active')).toBe('true')
    expect(rows[1].get('[data-testid="active-title"]').classes()).toContain('text-selected-fg')
    expect(rows[1].get('[data-testid="active-title"]').classes()).not.toContain('font-semibold')
    // RECENTS has no dots and no other project's session.
    const recent = w.get('[data-testid="history"]')
    expect(recent.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(recent.text()).not.toContain('Elsewhere')
    // × closes at once: no dialog, only an unsubscribe.
    await rows[1].get('[data-testid="active-close"]').trigger('click')
    await nextTick()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['Run'])
    // Only this project's sessions are left: no repeated project prefix.
    expect(w.findAll('[data-testid="row-project"]')).toHaveLength(0)
    expect(w.get('[data-testid="active-row-label"]').attributes('title')).toBe('P/Run')
    const sent = env.sock().sent.map((f) => f.method)
    expect(sent).toContain(Methods.SessionUnsubscribe)
    expect(sent).not.toContain(Methods.SessionClose)
    expect(env.sessions.activeTab.value!.session).toBe('h1') // the closed one was viewed: the previous one now
    w.unmount()
  })

  it('draws one ring per plugin meter and shows the details on tap', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { features: ['pluginsV1'] })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    // No plugin contribution, no rings. The client never subscribes to raw usage.
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    // Tones come from the plugin only, whatever the percentage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', titleZh: '套餐用量', meters: [
      { label: 'Codex', short: 'Cx', percent: 8, tone: 'danger', resetAt: env.daemonStore.daemonNow() + 3 * 3_600_000 },
      { label: 'Opus', short: 'Op', percent: 20, tone: 'warning' },
      { label: 'Fable', percent: 60 },
      { label: 'Empty', short: 'Em', percent: 0, tone: 'danger' },
      { label: 'Calm', short: 'Ca', percent: 5 },
    ] } })
    await nextTick()
    const rings = w.findAll('[data-testid="plugin-meter"]')
    expect(rings.map((r) => [r.text(), r.attributes('data-tone')])).toEqual([
      ['Cx', 'danger'],
      ['Op', 'warning'],
      ['Fb', 'ok'],
      ['Em', 'danger'],
      ['Ca', 'ok'],
    ])
    expect(w.text()).not.toContain('—')
    const value = (i: number) => rings[i].find('[data-testid="plugin-meter-value"]')
    const c = 2 * Math.PI * RING_RADIUS
    expect(Number(value(0).attributes('stroke-dashoffset'))).toBeCloseTo(c * 0.92, 5)
    expect(value(0).classes()).toContain('stroke-danger')
    expect(value(1).classes()).toContain('stroke-warning')
    // Quiet until a plan runs low: the neutral meter color, not the accent.
    expect(value(2).classes()).toContain('stroke-meter')
    expect(w.html()).not.toContain('stroke-accent')
    expect(Number(value(2).attributes('stroke-dashoffset'))).toBeCloseTo(c * 0.4, 5)
    expect(value(3).exists()).toBe(false) // 0% left: only the track
    expect(w.find('button').attributes('aria-label')).toContain('Codex 8%')

    await w.find('button').trigger('click')
    await nextTick()
    // The detail is a Popover teleported to <body>.
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail().textContent).toMatch(/Plan usage|套餐用量/)
    expect(detail().textContent).toContain('Codex')
    expect(detail().textContent).toContain('8%')
    expect(detail().textContent).toMatch(/[23]h\d+m/)
    expect(detail().querySelector('.bg-danger')).not.toBeNull()
    // No reset time: no countdown line for that meter.
    expect(detail().textContent!.match(/Resets in|重置倒计时/g)).toHaveLength(1)
    // A hot update replaces the meters and the title.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Budget', meters: [{ label: 'Team', percent: 42 }] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]').map((r) => r.text())).toEqual(['Tm'])
    expect(detail().textContent).toContain('Budget')
    expect(detail().textContent).toContain('42%')
    // The browsed daemon's footer, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', info: { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'O', meters: [{ label: 'Other', short: 'Ot', percent: 10 }] } } }
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]').map((r) => r.text())).toEqual(['Ot'])
    env.workspace.pinned.value = null
    await nextTick()
    // Unloading (no footer in the replacement) hides the block.
    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps minimal meters compact and supports delayed hover, pin, keyboard, and disabled details', async () => {
    const env = await boot([], { features: ['pluginsV1'] })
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
      expect(root.find('svg').exists()).toBe(false)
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
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { features: ['pluginsV1'] })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter, { attachTo: document.body })
    const reset = env.daemonStore.daemonNow() + 2 * 3_600_000
    // Meters plus details: the rings are the meters only.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [
      { label: 'Codex 7d', short: '7d', percent: 40 },
    ], details: [
      { label: 'Codex 5h', value: '12%', tone: 'warning', resetAt: reset },
      { label: 'Codex credits', value: '0' },
      { label: '\x1b[31mEvil\nrow', value: 'unlimited' },
      { label: '', value: 'dropped' },
    ] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]').map((r) => r.text())).toEqual(['7d'])
    expect(w.find('[data-testid="plugin-footer-details-entry"]').exists()).toBe(false)
    expect(w.text()).not.toContain('12%')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 5h 12%')
    await w.find('button').trigger('click')
    await nextTick()
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    const rows = () => Array.from(detail().querySelectorAll('[data-testid="plugin-footer-detail-row"]'))
    const cells = () => rows().map((r) => Array.from(r.firstElementChild!.children).map((s) => s.textContent!.trim()))
    expect(cells()).toEqual([['Codex 5h', '12%'], ['Codex credits', '0'], ['Evil row', 'unlimited']])
    expect(rows()[0].textContent).toMatch(/(Resets in|重置倒计时)\s*[12]h\d+m/)
    expect(rows()[1].textContent).not.toMatch(/Resets in|重置倒计时/)
    expect(rows()[0].getAttribute('data-tone')).toBe('warning')
    expect(rows()[0].querySelector('.text-warning')).not.toBeNull()
    // No ring or bar for a detail: only the one meter has a bar.
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(1)
    expect(detail().innerHTML).not.toContain('\x1b')

    // Details only: a neutral entry, no percentage, no ring.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [{ label: 'Codex credits', value: '3' }] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(0)
    expect(w.find('[data-testid="plugin-footer-details-entry"]').text()).toBe('…')
    expect(w.find('button').text()).not.toMatch(/%|3/)
    expect(cells()).toEqual([['Codex credits', '3']])
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(0)
    // Nothing at all hides the block; details never subscribe to raw usage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    w.unmount()
  })

  it('ignores a plugin footer from a daemon without pluginsV1', async () => {
    const env = await boot([], { pluginFooter: { title: 'T', meters: [{ label: 'A', percent: 50 }] } })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter)
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'T', meters: [{ label: 'A', percent: 50 }] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    w.unmount()
  })

  it('maps the remaining share onto the ring and its warning colors', () => {
    const c = 2 * Math.PI * RING_RADIUS
    expect(ringDash(100)).toEqual({ length: c, offset: 0 })
    expect(ringDash(25).offset).toBeCloseTo(c * 0.75, 10)
    expect(ringDash(0).offset).toBeCloseTo(c, 10)
    expect(ringDash(140).offset).toBe(0)
    expect(ringDash(-5).offset).toBeCloseTo(c, 10)
    expect(ringDash(Number.NaN).offset).toBeCloseTo(c, 10)
  })

  it('shows Todo for the active session on single lines with details on hover', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { features: ['pluginsV1'], planPlacement: 'floating' })
    const TodoPanel = (await import('./TodoPanel.vue')).default
    const tab = env.sessions.openSession({ session: 'h1', cwd: '/home/u/proj' })!
    const long = 'Port the worker cards and the inspector, keeping the read-only recording view and the brief fallback page'
    const plan = [
      { id: '1', goal: 'Read', status: 'completed' },
      { id: '2', goal: long, status: 'in_progress' },
      { id: '3', goal: 'Verify', status: 'pending' },
    ]
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { plan }))
    expect(tab.snapshot?.meta.plan).toHaveLength(3)
    const w = mount(TodoPanel, { attachTo: document.body })
    const heading = w.get('[data-testid="todo-heading"]')
    expect(heading.text()).toBe('2/3' + long)
    expect(heading.attributes('aria-expanded')).toBe('false')
    expect(heading.get('[data-testid="todo-current"]').classes()).toContain('truncate')
    expect(heading.find('.animate-spin').exists()).toBe(false)
    // The chevron leads the header, pointing right while collapsed.
    expect(heading.element.firstElementChild?.getAttribute('data-testid')).toBe('todo-chevron')
    expect(heading.get('[data-testid="todo-chevron"] svg').classes()).toContain('-rotate-90')
    expect(w.find('[data-testid="todo-list"]').exists()).toBe(false)
    await heading.trigger('click')
    expect(heading.text()).toBe('2/3')
    expect(heading.get('.text-accent').text()).toBe('2/3')
    expect(heading.attributes('aria-expanded')).toBe('true')
    const steps = w.findAll('[data-testid="todo-step"]')
    expect(steps.map((s) => s.attributes('data-status'))).toEqual(['completed', 'in_progress', 'pending'])
    expect(steps[0].find('svg.text-success').exists()).toBe(true)
    expect(steps[1].find('.animate-spin').exists()).toBe(true)
    // Only the markers and text distinguish the steps, not borders or fills.
    for (const el of [w.get('[data-testid="todo-card"]'), heading, ...steps]) {
      expect(el.classes().some(c => /^(hover:)?(bg-|border(-|$))/.test(c))).toBe(false)
    }
    expect(heading.element.firstElementChild?.getAttribute('data-testid')).toBe('todo-chevron')
    expect(heading.get('[data-testid="todo-chevron"] svg').classes()).not.toContain('-rotate-90')
    expect(steps[2].find('.border-dim').exists()).toBe(true)
    const goals = w.findAll('[data-testid="todo-goal"]')
    for (const g of goals) {
      expect(g.classes()).toContain('truncate')
      expect(g.classes()).not.toContain('line-through')
      expect(g.classes()).not.toContain('line-clamp-2')
    }
    expect(goals[0].classes()).toContain('text-muted')
    expect(goals[1].classes()).toContain('text-fg')
    expect(goals[1].classes()).toContain('font-semibold')
    expect(goals[2].classes()).toContain('text-fg')
    expect(stepTone('completed')).not.toMatch(/line-through/)

    // Hover shows the full goal and status; leaving hides it.
    await steps[1].element.parentElement!.parentElement!.dispatchEvent(new Event('mouseenter'))
    await vi.advanceTimersByTimeAsync(350)
    await nextTick()
    let detail = document.querySelector('[data-testid="todo-detail"]')
    expect(detail?.textContent).toContain(long)
    expect(detail?.textContent).toMatch(/In progress|进行中/)
    steps[1].element.parentElement!.parentElement!.dispatchEvent(new Event('mouseleave'))
    await nextTick()
    expect(document.querySelector('[data-testid="todo-detail"]')).toBeNull()
    // A tap pins it (touch screens).
    await steps[2].trigger('click')
    await nextTick()
    detail = document.querySelector('[data-testid="todo-detail"]')
    expect(detail?.textContent).toMatch(/Pending|待开始/)

    tab.snapshot = snapshot('h1', 2, [], { plan: [plan[0], plan[2]] })
    await nextTick()
    expect(heading.text()).toBe('1/2') // no step in progress: count only
    expect(heading.attributes('aria-expanded')).toBe('true')
    await heading.trigger('click')
    expect(heading.text()).toBe('1/2') // don't substitute a pending goal
    await heading.trigger('click')
    tab.snapshot = snapshot('h1', 3, [], { plan: plan.map((s) => ({ ...s, status: 'completed' })) })
    await nextTick()
    expect(heading.text()).toBe('3/3')
    expect(heading.find('[data-testid="todo-chevron"]').exists()).toBe(true) // completed plans still expand
    expect(heading.find('.text-success svg').exists()).toBe(true)
    expect(heading.attributes('aria-label')).toMatch(/^3\/3 · (Completed|已完成)$/)
    expect(heading.attributes('aria-expanded')).toBe('false')
    expect(w.find('[data-testid="todo-list"]').exists()).toBe(false)
    await heading.trigger('click') // review while the summary is still visible
    expect(w.findAll('[data-testid="todo-step"]')).toHaveLength(3)
    await heading.trigger('click')
    tab.snapshot = snapshot('h1', 4, [], { plan })
    await nextTick()
    expect(heading.attributes('aria-expanded')).toBe('true') // disclosure preference survives completion
    await heading.trigger('click')
    expect(heading.text()).toBe('2/3' + long)
    expect(heading.attributes('aria-expanded')).toBe('false')
    // A blank goal has no summary; the first in-progress step gets one line.
    tab.snapshot = snapshot('h1', 4, [], { plan: [{ id: 'a', goal: '  ', status: 'in_progress' }, { id: 'b', goal: 'two\n\tlines\x07', status: 'in_progress' }] })
    await nextTick()
    expect(heading.text()).toBe('1/2')
    tab.snapshot = snapshot('h1', 4, [], { plan: [{ id: 'b', goal: 'two\n\tlines\x07', status: 'in_progress' }, { id: 'c', goal: 'later', status: 'in_progress' }] })
    await nextTick()
    expect(heading.text()).toBe('1/2two lines')
    // Out of order: show the running step's index, not the number done + 1.
    tab.snapshot = snapshot('h1', 4, [], { plan: [{ id: 'a', goal: 'A', status: 'pending' }, { id: 'b', goal: 'B', status: 'completed' }, { id: 'c', goal: 'C', status: 'in_progress' }, { id: 'd', goal: 'D', status: 'pending' }] })
    await nextTick()
    expect(heading.text()).toBe('3/4C')
    // Three done, fourth running: n/n but still a live heading.
    tab.snapshot = snapshot('h1', 4, [], { plan: [{ id: 'a', goal: 'A', status: 'completed' }, { id: 'b', goal: 'B', status: 'completed' }, { id: 'c', goal: 'C', status: 'completed' }, { id: 'd', goal: '同步双语文档', status: 'in_progress' }] })
    await nextTick()
    expect(heading.text()).toBe('4/4同步双语文档')
    tab.snapshot = snapshot('h1', 5, [], { plan: [] })
    await nextTick()
    expect(w.find('[data-testid="todo"]').exists()).toBe(false)
    w.unmount()
  })

  it('selects the first valid todos renderer by session, not key, plugin flag or legacy placement', async () => {
    const env = await boot()
    const { install } = await import('./index')
    install()
    const Region = (await import('@/ui/Region.vue')).default
    const tab = env.sessions.openSession({ session: 'a', cwd: '/home/u/proj' })!
    const step = { id: 'a', goal: 'Public task', status: 'in_progress' }
    const view = (key: string, data: unknown) => ({ key, renderer: 'todos', revision: 1, data })
    const other = { ...view('other', { steps: [step] }), renderer: 'unknown' }
    const legacy = [{ ...step, goal: 'Legacy task' }]
    await env.reply(Methods.SessionSubscribe, snapshot('a', 1, [], { plan: legacy, extensions: [other] }))
    const bottom = mount(Region, { props: { id: 'composer.above' } })
    const todo = '[data-testid="todo"]'
    expect(bottom.find(todo).exists()).toBe(false)

    const invalid = [
      null, [], {}, { steps: null }, { steps: [null] }, { steps: [step, step] },
      ...[{ id: '' }, { id: 1 }, { goal: '' }, { goal: {} }, { status: 'invalid' }].map(bad => ({ steps: [{ ...step, ...bad }] })),
      { steps: [step], extra: '宽'.repeat(5500) }, // UTF-8 > 16 KiB
    ].map((data, i) => view('bad.' + i, data))
    tab.snapshot = snapshot('a', 2, [], { extensions: invalid })
    await nextTick()
    expect(bottom.find(todo).exists()).toBe(false)
    const first = view('arbitrary.key', { steps: [{ ...step, goal: '\x1b[31m<img src=x>\x00' }] })
    const next = view('another.key', { steps: [step] })
    tab.snapshot = snapshot('a', 3, [], { extensions: [other, ...invalid, first, next] })
    await nextTick()
    expect(bottom.findAll(todo)).toHaveLength(1)
    expect(bottom.get(todo).text()).toBe('1/1<img src=x>')
    expect(bottom.find('img').exists()).toBe(false)

    // A valid empty view clears both the next candidate and legacy fallback.
    env.daemonStore.daemon.info = info({ features: ['pluginsV1'], planPlacement: 'sidebar' })
    tab.snapshot = snapshot('a', 4, [], { plan: legacy, extensions: [next] })
    await nextTick()
    expect(bottom.get(todo).text()).toBe('1/1Public task')
    tab.snapshot = snapshot('a', 5, [], { plan: legacy, extensions: [view('clear', { steps: [] }), next] })
    await nextTick()
    expect(bottom.find(todo).exists()).toBe(false)
    tab.snapshot = snapshot('a', 6, [], { plan: legacy, extensions: [other] })
    await nextTick()
    expect(bottom.get(todo).text()).toBe('1/1Legacy task')
    tab.snapshot = snapshot('a', 7, [])
    await nextTick()
    expect(bottom.find(todo).exists()).toBe(false)
    bottom.unmount()
  })

  it('hides a completed plan a few seconds later, per session and plan content', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const TodoPanel = (await import('./TodoPanel.vue')).default
    const { PLAN_LINGER_MS, setTodosExpanded } = await import('./todos')
    const a = env.sessions.openSession({ session: 'h1', cwd: '/home/u/proj' })!
    const done = [{ id: '1', goal: 'Read', status: 'completed' }, { id: '2', goal: 'Write', status: 'completed' }]
    const withTodos = (id: string, revision: number, steps: PlanStep[]) => snapshot(id, revision, [], {
      extensions: [{ key: 'fixture.state', renderer: 'todos', revision, data: { steps } }],
    })
    await env.reply(Methods.SessionSubscribe, withTodos('h1', 1, [done[0], { ...done[1], status: 'in_progress' }]))
    const b = env.sessions.openSession({ session: 'h2', cwd: '/home/u/proj' })!
    await env.reply(Methods.SessionSubscribe, withTodos('h2', 1, done))
    env.sessions.sessions.activeId = a.id
    setTodosExpanded(a, true)
    let w = mount(TodoPanel, { attachTo: document.body })
    await nextTick()
    const shown = () => w.find('[data-testid="todo"]').exists()
    expect(shown()).toBe(true)
    // The last step running is not complete: no countdown.
    expect(w.get('[data-testid="todo-heading"]').text()).toBe('2/2')
    await vi.advanceTimersByTimeAsync(PLAN_LINGER_MS * 2)
    await nextTick()
    expect(shown()).toBe(true)

    // Completes; an unrelated refresh with the same steps keeps the countdown.
    a.snapshot = withTodos('h1', 2, done)
    await nextTick()
    await vi.advanceTimersByTimeAsync(PLAN_LINGER_MS - 1000)
    a.snapshot = withTodos('h1', 3, done.map(s => ({ ...s })))
    // Remounting the panel in the same tab does not restart the countdown either.
    w.unmount()
    w = mount(TodoPanel, { attachTo: document.body })
    await nextTick()
    expect(shown()).toBe(true)
    expect(w.get('[data-testid="todo-heading"]').text()).toBe('2/2')
    await vi.advanceTimersByTimeAsync(1000)
    await nextTick()
    expect(shown()).toBe(false)

    // The other session was complete on arrival, so it has no summary.
    env.sessions.sessions.activeId = b.id
    await nextTick()
    expect(shown()).toBe(false)

    // A changed plan shows again with the same disclosure state.
    env.sessions.sessions.activeId = a.id
    a.snapshot = withTodos('h1', 4, [...done, { id: '3', goal: 'Ship', status: 'pending' }])
    await nextTick()
    expect(shown()).toBe(true)
    expect(w.get('[data-testid="todo-heading"]').attributes('aria-expanded')).toBe('true')
    await vi.advanceTimersByTimeAsync(PLAN_LINGER_MS * 2)
    await nextTick()
    expect(shown()).toBe(true)
    w.unmount()
  })

  it('summarizes only a completion seen in the active tab', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const TodoPanel = (await import('./TodoPanel.vue')).default
    const { PLAN_LINGER_MS } = await import('./todos')
    const done = [{ id: '1', goal: 'Read', status: 'completed' }, { id: '2', goal: 'Write', status: 'completed' }]
    const running = [done[0], { ...done[1], status: 'in_progress' }]
    const withTodos = (id: string, revision: number, steps?: PlanStep[]) => snapshot(id, revision, [], steps ? {
      extensions: [{ key: 'fixture.state', renderer: 'todos', revision, data: { steps } }],
    } : {})
    const a = env.sessions.openSession({ session: 'h1', cwd: '/home/u/proj' })!
    await env.reply(Methods.SessionSubscribe, withTodos('h1', 1, running))
    const b = env.sessions.openSession({ session: 'h2', cwd: '/home/u/proj' })!
    await env.reply(Methods.SessionSubscribe, withTodos('h2', 1))
    env.sessions.sessions.activeId = b.id
    const w = mount(TodoPanel, { attachTo: document.body })
    await nextTick()
    const shown = () => w.find('[data-testid="todo"]').exists()
    expect(shown()).toBe(false)
    // The first view arrives already complete: nothing to summarize.
    b.snapshot = withTodos('h2', 2, done)
    await nextTick()
    expect(shown()).toBe(false)

    // A completes in the background: entering it shows nothing either.
    a.snapshot = withTodos('h1', 2, done)
    env.sessions.sessions.activeId = a.id
    await nextTick()
    expect(shown()).toBe(false)

    // Seen running, then completed: a short summary.
    a.snapshot = withTodos('h1', 3, running)
    await nextTick()
    expect(shown()).toBe(true)
    a.snapshot = withTodos('h1', 4, done)
    await nextTick()
    expect(w.get('[data-testid="todo-heading"]').text()).toBe('2/2')
    // Leaving within the linger and coming back does not show it again.
    env.sessions.sessions.activeId = b.id
    await nextTick()
    env.sessions.sessions.activeId = a.id
    await nextTick()
    expect(shown()).toBe(false)
    await vi.advanceTimersByTimeAsync(PLAN_LINGER_MS * 2)
    await nextTick()
    expect(shown()).toBe(false)

    // Reopened and completed again: summarized again, then hidden.
    a.snapshot = withTodos('h1', 5, [...done, { id: '3', goal: 'Ship', status: 'in_progress' }])
    await nextTick()
    expect(shown()).toBe(true)
    a.snapshot = withTodos('h1', 6, [...done, { id: '3', goal: 'Ship', status: 'completed' }])
    await nextTick()
    expect(shown()).toBe(true)
    await vi.advanceTimersByTimeAsync(PLAN_LINGER_MS)
    await nextTick()
    expect(shown()).toBe(false)
    w.unmount()
  })

  it('keeps the todo disclosure per tab: a new tab starts collapsed', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const TodoPanel = (await import('./TodoPanel.vue')).default
    const { todosExpanded } = await import('./todos')
    const running = (id: string) => snapshot(id, 1, [], {
      extensions: [{ key: 'fixture.state', renderer: 'todos', revision: 1, data: { steps: [{ id: '1', goal: 'Go ' + id, status: 'in_progress' }] } }],
    })
    const a = env.sessions.openSession({ session: 'h1', cwd: '/home/u/proj' })!
    await env.reply(Methods.SessionSubscribe, running('h1'))
    const b = env.sessions.openSession({ session: 'h2', cwd: '/home/u/proj' })!
    await env.reply(Methods.SessionSubscribe, running('h2'))
    env.sessions.sessions.activeId = a.id
    const w = mount(TodoPanel, { attachTo: document.body })
    await nextTick()
    const heading = () => w.get('[data-testid="todo-heading"]')
    expect(heading().attributes('aria-expanded')).toBe('false')
    await heading().trigger('click')
    expect(heading().attributes('aria-expanded')).toBe('true')

    env.sessions.sessions.activeId = b.id
    await nextTick()
    expect(heading().text()).toContain('Go h2')
    expect(heading().attributes('aria-expanded')).toBe('false')

    env.sessions.sessions.activeId = a.id
    await nextTick()
    expect(heading().attributes('aria-expanded')).toBe('true')
    expect(todosExpanded(b)).toBe(false)

    // Closing a tab drops its disclosure state.
    env.sessions.closeSession(a.id)
    await nextTick()
    expect(todosExpanded(a)).toBe(false)
    w.unmount()
  })

  it('shows only the active plan above the working line, ignoring legacy position preferences', async () => {
    const env = await boot([], { features: ['pluginsV1'], planPlacement: 'floating' })
    const { install } = await import('./index')
    install()
    // Stand-ins for the other composer.above rows at their real orders.
    const { registerRegion } = await import('@/ext')
    const { defineComponent, h } = await import('vue')
    const row = (id: string) => defineComponent(() => () => h('div', { 'data-testid': id }))
    const stubs = [['notice', 60], ['handoff', 190], ['working', 200]].map(([id, order]) => registerRegion('composer.above', row(id as string), { order: order as number }))
    const { loadUIPrefs } = await import('@/stores/ui')
    const { loadPref, savePref } = await import('@/stores/prefs')
    const Sidebar = (await import('./Sidebar.vue')).default
    const Transcript = (await import('@/features/transcript/TranscriptView.vue')).default
    const Region = (await import('@/ui/Region.vue')).default
    const open = async (session: string, goal: string) => {
      const tab = env.sessions.openSession({ session, cwd: '/home/u/proj' })!
      const plan = [{ id: '1', goal, status: 'in_progress' }]
      await env.reply(Methods.SessionSubscribe, snapshot(session, 1, [], { plan }))
      return tab
    }
    const first = await open('a', '\x1b[31m第一步')
    const sidebar = mount(Sidebar)
    const chat = mount(Transcript, { props: { items: [], session: 'a', readonly: false } })
    const main = document.createElement('main')
    Object.defineProperty(main, 'clientHeight', { value: 200 })
    const bottom = mount(Region, { props: { id: 'composer.above' }, attachTo: main })
    const todo = '[data-testid="todo"]'
    const heading = '[data-testid="todo-heading"]'
    const placement = () => [bottom, chat, sidebar].map(w => w.findAll(todo).length)
    const plugin = async (placement: string) => {
      env.sock().event('plugins.planChanged', { placement })
      await nextTick()
    }
    for (const oldPosition of ['topRight', 'sidebar', 'future']) {
      savePref('todosPosition', oldPosition)
      loadUIPrefs()
      await nextTick()
      expect(placement()).toEqual([1, 0, 0])
      expect(loadPref('todosPosition', '')).toBe(oldPosition)
    }
    expect(bottom.get(heading).text()).toBe('1/1第一步')
    // Bottom todos sit directly above the working line, below other hints.
    const order = [...bottom.element.querySelectorAll('[data-testid]')].map(e => e.getAttribute('data-testid'))
      .filter(id => ['notice', 'handoff', 'todo', 'working'].includes(id!))
    expect(order).toEqual(['notice', 'handoff', 'todo', 'working'])
    await bottom.get(heading).trigger('click')
    expect(bottom.get('[data-testid="todo-goal"]').text()).toBe('第一步')
    expect(bottom.get('[data-testid="todo-list"]').attributes('style')).toContain('max-height: 28px')
    await plugin('sidebar')
    expect(placement()).toEqual([1, 0, 0])
    expect(bottom.get(heading).text()).toBe('1/1')
    expect(bottom.get(heading).attributes('aria-expanded')).toBe('true')

    const second = await open('b', 'Other task')
    await chat.setProps({ session: 'b' })
    expect(bottom.get(todo).text()).toContain('Other task')
    expect(bottom.get(todo).text()).not.toContain('第一步')
    second.snapshot = snapshot('b', 2, [], { plan: [] })
    await nextTick()
    expect(placement()).toEqual([0, 0, 0])
    env.sessions.activate(first.id)
    await chat.setProps({ session: 'a' })
    expect(bottom.get(todo).text()).toContain('第一步')
    expect(bottom.get(heading).attributes('aria-expanded')).toBe('true')
    for (const hidden of ['future', '']) {
      await plugin(hidden)
      expect(placement()).toEqual([0, 0, 0])
      await plugin('floating')
      expect(placement()).toEqual([1, 0, 0])
    }
    chat.unmount()
    sidebar.unmount()
    bottom.unmount()
    stubs.forEach(off => off())
  })

  it('ignores both plan placement sources without pluginsV1', async () => {
    const env = await boot([], { planPlacement: 'floating' })
    expect(env.daemonStore.planPlacement.value).toBe('')
    env.sock().event('plugins.planChanged', { placement: 'sidebar' })
    expect(env.daemonStore.daemon.info?.planPlacement).toBe('floating')
    expect(env.daemonStore.planPlacement.value).toBe('')
  })

  it('shows no legacy plan unless a plugin chooses a placement', async () => {
    const env = await boot([], { features: ['pluginsV1'] })
    const { install } = await import('./index')
    install()
    const Region = (await import('@/ui/Region.vue')).default
    env.sessions.openSession({ session: 'a', cwd: '/home/u/proj' })
    await env.reply(Methods.SessionSubscribe, snapshot('a', 1, [], { plan: [{ id: '1', goal: 'Step', status: 'in_progress' }] }))
    const bottom = mount(Region, { props: { id: 'composer.above' } })
    const todo = '[data-testid="todo"]'
    expect(env.daemonStore.planPlacement.value).toBe('')
    expect(bottom.find(todo).exists()).toBe(false)
    env.sock().event('plugins.planChanged', { placement: 'sidebar' })
    await nextTick()
    expect(bottom.findAll(todo)).toHaveLength(1)
    env.sock().event('plugins.planChanged', { placement: '' })
    await nextTick()
    expect(bottom.find(todo).exists()).toBe(false)
    bottom.unmount()
  })

  it('appends new sidebar registrations after the divider and keeps offline positions', async () => {
    const widget = (id: string) => ({ kind: 'sidebar' as const, id, title: id })
    const env = await boot([], { features: ['pluginsV1'], pluginWidgets: [widget('notes.z')] })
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
    expect(normalizeOrder(['recent', 'todo', 'active', 'recent'])).toEqual(['recent', 'divider', 'sidebar:todo.tasks', 'active'])
    expect(normalizeOrder(null)).toEqual(['active', 'recent', 'divider'])
  })

  it('shows plugin sidebar items as plain text and follows full replacements', async () => {
    const env = await boot([], { features: ['pluginsV1'], pluginSidebar: [{ id: 'notes.note', title: 'Pinned\nnote', text: 'buy milk' }] })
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
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', info: { ...env.daemonStore.daemon.info!, pluginSidebar: [{ id: 'o.x', title: 'Other', text: 'there' }] } }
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
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info({ features: ['pluginsV1'], pluginSidebar: [{ id: 'c.y', title: 'C', text: 'fresh' }] }))
    await flush()
    expect(titles()).toEqual(['C'])
    connection.disconnect()
    await flush()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)
    w.unmount()
  })

  it('ignores plugin sidebar items from a daemon without pluginsV1', async () => {
    const env = await boot([], { pluginSidebar: [{ id: 'notes.note', title: 'Pinned', text: 'x' }] })
    const PluginPanel = (await import('./PluginPanel.vue')).default
    const w = mount(PluginPanel)
    env.sock().event('plugins.sidebarChanged', { items: [{ id: 'a.x', title: 'A', text: 'x' }] })
    await nextTick()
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
  it('folds the plans that do not fit beside the daemon name into +N', () => {
    expect(visibleRings(0, 288)).toBe(0)
    expect(visibleRings(3, 288)).toBe(3)
    expect(visibleRings(3, 203)).toBe(3) // 220px sidebar minus border and margins
    expect(visibleRings(3, 259)).toBe(3) // 320px viewport, 86% drawer
    expect(visibleRings(1, 259)).toBe(1)
    expect(visibleRings(2, 220)).toBe(2)
    expect(visibleRings(10, 420)).toBe(2) // two meters plus the overflow ring
    expect(visibleRings(4, 100)).toBe(0) // only "+4"
  })

  it('shows the short name inside each ring and a +N ring for the rest', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const PluginFooter = (await import('./PluginFooter.vue')).default
    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, features: ['pluginsV1'], pluginFooter: { title: 'Plan usage', meters: [
      { label: 'Codex', short: 'Cx', percent: 50 },
      { label: 'Claude', short: 'Cl', percent: 40 },
      { label: 'Opus', short: 'Op', percent: 30 },
    ] } }
    const w = mount(PluginFooter, { attachTo: document.body, props: { max: 1 } })
    await nextTick()
    const rings = w.findAll('[data-testid="plugin-meter"]')
    expect(rings.map((r) => r.text())).toEqual(['Cx'])
    // The label is inside the ring: the ring element holds both the circle and the text.
    expect(rings[0].find('svg').exists()).toBe(true)
    expect(w.find('[data-testid="plugin-meter-more"]').text()).toBe('+2')
    // Outside the rings there is no text.
    expect(w.find('button').text().replace(/\s+/g, '')).toBe('Cx+2')
    await w.find('button').trigger('click')
    await nextTick()
    const detail = document.querySelector('[data-testid="plugin-footer-detail"]')!
    for (const l of ['Codex', 'Claude', 'Opus']) expect(detail.textContent).toContain(l)
    w.unmount()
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
