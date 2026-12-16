import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { markRaw, nextTick } from 'vue'
import WorkerTaskPage from '@/features/worker/WorkerTaskPage.vue'
import { openTask } from '@/features/worker/open'
import { workerView } from '@/features/worker/model'
import { Methods, type Item } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { sessions, type Tab } from '@/stores/sessions'
import { closeInspector, ui } from '@/stores/ui'
import { connectTestDaemon, flush, info, loadPageStores, scriptedSockets, snapshot, trackRequests } from './helpers'

afterEach(() => {
  closeInspector()
  sessions.tabs = []
  sessions.activeId = ''
  transport.connection.state = 'idle'
  transport.connection.generation = 0
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const batch = (over: Partial<Item> = {}): Item => ({
  id: 'w1', role: 'tool', toolName: 'worker', toolId: 'tool-1',
  details: { kind: 'worker-ui', status: 'running', tasks: [{ index: 0, title: 'T0', status: 'running', transcript: { id: 'rec-0' } }] } as never,
  ...over,
})

const tasks = (...ids: string[]) => batch({ details: { kind: 'worker-ui', tasks: ids.map((id, index) => ({ index, title: id, transcript: { id } })) } as never })
const snap = (epoch: number, list: Item[]) => markRaw(snapshot('s', 3, list, { bindingEpoch: epoch }))

type Reply = { resolve: (v: unknown) => void }
function setup(item = batch()) {
  vi.useFakeTimers()
  const pending: Reply[] = []
  const call = vi.spyOn(transport, 'call').mockImplementation(() => new Promise((resolve) => pending.push({ resolve })) as never)
  transport.connection.state = 'open'
  transport.connection.generation = 1
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: snap(1, [item]) } as Tab]
  sessions.activeId = 't'
  const tab = sessions.tabs[0]
  const page = mount(WorkerTaskPage, { props: { item, session: 's', index: 0, position: 0 } })
  return { page, call, pending, tab }
}

/** The recording texts the page holds (the transcript region is virtual in jsdom). */
const shown = (page: { vm: unknown }) => ((page.vm as { s: { items: Item[] } }).s.items).map((i) => i.text).join('|')

const recording = (revision: number, text: string) => ({ id: 'rec-0', revision, items: [{ id: 'r' + revision, role: 'assistant', text }] })

/** The connection drops and opens again; sessions resubscribe later. */
async function reconnect(tab: Tab) {
  transport.connection.state = 'reconnecting'
  await nextTick()
  transport.connection.generation++
  transport.connection.state = 'open'
  tab.phase = 'subscribing'
  await nextTick()
}

describe('Worker task page across a reconnect', () => {
  it('reads again from the start once the same session and binding are subscribed again', async () => {
    const { page, call, pending, tab } = setup()
    expect(call).toHaveBeenCalledTimes(1)
    pending[0].resolve(recording(5, 'old content'))
    await flush(10)
    expect(shown(page)).toContain('old content')

    await reconnect(tab)
    expect(call).toHaveBeenCalledTimes(1) // not before the new subscription
    tab.snapshot = snap(1, [batch()])
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(2)
    expect(call.mock.calls[1]).toEqual([Methods.SessionWorkerTranscript, { session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 }])
    expect(shown(page)).not.toContain('old content') // no mixing with the old read
    pending[0].resolve(recording(6, 'late old reply')) // already answered; also ignored
    pending[1].resolve(recording(7, 'new content'))
    await flush(10)
    expect(shown(page)).toContain('new content')
    await vi.advanceTimersByTimeAsync(500)
    expect(call).toHaveBeenCalledTimes(3)
    expect(call.mock.calls[2][1]).toMatchObject({ revision: 7 })
    page.unmount()
  })

  it('drops a reply of the old connection that arrives after the reconnect', async () => {
    const { page, call, pending, tab } = setup()
    await reconnect(tab)
    tab.snapshot = snap(1, [batch()])
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(2)
    pending[0].resolve(recording(9, 'stale reply'))
    await flush(10)
    expect(shown(page)).not.toContain('stale reply')
    pending[1].resolve(recording(2, 'fresh'))
    await flush(10)
    expect(shown(page)).toContain('fresh')
    page.unmount()
  })

  it('retires the page when the binding changed; opening the task again reads with the new binding', async () => {
    const { page, call, pending, tab } = setup()
    pending[0].resolve(recording(5, 'old content'))
    await flush(10)
    await reconnect(tab)
    tab.snapshot = snap(2, [batch()])
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="worker-page"]').attributes('data-incomplete')).toBe('true')
    expect(page.text()).toContain('open the task again')

    const item = batch()
    openTask({ item, task: workerView(item).tasks[0], session: 's', nested: false })
    const first = ui.inspector[0].key
    openTask({ item, task: workerView(item).tasks[0], session: 's', nested: false })
    expect(ui.inspector[0].key).not.toBe(first) // a new page instance each time
    const again = mount(ui.inspector[0].component, { props: ui.inspector[0].props })
    expect(call).toHaveBeenCalledTimes(2)
    expect(call.mock.calls[1][1]).toMatchObject({ revision: 0, bindingEpoch: 2 })
    page.unmount(); again.unmount()
  })

  it('rejects a changed logical identity even with the original handle and epoch', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    tab.logicalId = 'other'
    tab.snapshot = snapshot('s', 3, [batch()], { bindingEpoch: 1, logicalId: 'other' })
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="worker-reason"]').text()).toContain('open the task again')
    page.unmount()
  })

  it('does not follow a replacement tab reusing the same handle', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    sessions.tabs = [{ ...tab, id: 'other', snapshot: snap(1, [batch()]), phase: 'ready' }]
    sessions.activeId = 'other'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="worker-reason"]').text()).toContain('open the task again')
    page.unmount()
  })

  it.each([true, false])('retires instead of following a replacement recording (reconnect: %s)', async (renew) => {
    const { page, call, pending, tab } = setup()
    if (renew) await reconnect(tab)
    tab.snapshot = snap(1, [tasks('rec-B')])
    tab.phase = 'ready'
    await nextTick()
    pending[0].resolve({ ...recording(2, 'wrong conversation'), id: 'rec-B' })
    await vi.advanceTimersByTimeAsync(500)
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="worker-reason"]').text()).toContain('open the task again')
    expect(page.text()).not.toContain('rec-B')
    expect(shown(page)).toBe('')
    page.unmount()
  })

  it.each(['reordered', 'summary', 'paged'])('uses the pinned recording, not the old index (%s)', async (kind) => {
    const { page, call, pending, tab } = setup(tasks('rec-0', 'rec-B'))
    await reconnect(tab)
    tab.snapshot = kind === 'paged' ? { ...snap(1, []), itemBase: 5 }
      : snap(1, [kind === 'summary' ? batch({ details: undefined, toolSummary: true }) : tasks('rec-B', 'rec-0')])
    tab.phase = 'ready'
    await nextTick()
    expect(call.mock.calls[1]).toEqual([Methods.SessionWorkerTranscript, { session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 }])
    pending[1].resolve({ ...recording(2, 'wrong conversation'), id: 'rec-B' })
    await vi.advanceTimersByTimeAsync(500)
    expect(shown(page)).toBe('')
    expect(page.text()).not.toContain('rec-B')
    expect(call).toHaveBeenCalledTimes(2)
    page.unmount()
  })

  it('drops the outstanding index request when a recording is declared', async () => {
    const { page, call, pending, tab } = setup(batch({ details: { kind: 'worker-ui', tasks: [{ index: 0 }] } as never }))
    pending[0].resolve({ ...recording(2, 'wrong conversation'), id: 'rec-B' })
    tab.snapshot = snap(1, [batch()])
    await flush()
    expect(shown(page)).toBe('')
    expect(call.mock.calls[1][1]).toEqual({ session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 })
    pending[1].resolve(recording(1, 'fresh'))
    await flush()
    expect(shown(page)).toBe('fresh')
    page.unmount()
  })

  it('does not guess a task position when a new batch lacks both ids and indices', async () => {
    const legacy = batch({ details: { kind: 'worker-ui', tasks: [{ title: 'A' }, { title: 'B' }] } as never })
    const { page, call, tab } = setup(legacy)
    expect(call).toHaveBeenCalledTimes(1)
    await reconnect(tab)
    tab.snapshot = snap(1, [batch({ details: { kind: 'worker-ui', tasks: [{ title: 'B' }, { title: 'A' }] } as never })])
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="worker-reason"]').text()).toContain('open the task again')
    page.unmount()
  })

  it('keeps a recording id learned from an index-only task across reconnects', async () => {
    const legacy = batch({ details: { kind: 'worker-ui', tasks: [{ index: 0 }] } as never })
    const { page, call, pending, tab } = setup(legacy)
    expect(call.mock.calls[0][1]).toMatchObject({ toolId: 'tool-1', task: 0 })
    pending[0].resolve(recording(3, 'original'))
    await flush()
    await reconnect(tab)
    tab.snapshot = snap(1, [legacy])
    tab.phase = 'ready'
    await nextTick()
    expect(call.mock.calls[1][1]).toEqual({ session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 })
    page.unmount()
  })

  it('retires the page when the tool call is gone or the tab now shows another handle', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    tab.snapshot = snap(1, [batch({ id: 'w1', toolId: 'tool-other' })])
    tab.phase = 'ready'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.find('[data-testid="worker-reason"]').text()).toContain('open the task again')
    page.unmount()
    vi.restoreAllMocks()

    const b = setup()
    await reconnect(b.tab)
    b.tab.session = 's2'
    await nextTick()
    expect(b.call).toHaveBeenCalledTimes(1)
    expect(b.page.find('[data-testid="worker-reason"]').text()).toContain('open the task again')
    b.page.unmount()
  })

  it.each([false, true])('waits for the real logical reopen and subscription (daemon restarted: %s)', async (restarted) => {
    vi.useFakeTimers()
    vi.resetModules()
    localStorage.clear()
    sessionStorage.clear()
    const { connection, daemonStore, sessions: store } = await loadPageStores()
    const { default: Page } = await import('@/features/worker/WorkerTaskPage.vue')
    daemonStore.installDaemonStore()
    store.installSessionStore()
    const { sock } = scriptedSockets(connection.setSocketFactory)
    const features = ['logicalSessionsV1', 'modelRoutesV1']
    await connectTestDaemon(connection, sock, { features })
    const { pending, reply } = trackRequests(sock)
    const tab = store.openSession({ session: 's', logicalId: 'L' })!
    const sub = () => reply(Methods.SessionSubscribe, snapshot('s', 1, [batch()], { logicalId: 'L', bindingEpoch: 1 }))
    await sub()
    const page = mount(Page, { props: { item: batch(), session: 's', index: 0, position: 0 } })
    try {
      await reply(Methods.SessionWorkerTranscript, recording(7, 'original'))
      sock().drop()
      await vi.advanceTimersByTimeAsync(500)
      sock().open()
      await reply(Methods.DaemonInfo, info({ features, startedAt: restarted ? 2000 : 1000 }))
      await reply(Methods.ClientEnableFeatures, pending(Methods.ClientEnableFeatures)!.params)
      expect(tab).toMatchObject({ phase: 'opening', session: '' })
      expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
      await reply(Methods.SessionOpen, { session: { logicalId: 'L', session: 's' } })
      expect(tab.phase).toBe('subscribing')
      expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
      await sub()
      expect(tab.phase).toBe('ready')
      if (restarted) {
        expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
        expect(page.text()).toContain('open the task again')
      } else {
        expect(pending(Methods.SessionWorkerTranscript)?.params).toEqual({ session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 })
        await reply(Methods.SessionWorkerTranscript, recording(1, 'fresh'))
        expect(shown(page)).toBe('fresh')
      }
    } finally {
      page.unmount()
      connection.disconnect()
    }
  })
})
