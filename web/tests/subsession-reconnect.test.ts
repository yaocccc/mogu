import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { markRaw, nextTick } from 'vue'
import SubsessionPage from '@/features/subsession/SubsessionPage.vue'
import { install as plugins } from '@/features/plugins'
import { install } from '@/features/subsession'
import { Methods, type Item } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { sessions, type Tab } from '@/stores/sessions'
import { closeInspector } from '@/stores/ui'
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

plugins()
install()
const row = (task: number) => ({ spans: [{ text: 'Part ' + task }], key: String(task), action: { id: 'grant-' + task, label: 'Inspect' } })
const review = (over: Partial<Item> = {}, tasks = [0]): Item => ({
  id: 'r1', role: 'tool', toolName: 'review', toolId: 'tool-1',
  display: { plugin: 'demo', blocks: [{ kind: 'list', rows: tasks.map(row) }] },
  ...over,
})

const snap = (epoch: number, list: Item[]) => markRaw(snapshot('s', 3, list, { bindingEpoch: epoch, actions: { workerTranscript: true } }))

const recordingProps = { linkKey: '0', transcript: { kind: 'subsession' as const, task: 0 } }

type Reply = { resolve: (v: unknown) => void }
function setup(item = review(), props = recordingProps) {
  vi.useFakeTimers()
  const pending: Reply[] = []
  const call = vi.spyOn(transport, 'call').mockImplementation(() => new Promise((resolve) => pending.push({ resolve })) as never)
  transport.connection.state = 'open'
  transport.connection.generation = 1
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: snap(1, [item]) } as Tab]
  sessions.activeId = 't'
  const tab = sessions.tabs[0]
  const page = mount(SubsessionPage, { props: { item, session: 's', ...props } })
  return { page, call, pending, tab }
}

const shown = (page: VueWrapper) => page.findAll('[data-recording] p').map(p => p.text()).join('|')

const recording = (revision: number, text: string) => ({ id: 'rec-0', revision, items: [{ id: 'r' + revision, role: 'assistant', text }] })

/** The tab is subscribed again with this snapshot. */
async function resubscribed(tab: Tab, next: Tab['snapshot']) {
  tab.snapshot = next
  tab.phase = 'ready'
  await nextTick()
}

/** The connection drops and opens again; sessions resubscribe later. */
async function reconnect(tab: Tab) {
  transport.connection.state = 'reconnecting'
  await nextTick()
  transport.connection.generation++
  transport.connection.state = 'open'
  tab.phase = 'subscribing'
  await nextTick()
}

describe('Sub-session page across a reconnect', () => {
  it.each([{ actions: undefined }, { readOnly: true }, { bindingEpoch: undefined }])('stops polling on permission or epoch loss: %j', async loss => {
    const { page, call, pending, tab } = setup()
    expect(call).toHaveBeenCalledTimes(1)
    tab.snapshot = markRaw(snapshot('s', 4, [review()], { bindingEpoch: 1, actions: { workerTranscript: true }, ...loss }))
    pending[0].resolve(recording(2, 'private'))
    await flush(10)
    expect(shown(page)).not.toContain('private')
    await vi.advanceTimersByTimeAsync(3000)
    expect(call).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('reads again from the start once the same session and binding are subscribed again', async () => {
    const { page, call, pending, tab } = setup()
    expect(call).toHaveBeenCalledTimes(1)
    pending[0].resolve(recording(5, 'old content'))
    await flush(10)
    expect(shown(page)).toContain('old content')

    await reconnect(tab)
    expect(call).toHaveBeenCalledTimes(1) // not before the new subscription
    await resubscribed(tab, snap(1, [review()]))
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

  it('keeps each opened tool row of the same recording across polls and a reconnect, without reads', async () => {
    const item = review()
    const props = { ...recordingProps, transcript: { ...recordingProps.transcript, collapseTools: true } }
    const { page, call, pending, tab } = setup(item, props)
    const tools = (revision: number) => ({ id: 'rec-0', revision, items: [
      { id: 'a', role: 'tool', toolName: 'read', hasResult: true, arguments: { path: 'a.go' }, text: 'A_OUT' },
      { id: 'b', role: 'tool', toolName: 'bash', hasResult: true, arguments: { command: 'make' }, text: 'B_OUT' },
      { role: 'tool', toolName: 'grep', hasResult: true, arguments: { pattern: 'x' }, text: 'C_OUT' },
    ] })
    const state = () => page.findAll('[data-testid="subsession-tool"] button').map(b => b.attributes('aria-expanded'))
    pending[0].resolve(tools(1))
    await flush(10)
    expect(state()).toEqual(['false', 'false', 'false'])
    await page.findAll('[data-testid="subsession-tool"] button')[1].trigger('click')
    await page.findAll('[data-testid="subsession-tool"] button')[2].trigger('click')
    expect(state()).toEqual(['false', 'true', 'true'])
    expect(page.text()).toMatch(/B_OUT.*C_OUT/s)
    expect(page.text()).not.toContain('A_OUT')
    expect(call).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(500)
    expect(call).toHaveBeenCalledTimes(2)
    pending[1].resolve(tools(2))
    await flush(10)
    expect(state()).toEqual(['false', 'true', 'true'])

    await reconnect(tab)
    await resubscribed(tab, snap(1, [structuredClone(item)]))
    expect(call).toHaveBeenCalledTimes(3)
    expect(page.find('[data-testid="subsession-tool"]').exists()).toBe(false)
    pending[2].resolve(tools(1))
    await flush(10)
    expect(state()).toEqual(['false', 'true', 'true'])
    expect(page.text()).toMatch(/B_OUT.*C_OUT/s)
    // Same recording and revision, changed declaration on the live parent.
    await resubscribed(tab, snap(1, [review()]))
    await page.setProps({ transcript: recordingProps.transcript })
    expect(state()).toEqual([])
    expect(page.text()).toMatch(/A_OUT.*B_OUT.*C_OUT/s)
    page.unmount()
  })

  it('drops a reply of the old connection that arrives after the reconnect', async () => {
    const { page, call, pending, tab } = setup()
    await reconnect(tab)
    await resubscribed(tab, snap(1, [review()]))
    expect(call).toHaveBeenCalledTimes(2)
    pending[0].resolve(recording(9, 'stale reply'))
    await flush(10)
    expect(shown(page)).not.toContain('stale reply')
    pending[1].resolve(recording(2, 'fresh'))
    await flush(10)
    expect(shown(page)).toContain('fresh')
    page.unmount()
  })

  it('retires the page when the binding changed; opening the sub-session again reads with the new binding', async () => {
    const { page, call, pending, tab } = setup()
    pending[0].resolve(recording(5, 'old content'))
    await flush(10)
    await reconnect(tab)
    await resubscribed(tab, snap(2, [review()]))
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-page"]').attributes('data-incomplete')).toBe('true')
    expect(page.text()).toContain('open the sub-session again')

    const again = mount(SubsessionPage, { props: { item: tab.snapshot!.items[0], session: 's', tab, ...recordingProps } })
    expect(call).toHaveBeenCalledTimes(2)
    expect(call.mock.calls[1][1]).toMatchObject({ revision: 0, bindingEpoch: 2 })
    page.unmount(); again.unmount()
  })

  it('hides the header while awaiting resubscription and after a stale binding', async () => {
    const item = review()
    const props = { ...recordingProps, transcript: { ...recordingProps.transcript, header: [{ kind: 'text' as const, text: 'Original header' }] } }
    const { page, pending, tab } = setup(item, props)
    pending[0].resolve(recording(1, 'content'))
    await flush(10)
    expect(page.text()).toContain('Original header')
    await reconnect(tab)
    expect(page.text()).not.toContain('Original header')
    await resubscribed(tab, snap(2, [item]))
    expect(shown(page)).toBe('content')
    expect(page.get('[data-testid="subsession-incomplete"]').text()).toContain('open the sub-session again')
    expect(page.text()).not.toContain('Original header')
    page.unmount()
  })

  it('rejects a changed logical identity even with the original handle and epoch', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    tab.logicalId = 'other'
    await resubscribed(tab, snapshot('s', 3, [review()], { bindingEpoch: 1, logicalId: 'other', actions: { workerTranscript: true } }))
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    page.unmount()
  })

  it('does not follow a replacement tab reusing the same handle', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    sessions.tabs = [{ ...tab, id: 'other', snapshot: snap(1, [review()]), phase: 'ready' }]
    sessions.activeId = 'other'
    await nextTick()
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    page.unmount()
  })

  it.each([true, false])('retires when another task replaces the row (reconnect: %s)', async (renew) => {
    const { page, call, pending, tab } = setup()
    if (renew) await reconnect(tab)
    await resubscribed(tab, snap(1, [review({}, [9])]))
    pending[0].resolve({ ...recording(2, 'wrong conversation'), id: 'rec-B' })
    await vi.advanceTimersByTimeAsync(500)
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    expect(shown(page)).toBe('')
    page.unmount()
  })

  it.each(['reordered', 'summary', 'paged'])('uses the pinned recording, not the old index (%s)', async (kind) => {
    const { page, call, pending, tab } = setup(review({}, [0, 9]))
    pending[0].resolve(recording(1, 'old content'))
    await flush()
    await reconnect(tab)
    tab.snapshot = kind === 'paged' ? { ...snap(1, []), itemBase: 5 }
      : snap(1, [kind === 'summary' ? review({ toolSummary: true }) : review({}, [9, 0])])
    tab.phase = 'ready'
    await nextTick()
    expect(call.mock.calls[1]).toEqual([Methods.SessionWorkerTranscript, { session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 }])
    pending[1].resolve({ ...recording(2, 'wrong conversation'), id: 'rec-B' })
    await vi.advanceTimersByTimeAsync(500)
    expect(shown(page)).toBe('')
    expect(page.text()).not.toContain('rec-B')
    expect(call.mock.calls.slice(2)).toEqual([])
    page.unmount()
  })

  it('drops a pending reply if a different display provider takes over the row', async () => {
    const { page, call, pending, tab } = setup()
    pending[0].resolve(recording(2, 'wrong conversation'))
    tab.snapshot = snap(1, [review({ display: { ...review().display!, plugin: 'other' } })])
    await flush()
    expect(shown(page)).toBe('')
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    page.unmount()
  })

  it('does not guess a task position when new rows lack open actions', async () => {
    const { page, call, tab } = setup()
    expect(call).toHaveBeenCalledTimes(1)
    await reconnect(tab)
    const rows = [row(0), row(1)].map(({ spans }) => ({ spans }))
    await resubscribed(tab, snap(1, [review({ display: { plugin: 'demo', blocks: [{ kind: 'list', rows }] } })]))
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    page.unmount()
  })

  it('learns the recording id from an explicit task and keeps it across reconnects', async () => {
    const { page, call, pending, tab } = setup()
    expect(call.mock.calls[0][1]).toMatchObject({ toolId: 'tool-1', task: 0 })
    pending[0].resolve(recording(3, 'original'))
    await flush()
    await reconnect(tab)
    await resubscribed(tab, snap(1, [review()]))
    expect(call.mock.calls[1][1]).toEqual({ session: 's', id: 'rec-0', revision: 0, bindingEpoch: 1 })
    page.unmount()
  })

  it('retires the page when the tool call is gone or the tab now shows another handle', async () => {
    const { page, call, tab } = setup()
    await reconnect(tab)
    await resubscribed(tab, snap(1, [review({ id: 'r1', toolId: 'tool-other' })]))
    expect(call).toHaveBeenCalledTimes(1)
    expect(page.find('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    page.unmount()
    vi.restoreAllMocks()

    const b = setup()
    await reconnect(b.tab)
    b.tab.session = 's2'
    await nextTick()
    expect(b.call).toHaveBeenCalledTimes(1)
    expect(b.page.find('[data-testid="subsession-reason"]').text()).toContain('open the sub-session again')
    b.page.unmount()
  })

  it.each([false, true])('waits for the real logical reopen and subscription (daemon restarted: %s)', async (restarted) => {
    vi.useFakeTimers()
    vi.resetModules()
    localStorage.clear()
    sessionStorage.clear()
    const { connection, daemonStore, sessions: store } = await loadPageStores()
    const { default: Page } = await import('@/features/subsession/SubsessionPage.vue')
    daemonStore.installDaemonStore()
    store.installSessionStore()
    const { sock } = scriptedSockets(connection.setSocketFactory)
    await connectTestDaemon(connection, sock, {})
    const { pending, reply } = trackRequests(sock)
    const tab = store.openSession({ session: 's', logicalId: 'L' })!
    const sub = () => reply(Methods.SessionSubscribe, snapshot('s', 1, [review()], { logicalId: 'L', bindingEpoch: 1, actions: { workerTranscript: true } }))
    await sub()
    const page = mount(Page, { props: { item: review(), session: 's', ...recordingProps } })
    try {
      await reply(Methods.SessionWorkerTranscript, recording(7, 'original'))
      sock().drop()
      await vi.advanceTimersByTimeAsync(500)
      sock().open()
      await reply(Methods.DaemonInfo, info({ startedAt: restarted ? 2000 : 1000 }))

      expect(tab).toMatchObject({ phase: 'opening', session: '' })
      expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
      await reply(Methods.SessionOpen, { session: { logicalId: 'L', session: 's' } })
      expect(tab.phase).toBe('subscribing')
      expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
      await sub()
      expect(tab.phase).toBe('ready')
      if (restarted) {
        expect(pending(Methods.SessionWorkerTranscript)).toBeUndefined()
        expect(page.text()).toContain('open the sub-session again')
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
