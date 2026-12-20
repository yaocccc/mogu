import { afterEach, beforeAll, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { markRaw, nextTick } from 'vue'
import InspectorFrame from '@/features/inspector/InspectorFrame.vue'
import { install as plugins } from '@/features/plugins'
import { install as tools } from '@/features/tools'
import { install as subsession } from '@/features/subsession'
import ToolRow from '@/features/transcript/ToolRow.vue'
import { Methods, type DisplayBlock, type Item, type ToolViewResult } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { sessions, type Tab } from '@/stores/sessions'
import { backInspector, closeInspector, ui } from '@/stores/ui'
import { connectTestDaemon, info, loadPageStores, scriptedSockets, snapshot, trackRequests } from './helpers'

beforeAll(() => { tools(); plugins(); subsession() })
afterEach(() => {
  closeInspector()
  sessions.tabs = []
  daemon.info = null
  transport.connection.state = 'idle'
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const row = (key = '0', id = 'grant') => ({ key, action: { id, label: 'Inspect' }, spans: [{ text: 'Task ' + key }] })
const list = (...rows: ReturnType<typeof row>[]): DisplayBlock => ({ kind: 'list', rows })
const item = (...blocks: DisplayBlock[]): Item => ({
  id: 'parent', role: 'tool', toolName: 'custom', toolId: 'call', toolSummary: true,
  display: { plugin: 'example', expanded: true, blocks },
})
const result = (text: string, blocks: DisplayBlock[] = []): ToolViewResult => ({
  open: { container: 'inspector', title: 'Task page', blocks: [{ kind: 'text', text }, ...blocks] },
})
const named = (target = 'grant', session = 's') => [Methods.SessionToolView, { session, bindingEpoch: 0, item: 'parent', target }]
function setup(source = item(list(row()))) {
  const call = vi.spyOn(transport, 'call').mockRejectedValue(new Error('unexpected request'))
  daemon.info = info({})
  transport.connection.state = 'open'
  const snap = (entry: Item, session = 's', bindingEpoch = 0) => markRaw(snapshot(session, 2, [entry], { logicalId: 'L', bindingEpoch, actions: { workerTranscript: true } }))
  sessions.tabs = [{ id: 't', session: 's', logicalId: 'L', phase: 'ready', snapshot: snap(source) } as Tab]
  sessions.activeId = 't'
  const tab = sessions.tabs[0]
  const card = mount(ToolRow, { attachTo: document.body, props: { item: source, tab, session: 's', grouped: false, readonly: false } })
  const frame = mount(InspectorFrame, { attachTo: document.body })
  return { card, frame, call, tab, snap, stop() { frame.unmount(); card.unmount() } }
}

it.each([{ actions: undefined }, { bindingEpoch: undefined }, { readOnly: true }])('keeps cold plugin details but does not offer a recording without a current grant: %j', async loss => {
  const { card, frame, call, tab, stop } = setup()
  try {
    tab.snapshot = markRaw(snapshot('s', 3, tab.snapshot!.items, {
      phase: 'cold', logicalId: 'L', bindingEpoch: 0, actions: { workerTranscript: true }, ...loss,
    }))
    call.mockResolvedValueOnce({ ...result('Summary'), transcript: { kind: 'subsession', task: 7 } })
    await card.get('[data-tool-view-key]').trigger('click')
    await vi.waitFor(() => expect(frame.text()).toContain('Summary'), { timeout: 500 })
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([named()])
  } finally { stop() }
})

it('retires a recording and its old entry on a grant-only patch without closing plugin details', async () => {
  const { card, frame, call, tab, stop } = setup()
  try {
    const items = tab.snapshot!.items
    let resolve!: (v: ReturnType<typeof recording>) => void
    call.mockResolvedValueOnce({ ...result('Summary'), transcript: { kind: 'subsession', task: 7 } })
      .mockImplementationOnce(() => new Promise<ReturnType<typeof recording>>(r => { resolve = r }))
    await card.get('[data-tool-view-key]').trigger('click')
    await vi.waitFor(() => expect(frame.text()).toContain('Summary'), { timeout: 500 })
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    await vi.waitFor(() => expect(call).toHaveBeenCalledTimes(2), { timeout: 500 })
    tab.snapshot = markRaw(snapshot('s', 3, items, { logicalId: 'L', bindingEpoch: 0 }))
    resolve(recording(1, 'private'))
    await nextTick()
    expect(frame.text()).not.toContain('private')
    expect(frame.text()).toContain('Summary')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    tab.snapshot = markRaw(snapshot('s', 4, items, { logicalId: 'L', bindingEpoch: 0, actions: { workerTranscript: true } }))
    await nextTick()
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call).toHaveBeenCalledTimes(2)
  } finally { stop() }
})

it('reads only the named item, requires a second host click and restores each level', async () => {
  const { card, frame, call, stop } = setup()
  try {
    call.mockResolvedValueOnce({ ...result('Summary'), transcript: { kind: 'subsession', task: 7 } })
      .mockResolvedValueOnce({ id: 'rec', revision: 1, items: [{ id: 'a', role: 'assistant', text: 'Recorded' }], ended: true })
    const trigger = card.get('button[data-tool-view-key="0"]')
    expect(trigger.attributes('type')).toBe('button')
    await trigger.trigger('click')
    await vi.waitFor(() => expect(frame.text()).toContain('Summary'), { timeout: 500 })
    expect(call.mock.calls).toEqual([named()])
    const page = frame.get('[data-page]').element
    page.scrollTop = 113
    const button = frame.get('[data-testid="tool-transcript"]')
    await vi.waitFor(() => expect(button.attributes('disabled')).toBeUndefined(), { timeout: 500 })
    await button.trigger('click')
    await vi.waitFor(() => expect(frame.text()).toContain('Recorded'), { timeout: 500 })
    expect(call.mock.calls).toEqual([named(), [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 0, toolId: 'call', task: 7, revision: 0 }]])
    backInspector()
    await vi.waitFor(() => expect(document.activeElement).toBe(button.element), { timeout: 500 })
    expect(page.scrollTop).toBe(113)
    await frame.get('[data-testid="inspector-close"]').trigger('click')
    await nextTick()
    expect(document.activeElement).toBe(trigger.element)
  } finally { stop() }
})

it('supports a keyed button on a summarized tool, with no implicit transcript or item read', async () => {
  const { card, frame, call, stop } = setup({ ...item({ kind: 'button', key: 'report', action: { id: 'report-id', label: 'Read' } }), source: 'pi' })
  try {
    call.mockResolvedValueOnce(result('Report'))
    await card.get('button[data-tool-view-key="report"]').trigger('click')
    await vi.waitFor(() => expect(frame.text()).toContain('Report'), { timeout: 500 })
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([named('report-id')])
  } finally { stop() }
})

it.each(['read-only view', 'missing key', 'duplicate key', 'duplicate target', 'old action'])('leaves %s inert', async kind => {
  const source = item(list(row()))
  const rows = source.display!.blocks![0].rows!
  if (kind === 'missing key') delete rows[0].key
  if (kind === 'duplicate key') rows.push(row('0', 'other'))
  if (kind === 'duplicate target') rows.push(row('1'))
  if (kind === 'old action') { delete rows[0].action; rows[0].open = { kind: 'subsession', task: 0 } }
  const { card, call, stop } = setup(source)
  try {
    if (kind === 'read-only view') await card.setProps({ readonly: true })
    expect(card.get('li').text()).toContain('Task 0')
    expect(card.find('li button').exists()).toBe(false)
    await card.get('li').trigger('click')
    expect(ui.inspector).toHaveLength(0)
    expect(call.mock.calls).toEqual([])
  } finally { stop() }
})

it('coalesces parent changes, discards stale replies and recovers by key after a new subscription', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    let release!: (r: ToolViewResult) => void
    call.mockImplementationOnce(() => new Promise<ToolViewResult>(resolve => { release = resolve }))
      .mockResolvedValueOnce(result('Current')).mockResolvedValueOnce(result('Restored'))
    await card.get('[data-tool-view-key]').trigger('click')
    for (const id of ['b', 'c', 'latest']) tab.snapshot = snap(item(list(row('1', 'wrong'), row('0', id))))
    await vi.advanceTimersByTimeAsync(1000)
    expect(call.mock.calls).toEqual([named()])
    release({ ...result('Expired'), transcript: { kind: 'subsession', task: 1 } })
    await vi.advanceTimersByTimeAsync(1000)
    expect(frame.text()).toContain('Current')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    tab.snapshot = markRaw({ ...tab.snapshot!, revision: 4 })
    await vi.advanceTimersByTimeAsync(1000)
    transport.connection.state = 'reconnecting'
    transport.connection.generation++
    transport.connection.state = 'open'
    tab.phase = 'opening'; tab.session = ''
    await vi.advanceTimersByTimeAsync(1000)
    expect(call.mock.calls).toEqual([named(), named('latest')])
    tab.session = 'new'; tab.phase = 'subscribing'
    tab.snapshot = snap(item(list(row('0', 'fresh'))), 'new')
    tab.phase = 'ready'
    await vi.advanceTimersByTimeAsync(1000)
    expect(frame.text()).toContain('Restored')
    expect(call.mock.calls).toEqual([named(), named('latest'), named('fresh', 'new')])
    // Reopening once must not authorize later handle changes in this generation.
    tab.phase = 'subscribing'
    tab.session = 'other'
    tab.snapshot = snap(item(list(row('0', 'fresh'))), 'other')
    tab.phase = 'ready'
    await vi.advanceTimersByTimeAsync(500)
    expect(call.mock.calls).toEqual([named(), named('latest'), named('fresh', 'new')])
    expect(ui.inspector).toHaveLength(0)
  } finally { stop() }
})

it('shows slow replies during continuous same-target patches and keeps the recording reachable', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    let release!: (r: ToolViewResult) => void
    const read = () => new Promise<ToolViewResult>(resolve => { release = resolve })
    const view = (text: string) => ({ ...result(text), transcript: { kind: 'subsession' as const, task: 7 } })
    call.mockImplementationOnce(read).mockImplementationOnce(read).mockImplementationOnce(read)
      .mockResolvedValueOnce({ id: 'rec', revision: 3, items: [], ended: true })
    await card.get('[data-tool-view-key]').trigger('click')
    const patch = async () => {
      await vi.advanceTimersByTimeAsync(100)
      tab.snapshot = snap(item(list(row())))
    }
    for (let i = 0; i < 4; i++) await patch()
    expect(call.mock.calls).toEqual([named()])
    release(view('First'))
    await vi.advanceTimersByTimeAsync(0)
    expect(frame.text()).toContain('First')
    expect(call.mock.calls).toEqual([named(), named()])
    await patch()
    release(view('Second'))
    await patch()
    await vi.advanceTimersByTimeAsync(49)
    expect(frame.text()).toContain('Second')
    expect(call.mock.calls).toEqual([named(), named()])
    await vi.advanceTimersByTimeAsync(1)
    expect(call.mock.calls).toEqual([named(), named(), named()])
    const button = frame.get('[data-testid="tool-transcript"]')
    expect(button.attributes('disabled')).toBeUndefined()
    await button.trigger('click')
    release(view('Third'))
    await vi.advanceTimersByTimeAsync(500)
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(true)
    expect(call.mock.calls).toEqual([named(), named(), named(),
      [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 0, toolId: 'call', task: 7, revision: 0 }]])
  } finally { stop() }
})

it('revokes the previous recording entry immediately on target rotation', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    call.mockResolvedValueOnce({ ...result('Old'), transcript: { kind: 'subsession', task: 7 } })
      .mockResolvedValueOnce(result('New'))
    await card.get('[data-tool-view-key]').trigger('click')
    await vi.advanceTimersByTimeAsync(10)
    const button = frame.get('[data-testid="tool-transcript"]')
    tab.snapshot = snap(item(list(row('0', 'rotated'))))
    await button.trigger('click')
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(false)
    expect(frame.text()).not.toContain('Old')
    await vi.advanceTimersByTimeAsync(250)
    expect(frame.text()).toContain('New')
    expect(call.mock.calls).toEqual([named(), named('rotated')])
  } finally { stop() }
})

const recordingView = (task = 7): ToolViewResult => ({
  open: { container: 'inspector', title: 'Recording', blocks: [] }, transcript: { kind: 'subsession', task },
})
const firstRead = [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 0, toolId: 'call', task: 7, revision: 0 }]
const pinnedRead = (revision: number) => [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 0, id: 'rec', revision }]
const recording = (revision: number, text: string) => ({ id: 'rec', revision, items: [{ id: 'a', role: 'assistant', text }] })

it.each([false, true])('waits for the rotated named grant before resuming a pinned read (reconnect: %s)', async reconnect => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    let late!: (r: ReturnType<typeof recording>) => void
    let allow!: (r: ToolViewResult) => void
    call.mockResolvedValueOnce(recordingView()).mockResolvedValueOnce(recording(4, 'Already read'))
      .mockResolvedValueOnce(recordingView())
      .mockImplementationOnce(() => new Promise<ReturnType<typeof recording>>(resolve => { late = resolve }))
      .mockResolvedValueOnce(recordingView())
      .mockImplementationOnce(() => new Promise<ToolViewResult>(resolve => { allow = resolve }))
      .mockResolvedValueOnce(recording(5, 'Fresh'))
    await card.get('[data-tool-view-key]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    expect(call.mock.calls).toEqual([named()])
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    const page = frame.get('[data-testid="subsession-page"]').element
    page.scrollTop = 113
    for (let i = 0; i < 5; i++) {
      tab.snapshot = snap(item(list(row())))
      await vi.advanceTimersByTimeAsync(100)
    }
    expect(document.activeElement).toBe(page)
    expect(page.scrollTop).toBe(113)
    expect(page.textContent).toContain('Already read')
    const reads = [named(), firstRead, named(), pinnedRead(4), named()]
    expect(call.mock.calls).toEqual(reads)
    if (reconnect) {
      transport.connection.state = 'reconnecting'
      transport.connection.generation++
      transport.connection.state = 'open'
      tab.phase = 'subscribing'
    }
    late(recording(9, 'Stale reply'))
    tab.snapshot = snap(item(list(row('0', 'rotated'))))
    tab.phase = 'ready'
    await vi.advanceTimersByTimeAsync(0)
    expect(frame.text()).not.toContain('Stale reply')
    await vi.advanceTimersByTimeAsync(1000)
    expect(call.mock.calls).toEqual([...reads, named('rotated')])
    expect(page.textContent).toContain('Already read')
    allow(recordingView())
    await vi.advanceTimersByTimeAsync(0)
    expect(call.mock.calls).toEqual([...reads, named('rotated'), pinnedRead(reconnect ? 0 : 4)])
    expect(frame.get('[data-testid="subsession-page"]').element).toBe(page)
    expect(page.textContent).toContain('Fresh')
    await frame.get('[data-testid="inspector-back"]').trigger('click')
    await nextTick()
    expect(document.activeElement).toBe(frame.get('[data-testid="tool-transcript"]').element)
  } finally { stop() }
})

it.each(['failure', 'removed', 'changed'])('returns from an open tool and recording on named entry %s', async kind => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  const nested = mount(ToolRow, { props: {
    item: { ...item(), id: 'inner', toolSummary: false, text: 'Inner output' },
    tab: null, session: '', readonly: true, grouped: false,
  } })
  try {
    call.mockResolvedValueOnce(recordingView()).mockResolvedValueOnce(recording(4, 'Already read'))
    if (kind === 'failure') call.mockRejectedValueOnce(new Error('unavailable'))
    else call.mockResolvedValueOnce(kind === 'removed' ? result('Removed') : recordingView(8))
    await card.get('[data-tool-view-key]').trigger('click')
    await vi.advanceTimersByTimeAsync(0)
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    await nested.get('[data-testid="tool-view"]').trigger('click')
    expect(frame.attributes('data-depth')).toBe('3')
    tab.snapshot = snap(item(list(row())))
    await vi.advanceTimersByTimeAsync(1500)
    expect(frame.attributes('data-depth')).toBe('1')
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(false)
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(kind === 'changed')
    expect(call.mock.calls).toEqual([named(), firstRead, named()])
    if (kind === 'failure') {
      expect(frame.get('[role="alert"]').text()).toContain('View unavailable')
      tab.snapshot = snap(item(list(row())))
      await vi.advanceTimersByTimeAsync(1000)
      expect(call.mock.calls).toEqual([named(), firstRead, named()])
      call.mockResolvedValueOnce(recordingView())
      await frame.get('[data-testid="tool-view-retry"]').trigger('click')
      await vi.advanceTimersByTimeAsync(1000)
      expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(true)
      expect(call.mock.calls).toEqual([named(), firstRead, named(), named()])
    }
  } finally { nested.unmount(); stop() }
})

it('does not double-read the same pending key or follow a changed recording task', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    let release!: (r: ToolViewResult) => void
    call.mockImplementationOnce(() => new Promise<ToolViewResult>(resolve => { release = resolve }))
      .mockResolvedValueOnce({ id: 'pinned', revision: 1, items: [], ended: false })
      .mockResolvedValueOnce({ ...result('Updated'), transcript: { kind: 'subsession', task: 8 } })
    const trigger = card.get('button[data-tool-view-key]')
    await trigger.trigger('click')
    await trigger.trigger('click')
    expect(call.mock.calls).toEqual([named()])
    release({ ...result('First'), transcript: { kind: 'subsession', task: 0 } })
    await vi.advanceTimersByTimeAsync(20)
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    tab.snapshot = snap(item(list(row('0', 'new'))))
    await vi.advanceTimersByTimeAsync(100)
    expect(call).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(false)
    expect(frame.text()).toContain('Updated')
    expect(call.mock.calls).toEqual([named(),
      [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 0, toolId: 'call', task: 0, revision: 0 }],
      named('new')])
  } finally { stop() }
})

it('does not reuse a forged or stale grant after rejection and retries only on request', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    call.mockRejectedValueOnce(new Error('target is stale'))
      .mockResolvedValueOnce({ ...result('Forged'), open: { container: 'modal', title: 'Wrong', blocks: [] } })
      .mockResolvedValueOnce({ ...result('Recovered'), transcript: { kind: 'subsession', task: -1 } })
    await card.get('button[data-tool-view-key]').trigger('click')
    for (const reads of [1, 2]) {
      await vi.advanceTimersByTimeAsync(500)
      tab.snapshot = snap(item(list(row())))
      await vi.advanceTimersByTimeAsync(2000)
      expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
      expect(frame.find('[role="alert"]').exists()).toBe(true)
      expect(call).toHaveBeenCalledTimes(reads)
      await frame.get('button[data-testid="tool-view-retry"]').trigger('click')
    }
    await vi.advanceTimersByTimeAsync(500)
    expect(frame.text()).toContain('Recovered')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([named(), named(), named()])
  } finally { stop() }
})

it('rejects a stale rendered control even before Vue replaces its DOM', async () => {
  const { card, tab, snap, call, stop } = setup()
  try {
    const trigger = card.get('button[data-tool-view-key]')
    tab.snapshot = snap(item(list(row('0', 'new'))))
    await trigger.trigger('click')
    expect(ui.inspector).toHaveLength(0)
    expect(call.mock.calls).toEqual([])
  } finally { stop() }
})

it('drops a late request on disconnect and never replays the stale target in the ready hook gap', async () => {
  vi.useFakeTimers()
  const { card, frame, call, tab, snap, stop } = setup()
  try {
    let release!: (r: ToolViewResult) => void
    call.mockImplementationOnce(() => new Promise<ToolViewResult>(resolve => { release = resolve }))
      .mockResolvedValueOnce(result('Fresh'))
    await card.get('[data-tool-view-key]').trigger('click')
    transport.connection.state = 'reconnecting'
    await vi.advanceTimersByTimeAsync(500)
    transport.connection.state = 'open'
    transport.connection.generation++
    tab.phase = 'subscribing'
    tab.snapshot = snap(item(list(row('0', 'new'))))
    tab.phase = 'ready'
    await vi.advanceTimersByTimeAsync(500)
    expect(call.mock.calls).toEqual([named(), named('new')])
    release({ ...result('Late'), transcript: { kind: 'subsession', task: 8 } })
    await vi.advanceTimersByTimeAsync(500)
    expect(frame.text()).toContain('Fresh')
    expect(frame.text()).not.toContain('Late')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([named(), named('new')])
  } finally { stop() }
})

it.each(['tab', 'close', 'key', 'plugin', 'binding', 'session', 'source', 'item ID', 'resolved tool ID'])('ignores a late result after losing the %s', async kind => {
  vi.useFakeTimers()
  const source = item(list(row()))
  if (kind === 'resolved tool ID') delete source.toolId
  const { card, frame, call, tab, snap, stop } = setup(source)
  try {
    let release!: (r: ToolViewResult) => void
    call.mockImplementationOnce(() => new Promise<ToolViewResult>(resolve => { release = resolve }))
    await card.get('[data-tool-view-key]').trigger('click')
    const next = item(list(row()))
    if (kind === 'tab') { sessions.activeId = ''; sessions.activeId = 't' }
    else if (kind === 'close') closeInspector()
    else {
      if (kind === 'key') next.display!.blocks = [list(row('1'))]
      if (kind === 'plugin') next.display!.plugin = 'other'
      if (kind === 'source') next.source = 'codex'
      if (kind === 'item ID') next.id = 'other'
      if (kind === 'resolved tool ID') {
        tab.snapshot = snap(item(list(row())))
        next.toolId = 'other'
      }
      tab.snapshot = snap(next, kind === 'session' ? 'other' : 's', kind === 'binding' ? 1 : 0)
    }
    release({ ...result('Expired'), transcript: { kind: 'subsession', task: 2 } })
    await vi.advanceTimersByTimeAsync(1000)
    expect(frame.text()).not.toContain('Expired')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([named()])
  } finally { stop() }
})

it('waits for real logical reopen and resubscription before reading a rotated grant', async () => {
  vi.useFakeTimers()
  localStorage.clear()
  sessionStorage.clear()
  const { connection, daemonStore, sessions: store } = await loadPageStores()
  daemonStore.installDaemonStore()
  store.installSessionStore()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await connectTestDaemon(connection, sock, {})
  expect(daemonStore.daemon.info?.features).toEqual([])
  expect(sock().request(Methods.ClientEnableFeatures)).toBeUndefined()
  const { reply } = trackRequests(sock)
  const tab = store.openSession({ session: 's', logicalId: 'L' })!
  const sub = (id: string) => reply(Methods.SessionSubscribe, snapshot('s', 1, [item(list(row('0', id)))], { logicalId: 'L', bindingEpoch: 0, actions: { workerTranscript: true } }))
  await sub('grant')
  const card = mount(ToolRow, { props: { item: tab.snapshot!.items[0], tab, session: 's', readonly: false, grouped: false } })
  const frame = mount(InspectorFrame)
  const reads = () => sock().sent.filter(f => f.method?.startsWith('session.') &&
    f.method !== Methods.SessionOpen && f.method !== Methods.SessionSubscribe).map(f => [f.method, f.params])
  try {
    await card.get('[data-tool-view-key]').trigger('click')
    await reply(Methods.SessionToolView, { ...result('Before'), transcript: { kind: 'subsession', task: 0 } })
    expect(reads()).toEqual([named()])
    sock().drop()
    await vi.advanceTimersByTimeAsync(500)
    sock().open()
    await reply(Methods.DaemonInfo, info({ startedAt: 2000 }))

    await reply(Methods.SessionOpen, { session: { logicalId: 'L', session: 's' } })
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(reads()).toEqual([])
    await sub('rotated')
    await vi.advanceTimersByTimeAsync(500)
    expect(reads()).toEqual([named('rotated')])
    await reply(Methods.SessionToolView, result('After'))
    expect(frame.text()).toContain('After')
    expect(frame.find('[data-testid="tool-transcript"]').exists()).toBe(false)
    expect(reads()).toEqual([named('rotated')])
  } finally {
    frame.unmount()
    card.unmount()
    connection.disconnect()
  }
})
