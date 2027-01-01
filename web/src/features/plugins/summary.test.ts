import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Events, Methods } from '@/protocol/types'
import { bootTestPage, flush, info, items, meta, snapshot, startTestDaemon } from '../../../tests/helpers'

const summary = { id: 'updatePlan.plan', title: 'Plan' }
const countedSummary = { ...summary, emptyText: 'Not started', countRows: true }
const method = 'session.summary'
const button = '[data-testid="session-summary"]'
const panel = () => document.querySelector<HTMLElement>('[data-testid="summary-panel"]')
const folds = () => Array.from(panel()!.querySelectorAll<HTMLButtonElement>('section button[aria-expanded]'))
const expanded = () => folds().map(fold => fold.getAttribute('aria-expanded') === 'true')
async function outsidePress() {
  document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
  await nextTick()
}
const card = (text: string) => ({ id: summary.id, title: 'Plan', text: '', blocks: [{ kind: 'text', text }] })
const result = (text: string, revision = 1) => ({ revision, cards: [card(text)] })
let header: VueWrapper | undefined
let disconnect: (() => void) | undefined

afterEach(() => {
  header?.unmount()
  header = undefined
  disconnect?.()
  disconnect = undefined
  vi.useRealTimers()
})

async function setup(pluginSummaries: unknown = [summary]) {
  const env = await bootTestPage({ pluginSummaries })
  disconnect = env.connection.disconnect
  const tab = env.sessions.openSession({ session: 'h1' })!
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, items('first')))
  const Header = (await import('@/shell/MainHeader.vue')).default
  const mountHeader = () => header = mount(Header, { attachTo: document.body, global: {
    stubs: { HeaderMenu: { template: '<div><slot /></div>' }, HeaderStatus: true },
  } })
  const w = mountHeader()
  const socket = env.sock()
  const count = () => socket.methods().filter(m => m === method).length
  const toggle = () => w.get(button).trigger('click')
  const patch = (revision: number, bindingEpoch = 0) => socket.event(Events.SessionPatch, {
    session: 'h1', revision, meta: meta('h1', { bindingEpoch }),
  })
  const invalidate = () => socket.event('plugins.summaryChanged', {})
  return { ...env, w, mountHeader, tab, socket, count, toggle, patch, invalidate }
}

describe('session Summary', () => {
  it('shows built-in subtasks without plugins and opens only the selected session', async () => {
    const { socket, sessions, tab, w, count, toggle, pending, reply } = await setup(null)
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', { logicalId: 'parent' }) })
    await flush()
    expect(pending(Methods.SessionsList)).toBeUndefined()
    await toggle()
    expect(pending(Methods.SessionsList)?.params).toEqual({ delegatedBy: 'parent', omitArchived: true, indexed: true, limit: 200 })
    const child = { logicalId: 'child', delegatedBy: 'parent', indexName: 'Review changes', nativeName: '', title: 'Review changes', cwd: '/p', lastDispatch: 'completed' }
    await reply(Methods.SessionsList, { sessions: [child] })
    expect(count()).toBe(0)
    expect(panel()?.textContent).toContain('Subtasks1')
    expect(panel()?.textContent).toContain('Completed')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    folds()[0].click()
    await nextTick()
    expect(panel()?.textContent).not.toContain(child.title)
    folds()[0].click()
    await nextTick()
    tab.draft = 'keep my draft'
    sessions.sessionViewport(tab).scrollTop = 125
    panel()!.querySelector<HTMLButtonElement>('[data-testid="subtask"]')!.click()
    expect(pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'child' })
    await reply(Methods.SessionOpen, { session: { ...child, session: 'h2' } })
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], child))
    expect(panel()).toBeNull()
    expect(pending(Methods.SessionsList)).toBeUndefined()
    await w.get('[data-testid="back-to-parent"]').trigger('click')
    expect(pending(Methods.SessionsList)?.params).toMatchObject({ delegatedBy: 'parent', omitArchived: true })
    await reply(Methods.SessionsList, { sessions: [child] })
    expect(panel()?.textContent).toContain(child.title)
    expect(sessions.activeTab.value).toBe(tab)
    expect(tab.draft).toBe('keep my draft')
    expect(sessions.sessionViewport(tab).scrollTop).toBe(125)
  })

  it('restarts automatic subtask paging only once per refresh when membership keeps changing', async () => {
    const { socket, toggle, pending, reply, fail } = await setup(null)
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', { logicalId: 'parent' }) })
    await flush()
    await toggle()
    const list = Methods.SessionsList
    const child = { logicalId: 'child', delegatedBy: 'parent', title: 'Review changes', cwd: '/p' }
    for (const next of ['first', 'second']) {
      expect(pending(list)?.params).toEqual({ delegatedBy: 'parent', omitArchived: true, indexed: true, limit: 200 })
      await reply(list, { sessions: [child], next })
      expect(pending(list)?.params).toMatchObject({ cursor: next })
      await fail(list, 'unavailable', 'list_changed')
    }
    expect(pending(list)).toBeUndefined()
    expect(panel()?.textContent).toContain(child.title)
    expect(panel()?.textContent).toContain('Could not load subtasks')
    panel()!.querySelector<HTMLButtonElement>('[role="alert"] button')!.click()
    await flush()
    expect(pending(list)?.params).not.toHaveProperty('cursor')
    await reply(list, { sessions: [child], next: 'third' })
    expect(pending(list)?.params).toMatchObject({ cursor: 'third' })
    await fail(list, 'unavailable', 'list_changed')
    expect(pending(list)?.params).not.toHaveProperty('cursor')
    await reply(list, { sessions: [child] })
    expect(panel()?.textContent).not.toContain('Could not load subtasks')
    expect(pending(list)).toBeUndefined()
  })

  it('keeps first delegation order across live updates, pagination and refresh', async () => {
    const { socket, toggle, reply } = await setup(null)
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', { logicalId: 'parent' }) })
    await flush()
    await toggle()
    const child = (logicalId: string, delegatedAt: number) =>
      ({ logicalId, delegatedAt, delegatedBy: 'parent', title: logicalId })
    const first = child('Z', 10), middle = child('A', 20), last = child('B', 20)
    const rows = () => Array.from(panel()!.querySelectorAll('[data-testid="subtask"]'), el => el.textContent)
    await reply(Methods.SessionsList, { sessions: [last], next: 'older' })
    await reply(Methods.SessionsList, { sessions: [first] })
    socket.event(Events.SessionsLive, { sessions: [{ ...middle, session: 'ha', status: 'working' }] })
    await flush()
    expect(rows()).toEqual(['ZPending', 'ARunning', 'BPending'])

    socket.event(Events.SessionsChanged, {})
    await flush()
    await reply(Methods.SessionsList, { sessions: [{ ...first, lastUserAt: 30 }], next: 'updated' })
    expect(rows()).toEqual(['ZPending', 'ARunning', 'BPending'])
    await reply(Methods.SessionsList, { sessions: [last, { ...middle, lastDispatch: 'completed' }] })
    socket.event(Events.SessionsLive, { sessions: [] })
    await flush()
    expect(rows()).toEqual(['ZPending', 'ACompleted', 'BPending'])
  })

  it('combines plugins with direct paginated children, using live status but not idle as success', async () => {
    const { socket, toggle, pending, reply, count } = await setup()
    const child = (logicalId: string, title: string, lastDispatch?: string) =>
      ({ logicalId, indexName: title, nativeName: '', title, lastDispatch, delegatedBy: 'parent', cwd: '/checkout', source: 'model-id' })
    const running = child('a', 'Build', 'completed')
    const waiting = child('b', 'Review', 'failed')
    const idle = child('c', 'Tests')
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', { logicalId: 'parent', title: 'Main' }) })
    await flush()
    expect(pending(Methods.SessionsList)).toBeUndefined()
    await toggle()
    await reply(method, result('Plugin summary'))
    await reply(Methods.SessionsList, { sessions: [running, waiting], next: 'next' })
    expect(pending(Methods.SessionsList)?.params).toEqual({ delegatedBy: 'parent', omitArchived: true, indexed: true, limit: 200, cursor: 'next' })
    await reply(Methods.SessionsList, { sessions: [
      idle, child('d', 'Lint', 'interrupted'), child('e', 'Check', 'failed'), { ...child('f', 'Other'), delegatedBy: 'not-parent' },
    ] })
    const rows = () => Array.from(panel()!.querySelectorAll('[data-testid="subtask"]'), el => el.textContent)
    socket.event(Events.SessionsLive, { sessions: [
      { ...running, session: 'ha', phase: 'starting', status: 'idle' },
      { ...waiting, session: 'hb', status: 'waiting' },
      { ...idle, session: 'hc', status: 'idle' },
    ] })
    await flush()
    expect(rows()).toEqual(['BuildRunning', 'ReviewWaiting', 'TestsPending', 'LintInterrupted', 'CheckFailed'])
    socket.event(Events.SessionsLive, { sessions: [{ ...running, session: 'ha', status: 'error' }] })
    await flush()
    expect(rows()[0]).toBe('BuildFailed')
    expect(panel()?.textContent).toContain('Plugin summary')
    expect(panel()?.textContent).not.toMatch(/checkout|model-id|not-parent/)
    expect(count()).toBe(1)
    expect(pending(Methods.SessionsList)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await toggle()
    expect(pending(Methods.SessionAbort)).toBeUndefined()
  })

  it('hides empty groups, coalesces terminal updates and rediscovers children after reconnect', async () => {
    const { socket, sock, connection, toggle, reply, w, pending } = await setup(null)
    const parent = { logicalId: 'parent', indexName: 'Main', nativeName: '', title: 'Main' }
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', parent) })
    await flush()
    await toggle()
    await reply(Methods.SessionsList, { sessions: [] })
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()!.querySelector('section')).toBeNull()
    const child = { logicalId: 'task', delegatedBy: 'parent', indexName: 'Test', nativeName: '', title: 'Test' }
    socket.event(Events.SessionsLive, { sessions: [{ ...child, session: 'ht', status: 'working' }] })
    await flush()
    expect(panel()?.textContent).toContain('Running')
    socket.event(Events.SessionsLive, { sessions: [{ ...child, session: 'ht', status: 'idle' }] })
    for (let i = 0; i < 4; i++) socket.event(Events.SessionsChanged, {})
    await nextTick()
    expect(panel()?.textContent).toContain('Pending')
    await reply(Methods.SessionsList, { sessions: [{ ...child, lastDispatch: 'completed' }] })
    expect(panel()?.textContent).toContain('Completed')
    expect(socket.methods().filter(m => m === Methods.SessionsList)).toHaveLength(2)
    socket.drop()
    await flush()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()?.textContent).not.toContain('Completed')
    connection.retryNow()
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info())
    await flush()
    await reply(Methods.SessionsLive, { sessions: [] })
    await reply(Methods.SessionOpen, { session: { ...parent, session: 'h3' } })
    await reply(Methods.SessionSubscribe, snapshot('h3', 2, [], parent))
    expect(pending(Methods.SessionsList)?.params).toMatchObject({ delegatedBy: parent.logicalId, omitArchived: true })
    await reply(Methods.SessionsList, { sessions: [{ ...child, lastDispatch: 'interrupted' }] })
    expect(w.get(button).attributes('aria-expanded')).toBe('true')
    expect(panel()?.textContent).toContain('Interrupted')
    expect(panel()?.textContent).not.toContain('Completed')
  })

  it('omits archived idle live subtasks while keeping active, waiting, pending and unarchived ones', async () => {
    const { socket, toggle, pending, reply } = await setup(null)
    const { childWork } = await import('@/stores/active')
    const { daemon } = await import('@/stores/daemon')
    const child = (logicalId: string, title: string, extra: Record<string, unknown> = {}) =>
      ({ logicalId, delegatedBy: 'parent', indexName: title, nativeName: '', title, cwd: '/p', ...extra })
    socket.event(Events.SessionPatch, { session: 'h1', revision: 2, meta: meta('h1', { logicalId: 'parent', title: 'Main' }) })
    await flush()
    await toggle()
    expect(pending(Methods.SessionsList)?.params).toEqual({ delegatedBy: 'parent', omitArchived: true, indexed: true, limit: 200 })
    await reply(Methods.SessionsList, { sessions: [
      child('done', 'Visible done', { delegatedAt: 1, lastDispatch: 'completed' }),
      child('pending', 'Pending archived', { delegatedAt: 2 }),
    ] })
    const rows = () => Array.from(panel()!.querySelectorAll('[data-testid="subtask"]'), el => el.textContent)
    socket.event(Events.SessionsLive, { sessions: [
      child('pending', 'Pending archived', { session: 'hp', hidden: true, phase: 'live', status: 'idle' }),
      child('arch-idle', 'Idle archived', { session: 'hi', hidden: true, phase: 'live', status: 'idle' }),
      child('arch-err', 'Failed archived', { session: 'he', hidden: true, phase: 'failed', status: 'error' }),
      child('arch-start', 'Starting archived', { delegatedAt: 3, session: 'hs', hidden: true, phase: 'starting', status: 'idle' }),
      child('arch-work', 'Working archived', { delegatedAt: 4, session: 'hw', hidden: true, phase: 'live', status: 'working' }),
      child('arch-wait', 'Waiting archived', { delegatedAt: 5, session: 'hq', hidden: true, phase: 'live', status: 'waiting' }),
      child('live-idle', 'Unarchived idle', { delegatedAt: 6, session: 'hu', hidden: false, phase: 'live', status: 'idle' }),
    ] })
    await flush()
    expect(rows()).toEqual([
      'Visible doneCompleted',
      'Pending archivedPending',
      'Starting archivedRunning',
      'Working archivedRunning',
      'Waiting archivedWaiting',
      'Unarchived idlePending',
    ])
    expect(childWork(daemon.live).get('parent')?.logicalId).toBe('arch-wait')
    socket.event(Events.SessionsLive, { sessions: [
      child('arch-idle', 'Idle archived', { session: 'hi', hidden: true, phase: 'live', status: 'idle' }),
      child('arch-start', 'Starting archived', { session: 'hs', hidden: true, phase: 'live', status: 'idle' }),
      child('arch-work', 'Working archived', { session: 'hw', hidden: true, phase: 'live', status: 'idle' }),
      child('arch-wait', 'Waiting archived', { session: 'hq', hidden: true, phase: 'live', status: 'idle' }),
    ] })
    socket.event(Events.SessionsChanged, {})
    await flush()
    expect(pending(Methods.SessionsList)?.params).toEqual({ delegatedBy: 'parent', omitArchived: true, indexed: true, limit: 200 })
    await reply(Methods.SessionsList, { sessions: [] })
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()!.querySelector('section')).toBeNull()
  })

  it('keeps the button on drafts and empty sessions and ignores invalid registrations', async () => {
    const { w, socket, count, sessions, tab, invalidate, toggle } = await setup(null)
    await toggle()
    expect(panel()?.textContent).toContain('No summary for this session')
    socket.event(Events.PluginsChanged, { summaries: [null,
      { ...summary, id: 'bad' }, { ...summary, id: 'a.Bad' }, { ...summary, title: ' ' }] })
    invalidate()
    await flush()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(count()).toBe(0)
    await toggle()
    socket.event(Events.PluginsChanged, { summaries: [summary, { ...summary, id: 'other.notes' }] })
    await flush()
    expect(w.findAll(button)).toHaveLength(1)
    expect((await import('@/stores/pluginSummaries')).pluginSummaries.value.size).toBe(2)
    sessions.newDraft()
    await nextTick()
    expect(w.find(button).exists()).toBe(true)
    sessions.activate(tab.id)
    tab.snapshot = snapshot('h1', 2, [])
    await nextTick()
    expect(w.find(button).exists()).toBe(true)
    tab.actionVersions = null // Retained ready snapshot, subscription not yet replaced.
    await toggle()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(count()).toBe(0)
  })

  it('omits draft placeholders when an existing session fails to subscribe', async () => {
    const { sessions, fail, toggle, count } = await setup([countedSummary])
    sessions.openSession({ session: 'h2' })
    await fail(Methods.SessionSubscribe, 'internal')
    await toggle()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()!.querySelector('section')).toBeNull()
    expect(count()).toBe(0)
  })

  it('renders a draft locally and starts reading when that tab subscribes, even without messages', async () => {
    const queue = { id: 'garden.queue', title: '  Seeds\n', emptyText: ' **No <img>** ', countRows: true }
    const { sessions, tab, socket, toggle, count, invalidate, reply, pending } = await setup([
      queue, { ...queue, title: 'Duplicate' }, { ...summary, emptyText: 123 },
      { ...summary, id: 'garden.info', title: 'Info', emptyText: 'None', countRows: 'true' },
    ])
    const draft = sessions.newDraft('/garden')
    await nextTick()
    const before = socket.methods()
    await toggle()
    invalidate()
    await flush()
    expect(socket.methods()).toEqual(before)
    expect(draft.session).toBeFalsy()
    expect(Array.from(panel()!.querySelectorAll('h3'), el => el.textContent)).toEqual(['Seeds0', 'Info'])
    expect(panel()!.querySelector('p')?.textContent).toBe('**No <img>**')
    expect(panel()!.querySelector('img')).toBeNull()
    folds()[0].click()
    await nextTick()
    expect(sessions.newDraft('/another')).toBe(draft)
    await nextTick()
    expect(expanded()).toEqual([false, true])
    sessions.activate(tab.id)
    await nextTick()
    expect(panel()).toBeNull()
    await toggle()
    await reply(method, { revision: 1, cards: [] })
    expect(expanded()).toEqual([true, true])
    sessions.activate(draft.id)
    await nextTick()
    expect(expanded()).toEqual([false, true])
    draft.logicalId = 'garden'
    draft.session = 'h2'
    void sessions.resubscribe(draft)
    await nextTick()
    expect(panel()?.textContent).toContain('None')
    expect(count()).toBe(1)
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'garden', bindingEpoch: 3 }))
    expect(pending(method)?.params).toEqual({ session: 'h2', bindingEpoch: 3 })
    expect(panel()?.textContent).toContain('Loading')
    expect(panel()?.textContent).not.toContain('None')
    await reply(method, { revision: 1, cards: [] })
    expect(panel()?.textContent).toContain('None')
    expect(expanded()).toEqual([false, true])
    expect(count()).toBe(2)
  })

  it('binds draft choices to the first logical session even if it is promoted in the background', async () => {
    const { sessions, tab, toggle, reply, count } = await setup([{ ...summary, emptyText: 'Not started' }])
    const draft = sessions.newDraft('/garden')
    await nextTick()
    await toggle()
    folds()[0].click()
    await nextTick()
    sessions.activate(tab.id)
    draft.logicalId = 'garden'
    draft.session = 'h2'
    void sessions.resubscribe(draft)
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'garden' }))
    sessions.closeSession(draft.id)
    sessions.openSession({ session: 'h3', logicalId: 'garden' })
    await nextTick()
    expect(count()).toBe(0)
    expect(panel()).not.toBeNull()
    await reply(Methods.SessionSubscribe, snapshot('h3', 1, [], { logicalId: 'garden' }))
    await reply(method, result('reopened'))
    expect(expanded()).toEqual([false])
  })

  it('merges by registration order and keeps the same fold when a placeholder becomes a counted list', async () => {
    const queue = { id: 'garden.queue', title: 'Seeds', emptyText: 'Nothing here', countRows: true }
    const notes = { ...queue, id: 'garden.notes', title: 'Notes', emptyText: 'Blank', countRows: false }
    const { toggle, reply, invalidate } = await setup([queue, summary, notes, { ...summary, id: 'other.hidden' }])
    vi.useFakeTimers()
    await toggle()
    const titles = () => Array.from(panel()!.querySelectorAll('h3'), el => el.textContent)
    const fold = () => panel()!.querySelector<HTMLButtonElement>('section button[aria-expanded]')!
    const cards = [{ ...card('ready'), id: notes.id, title: 'Journal' }, card('next')]
    await reply(method, { revision: 1, cards: [...cards, { id: queue.id, title: 'Invalid', blocks: [] }] })
    expect(titles()).toEqual(['Seeds0', 'Plan', 'Journal'])
    expect(panel()?.textContent).toContain('Nothing here')
    expect(panel()?.textContent).not.toContain('Blank')
    fold().click()
    await nextTick()
    expect(panel()?.textContent).not.toContain('Nothing here')
    expect(panel()?.textContent).toContain('ready')
    for (const omitted of [0, 3]) {
      invalidate()
      await vi.advanceTimersByTimeAsync(500)
      const rows = [{ marker: [{ text: '✓' }], spans: [{ text: 'Bean' }] }]
      await reply(method, { revision: 1, cards: [...cards, {
        id: queue.id, title: 'Sown', blocks: [{ kind: 'list', rows, omitted }],
      }] })
      expect(titles()).toEqual(['Sown' + (1 + omitted), 'Plan', 'Journal'])
      expect(fold().getAttribute('aria-expanded')).toBe('false')
      expect(panel()?.textContent).not.toContain('Bean')
    }
    fold().click()
    await nextTick()
    expect(panel()?.textContent).toContain('Bean')
  })

  it('reads only when open and closes only on the summary button, not on outside presses or Escape', async () => {
    const notes = { id: 'notes.current', title: 'Notes' }
    const { w, reply, pending, count, toggle, invalidate, patch } = await setup([summary, notes])
    expect(count()).toBe(0)
    await toggle()
    expect(pending(method)?.params).toEqual({ session: 'h1', bindingEpoch: 0 })
    expect(w.get(button).attributes('aria-expanded')).toBe('true')
    expect(panel()?.textContent).toContain('Loading')
    await reply(method, { revision: 1, cards: [
      { ...card(''), blocks: [{ kind: 'list', rows: [{ spans: [{ text: 'step <img>' }], action: { id: 'go', label: 'Go' } }] }] },
      { ...card('next steps'), id: notes.id, title: notes.title },
      { ...card('unknown'), id: 'other.notes' },
    ] })
    expect(Array.from(panel()!.querySelectorAll('h3'), el => el.textContent)).toEqual(['Plan', 'Notes'])
    const { language } = await import('@/lib/i18n')
    for (const [locale, label] of [['zh', '摘要'], ['en', 'Summary']] as const) {
      language.value = locale
      await nextTick()
      expect(panel()!.getAttribute('role')).toBe('region')
      expect(panel()!.getAttribute('aria-label')).toBe(label)
      expect(w.get(button).attributes('aria-label')).toBe(label)
      expect(w.get(button).attributes('title')).toBe(label)
      expect(panel()!.textContent?.trim()).toMatch(/^Plan/)
      expect(panel()!.querySelector('h2')).toBeNull()
    }
    expect(panel()?.textContent).toContain('next steps')
    expect(panel()?.textContent).toContain('step <img>')
    expect(panel()?.textContent).not.toContain('unknown')
    expect(panel()!.querySelector('img,button:not([aria-expanded])')).toBeNull()
    expect(panel()!.querySelectorAll('button[aria-expanded=true]')).toHaveLength(2)
    expect(document.activeElement).toBe(panel())
    panel()!.dispatchEvent(new MouseEvent('mouseleave'))
    await nextTick()
    expect(panel()).not.toBeNull()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(panel()).not.toBeNull()
    expect(document.activeElement).toBe(panel())
    expect(w.find('[data-testid="summary-pin"]').exists()).toBe(false)
    await outsidePress()
    expect(panel()?.textContent).toContain('next steps')
    expect(count()).toBe(1)
    await toggle()
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(w.get(button).element)
    await toggle()
    expect(panel()?.textContent).not.toContain('step')
    await toggle()
    expect(panel()).toBeNull()
    await reply(method, result('late'))
    patch(2)
    invalidate()
    await flush()
    expect(panel()).toBeNull()
    expect(count()).toBe(2)
  })

  it('restores each session’s open state and folds without reusing stale cards', async () => {
    const notes = { id: 'notes.current', title: 'Notes', emptyText: 'Blank' }
    const { sessions, tab, toggle, reply, count, pending, w } = await setup([{ ...summary, emptyText: 'Not started' }, notes])
    vi.useFakeTimers()
    await toggle()
    await reply(method, result('first summary'))
    await outsidePress()
    expect(panel()?.textContent).toContain('first summary')
    await vi.advanceTimersByTimeAsync(500)
    expect(count()).toBe(1)
    folds()[0].click()
    await nextTick()
    expect(expanded()).toEqual([false, true])

    sessions.newDraft('/other')
    await nextTick()
    expect(panel()).toBeNull()
    const other = sessions.openSession({ session: 'h2' })!
    await nextTick()
    expect(w.find(button).exists()).toBe(true)
    expect(panel()).toBeNull()
    expect(count()).toBe(1)
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, items('second'), { bindingEpoch: 7 }))
    expect(panel()).toBeNull()
    expect(count()).toBe(1)
    await toggle()
    expect(pending(method)?.params).toEqual({ session: 'h2', bindingEpoch: 7 })
    expect(panel()?.textContent).toContain('Loading')
    await reply(method, result('second summary'))
    expect(expanded()).toEqual([true, true])
    folds()[1].click()
    await outsidePress()
    expect(expanded()).toEqual([true, false])
    await toggle()
    expect(panel()).toBeNull()
    await toggle()
    sessions.activate(tab.id)
    await nextTick()
    expect(count()).toBe(4)
    expect(panel()?.textContent).not.toContain('first summary')
    await reply(method, result('stale second summary'))
    expect(panel()?.textContent).toContain('Loading')
    expect(panel()?.textContent).not.toContain('stale second summary')
    const fresh = await reply(method, result('fresh first summary'))
    expect(fresh.params).toEqual({ session: 'h1', bindingEpoch: 0 })
    expect(expanded()).toEqual([false, true])
    folds()[0].click()
    await nextTick()
    expect(panel()?.textContent).toContain('fresh first summary')
    sessions.activate(other.id)
    await nextTick()
    expect(panel()?.textContent).toContain('Loading')
    expect(count()).toBe(5)
    await reply(method, result('second again'))
    expect(expanded()).toEqual([true, false])
  })

  it('ignores updates after closing and restores folds with fresh content on reopen', async () => {
    const { w, toggle, reply, patch, invalidate, count, socket } = await setup()
    vi.useFakeTimers()
    await toggle()
    await reply(method, result('first'))
    folds()[0].click()
    await nextTick()
    patch(2)
    await vi.advanceTimersByTimeAsync(500)
    await toggle()
    expect(panel()).toBeNull()
    expect(w.get(button).attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(w.get(button).element)
    await reply(method, result('hidden', 2))
    patch(3, 7)
    invalidate()
    socket.event(Events.PluginsChanged, {})
    await vi.advanceTimersByTimeAsync(500)
    expect(panel()).toBeNull()
    expect(count()).toBe(2)
    await toggle()
    expect(document.activeElement).toBe(panel())
    expect(panel()?.textContent).toContain('Loading')
    await reply(method, result('fresh', 3))
    await outsidePress()
    expect(expanded()).toEqual([false])
    folds()[0].click()
    await nextTick()
    expect(panel()?.textContent).toContain('fresh')
  })

  it('keeps choices across close/reopen by logical ID, not across daemons', async () => {
    const { sessions, tab, toggle, reply, count, connection, sock, pending } = await setup([countedSummary])
    tab.logicalId = 'A'
    await toggle()
    await reply(method, result('original'))
    folds()[0].click()
    await nextTick()
    sessions.closeSession(tab.id)
    await nextTick()
    expect(panel()).toBeNull()
    const reopened = sessions.openSession({ session: 'h2', logicalId: 'A' })!
    expect(reopened.id).not.toBe(tab.id)
    await nextTick()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()!.querySelector('section')).toBeNull()
    expect(count()).toBe(1)
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'A' }))
    await reply(method, result('reopened'))
    expect(expanded()).toEqual([false])

    await startTestDaemon(connection, sock, { pluginSummaries: [summary] }, 'ws://127.0.0.1:9876/ws')
    await reply(Methods.SessionsLive, { sessions: [] })
    await reply(Methods.ProjectsList, { projects: [] })
    sessions.openSession({ session: 'h2', logicalId: 'A' })
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'A' }))
    expect(panel()).toBeNull()
    expect(pending(method)).toBeUndefined()
    await toggle()
    await reply(method, result('another daemon'))
    expect(expanded()).toEqual([true])
  })

  it('restores the open state on remount only until the summary trigger closes it', async () => {
    const { w, mountHeader, toggle, reply, count } = await setup()
    const { loadPref, savePref } = await import('@/stores/prefs')
    await toggle()
    await reply(method, result('original'))
    expect(loadPref('summaryPinned', null)).toBeNull()
    w.unmount()
    const restored = mountHeader()
    await flush()
    expect(count()).toBe(2)
    await reply(method, result('restored'))
    expect(loadPref('summaryPinned', null)).toBeNull()
    expect(panel()?.textContent).toContain('restored')
    await outsidePress()
    expect(panel()?.textContent).toContain('restored')
    await restored.get(button).trigger('click')
    expect(panel()).toBeNull()
    expect(count()).toBe(2)
    restored.unmount()
    savePref('summaryPinned', true) // obsolete global choice
    mountHeader()
    await flush()
    expect(panel()).toBeNull()
    expect(count()).toBe(2)
  })

  it('updates checklist progress while folded, without actions and retains folds on reopen', async () => {
    const notes = { id: 'notes.current', title: 'Review' }
    const { toggle, reply, socket, patch } = await setup([notes])
    vi.useFakeTimers()
    const checklist = (revision: number, title: string, second: string) => ({ revision, cards: [{
      id: notes.id, title, text: '', blocks: [{ kind: 'list', rows: [
        { marker: [{ text: '✓' }], spans: [{ text: 'First' }] },
        { marker: [{ text: second }], spans: [{ text: 'Second' }] },
        { marker: [{ text: '☐' }], spans: [{ text: 'Third' }] },
      ] }],
    }] })
    await toggle()
    await reply(method, checklist(1, 'Review', '[loading]'))
    const fold = () => panel()!.querySelector<HTMLButtonElement>('section button[aria-expanded]')!
    const heading = () => panel()!.querySelector('section :is(h2,h3)')!
    expect(heading().textContent).toBe('Review1/3')
    expect(fold().getAttribute('aria-label')).toContain('Review')
    expect(fold().textContent).toBe('')
    expect(fold().getAttribute('aria-expanded')).toBe('true')
    expect(panel()!.querySelectorAll('li')).toHaveLength(3)
    expect(panel()!.querySelector('li button, input, [role=checkbox]')).toBeNull()
    patch(2)
    await vi.advanceTimersByTimeAsync(500)
    await reply(method, checklist(2, 'Updated', '✓'))
    expect(heading().textContent).toBe('Updated2/3')
    expect(panel()!.querySelector('[data-display-loading]')).toBeNull()
    const before = socket.methods()
    panel()!.querySelector('li')!.click()
    fold().click()
    await nextTick()
    expect(panel()!.querySelector('li')).toBeNull()
    expect(socket.methods()).toEqual(before)
    patch(3)
    await vi.advanceTimersByTimeAsync(500)
    const refreshed = checklist(3, 'Revised', '☐')
    await reply(method, refreshed)
    expect(heading().textContent).toBe('Revised1/3')
    expect(fold().getAttribute('aria-expanded')).toBe('false')
    expect(panel()!.querySelector('li')).toBeNull()
    await toggle()
    await toggle()
    await reply(method, refreshed)
    expect(fold().getAttribute('aria-expanded')).toBe('false')
    expect(panel()!.querySelector('li')).toBeNull()
    fold().click()
    await nextTick()
    expect(fold().getAttribute('aria-expanded')).toBe('true')
    expect(panel()!.querySelectorAll('li')).toHaveLength(3)
  })

  it('does not count an omitted tail, empty list or only part of a summary', async () => {
    const { toggle, reply } = await setup()
    const list = { kind: 'list', rows: [{ marker: [{ text: '☐' }], spans: [{ text: 'Task' }] }] }
    for (const blocks of [[{ ...list, omitted: 3 }], [{ kind: 'list', rows: [] }], [list, { kind: 'text', text: 'More' }]]) {
      await toggle()
      await reply(method, { revision: 1, cards: [{ ...card(''), blocks }] })
      expect(panel()!.querySelector('section :is(h2,h3)')?.textContent).toBe('Plan')
      expect(panel()!.querySelector('section button[aria-expanded=true]')).not.toBeNull()
      if ('omitted' in blocks[0]) expect(panel()!.textContent).toContain('3 omitted')
      await toggle()
    }
  })

  it('uses composer Escape for completion then the busy run without dismissing Summary', async () => {
    const { tab, toggle, reply, socket } = await setup()
    tab.snapshot = snapshot('h1', 2, items('first'), { busy: true, status: 'working' })
    const Composer = (await import('@/features/composer/Composer.vue')).default
    const composer = mount(Composer, { props: { tab }, attachTo: document.body })
    try {
      await toggle()
      await reply(method, result('working', 2))
      const input = composer.get('textarea')
      input.element.focus()
      const start = socket.sent.length
      const requests = () => socket.sent.slice(start).map(({ method, params }) => ({ method, params }))
      await input.setValue('@a')
      await input.trigger('keyup')
      const completion = '[data-testid="completion"]'
      expect(composer.find(completion).exists()).toBe(true)
      await input.trigger('keydown', { key: 'Escape' })
      expect(composer.find(completion).exists()).toBe(false)
      expect(panel()).not.toBeNull()
      expect(requests()).toEqual([])
      await input.trigger('keydown', { key: 'Escape' })
      await flush()
      expect.soft(requests()).toEqual([{ method: Methods.SessionAbort, params: { session: 'h1' } }])
      expect(panel()).not.toBeNull()
      expect(document.activeElement).toBe(input.element)
    } finally {
      composer.unmount()
    }
  })

  it('offers retry and replaces failures with the localized empty state', async () => {
    const { toggle, reply, fail } = await setup()
    const { language } = await import('@/lib/i18n')
    language.value = 'zh'
    await toggle()
    await fail(method, 'internal', undefined, 'private details')
    expect(panel()?.textContent).not.toContain('private details')
    const retry = panel()!.querySelector<HTMLButtonElement>('[role=alert] button')!
    expect(retry.textContent).toContain('重试')
    retry.click()
    await reply(method, { revision: 1, cards: [] })
    expect(panel()?.textContent).toContain('当前会话暂无摘要')
  })

  it('coalesces patches and invalidations into one trailing read without starving a stream', async () => {
    const { toggle, count, reply, patch, invalidate, socket } = await setup()
    vi.useFakeTimers()
    await toggle()
    for (let i = 2; i <= 10; i++) { patch(i); invalidate() }
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(1)
    await reply(method, result('first read'))
    expect(panel()?.textContent).toContain('first read')
    await vi.advanceTimersByTimeAsync(500)
    expect(count()).toBe(2)
    await reply(method, result('caught up', 10))
    socket.event(Events.SessionPatch, { session: 'background', revision: 2 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(2)
    invalidate()
    await flush()
    expect(count()).toBe(3)
    await reply(method, result('plugin change', 10))
    for (let i = 11; i <= 20; i++) {
      patch(i)
      await vi.advanceTimersByTimeAsync(50)
    }
    expect(count()).toBe(4)
    await toggle()
    await reply(method, result('too late', 19))
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(4)
  })

  it('drops the previous plugin generation even when reloaded with the same id', async () => {
    const { toggle, socket, count, reply, invalidate, w } = await setup()
    vi.useFakeTimers()
    await toggle()
    await reply(method, result('old card'))
    invalidate()
    await vi.advanceTimersByTimeAsync(500)
    socket.event(Events.PluginsChanged, {}) // unchanged registrations, new renderer
    await nextTick()
    expect(panel()?.textContent).not.toContain('old card')
    await reply(method, result('stale reply'))
    expect(panel()?.textContent).not.toContain('stale reply')
    await vi.advanceTimersByTimeAsync(500)
    expect(count()).toBe(3)
    await reply(method, result('new card'))
    expect(panel()?.textContent).toContain('new card')
    socket.event(Events.PluginsChanged, { summaries: [] })
    await nextTick()
    expect(w.get(button).attributes('aria-expanded')).toBe('true')
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()?.textContent).not.toContain('new card')
  })

  it('closes on a logicalId patch with the same handle and epoch and ignores a late reply', async () => {
    const { socket, toggle, tab, pending, count } = await setup()
    const identify = (revision: number, logicalId: string) => socket.event(Events.SessionPatch, {
      session: 'h1', revision, meta: meta('h1', { logicalId, bindingEpoch: 0 }),
    })
    identify(2, 'A')
    await toggle()
    const old = pending(method)!
    identify(3, 'B')
    await nextTick()
    expect(tab.logicalId).toBe('B')
    expect(panel()).toBeNull()
    expect(count()).toBe(1)
    await toggle()
    expect(count()).toBe(2)
    const current = socket.sent.filter(f => f.method === method)[1]
    socket.reply(current.id!, result('current card', 3))
    await flush(10)
    socket.reply(old.id!, result('old card', 2))
    await flush(10)
    expect(panel()?.textContent).toContain('current card')
    expect(panel()?.textContent).not.toContain('old card')
  })

  it('reads another subscribed tab immediately and keeps its trailing read when the old request finishes', async () => {
    const { sessions, tab, toggle, reply, count, invalidate } = await setup()
    const other = sessions.openSession({ session: 'h2' })!
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, items('second')))
    sessions.activate(tab.id)
    await nextTick()
    vi.useFakeTimers()
    await toggle()
    sessions.activate(other.id)
    await nextTick()
    expect(panel()).toBeNull()
    await toggle()
    expect(count()).toBe(2)
    invalidate()
    await vi.advanceTimersByTimeAsync(500)
    await reply(method, result('old tab'))
    expect(panel()?.textContent).not.toContain('old tab')
    expect(count()).toBe(2)
    const current = await reply(method, result('new tab'))
    expect(current.params).toEqual({ session: 'h2', bindingEpoch: 0 })
    expect(panel()?.textContent).toContain('new tab')
    expect(count()).toBe(3)
    await reply(method, result('caught up'))
    expect(panel()?.textContent).toContain('caught up')
  })

  it('isolates rapid reopen, rebinding, switching, resubscription and disconnect', async () => {
    const { sessions, toggle, reply, patch, pending, tab, count, socket, w, connection } = await setup([countedSummary])
    await toggle()
    await toggle()
    await toggle()
    expect(count()).toBe(1)
    await reply(method, result('closed'))
    expect(panel()?.textContent).not.toContain('closed')
    patch(2, 7)
    await reply(method, result('wrong epoch'))
    expect(panel()?.textContent).not.toContain('wrong epoch')
    expect(panel()?.textContent).toContain('Loading')
    expect(pending(method)?.params).toEqual({ session: 'h1', bindingEpoch: 7 })
    sessions.newDraft('/other')
    await reply(method, result('wrong tab', 2))
    expect(panel()).toBeNull()
    sessions.activate(tab.id)
    await nextTick()
    expect(panel()?.textContent).toContain('Loading')
    void sessions.resubscribe(tab)
    await reply(Methods.SessionSubscribe, snapshot('h1', 2, items('first'), { bindingEpoch: 7 }))
    await reply(method, result('old subscription', 2))
    expect(panel()?.textContent).not.toContain('old subscription')
    expect(panel()?.textContent).toContain('Loading')
    await reply(method, result('before disconnect', 2))
    socket.drop()
    await nextTick()
    // A transient drop keeps the open panel, but not obsolete cards.
    expect(panel()?.textContent).not.toContain('before disconnect')
    const reads = count()
    expect(panel()?.textContent).toContain('No summary for this session')
    expect(panel()!.querySelector('section')).toBeNull()
    expect(count()).toBe(reads)
    connection.disconnect()
    await nextTick()
    expect(panel()).toBeNull()
    expect(w.find(button).exists()).toBe(false)
  })
})
