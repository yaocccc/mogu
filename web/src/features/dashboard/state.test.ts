import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Codes, Events, Methods } from '@/protocol/types'
import type { Frame } from '@/protocol/types'
import { FakeSocket, flush, info } from '../../../tests/helpers'

// Fresh store modules per test: the stores are page singletons.
async function setup(infoFields = {}) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const state = await import('./state')
  const layout = await import('./layout')
  daemonStore.installDaemonStore()
  layout.loadDashboardPrefs()
  state.installDashboardState()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const sock = () => sockets[sockets.length - 1]
  const answered = new Set<string>()
  const key = (f: Frame) => sockets.indexOf(sock()) + ':' + f.id
  function pending(method: string): Frame | undefined {
    return sock().sent.find((f) => f.method === method && !answered.has(key(f)))
  }
  async function reply(method: string, result: unknown) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    answered.add(key(f))
    sock().reply(f.id!, result)
    await flush(10)
  }
  async function fail(method: string, code: string) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method)
    answered.add(key(f))
    sock().fail(f.id!, code)
    await flush(10)
  }
  async function open(over: Record<string, unknown> = {}) {
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info(over))
    await flush(10)
  }
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  await open(infoFields)
  await ready
  const count = (method: string) => sock().sent.filter((f) => f.method === method).length
  return { connection, state, layout, sockets, sock, reply, fail, pending, open, count }
}

const snap = (revision: number, over: Record<string, unknown> = {}) => ({ revision, loading: false, ...over })

beforeEach(() => vi.useRealTimers())

describe('dashboard subscription', () => {
  it('subscribes while visible, replaces data by revision and drops late events', async () => {
    const { state, reply, sock, count } = await setup()
    expect(count(Methods.DashboardSubscribe)).toBe(0)
    state.setVisible(true)
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    await reply(Methods.DashboardSubscribe, snap(3))
    expect(state.dash.data?.revision).toBe(3)
    sock().event(Events.DashboardChanged, snap(5))
    sock().event(Events.DashboardChanged, snap(4)) // older: ignored
    await flush()
    expect(state.dash.data?.revision).toBe(5)

    state.setVisible(false)
    expect(count(Methods.DashboardUnsubscribe)).toBe(1)
    sock().event(Events.DashboardChanged, snap(9)) // after unsubscribing
    await flush()
    expect(state.dash.data?.revision).toBe(5)
  })

  it('keeps one request in flight and converges after a quick toggle', async () => {
    const { state, reply, count } = await setup()
    state.setVisible(true)
    state.setVisible(false)
    state.setVisible(true)
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    expect(count(Methods.DashboardUnsubscribe)).toBe(0)
    await reply(Methods.DashboardSubscribe, snap(1))
    // Wanted state is still "subscribed": nothing more is sent.
    expect(count(Methods.DashboardSubscribe) + count(Methods.DashboardUnsubscribe)).toBe(1)
    state.setVisible(false)
    state.setVisible(true)
    expect(count(Methods.DashboardUnsubscribe)).toBe(1)
    await reply(Methods.DashboardUnsubscribe, null)
    expect(count(Methods.DashboardSubscribe)).toBe(2)
  })

  it('keeps plugin cards live when every history widget is hidden', async () => {
    const { state, layout, reply, sock, pending, count } = await setup({ features: ['pluginsV1'] })
    for (const id of layout.HISTORY_WIDGETS) layout.toggleWidget(id)
    state.setVisible(true)
    expect(pending(Methods.DashboardSubscribe)?.params).toEqual({ passive: true })
    layout.toggleWidget('activity')
    await flush()
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    await reply(Methods.DashboardSubscribe, snap(1))
    expect(count(Methods.DashboardSubscribe)).toBe(2)
    expect(pending(Methods.DashboardSubscribe)?.params).toEqual({})
    await reply(Methods.DashboardSubscribe, snap(1))
    layout.toggleWidget('activity')
    await flush()
    expect(pending(Methods.DashboardSubscribe)?.params).toEqual({ passive: true })
    expect(count(Methods.DashboardUnsubscribe)).toBe(0)
    await reply(Methods.DashboardSubscribe, snap(1))
    const pluginMeters = [{ id: 'demo', title: 'Tests', meters: [{ label: 'Pass', percent: 10 }] }]
    sock().event(Events.DashboardChanged, snap(2, { pluginCards: [{ id: 'test.stats', title: 'Stats', text: '1' }], pluginMeters }))
    expect(state.dash.data?.pluginCards?.[0].text).toBe('1')
    expect(state.dash.data?.pluginMeters).toEqual(pluginMeters)
    sock().event(Events.DashboardChanged, snap(3))
    expect(state.dash.data?.pluginMeters).toBeUndefined()
    expect(count(Methods.UsagePlans)).toBe(0)
    state.setVisible(false)
    await reply(Methods.DashboardUnsubscribe, {})
  })

  it('falls back to passive after a history refusal and tries full again on reconnect', async () => {
    const plugins = { features: ['pluginsV1'] }
    const { state, reply, fail, pending, count, sock, connection, open } = await setup(plugins)
    state.setVisible(true)
    await fail(Methods.DashboardSubscribe, Codes.Unavailable)
    expect(pending(Methods.DashboardSubscribe)?.params).toEqual({ passive: true })
    await reply(Methods.DashboardSubscribe, snap(1, { failed: true }))
    sock().event(Events.DashboardChanged, snap(2, { failed: true, pluginCards: [{ id: 'test.stats', title: 'Stats', text: '2' }] }))
    expect(state.dash.data?.pluginCards?.[0].text).toBe('2')
    expect(count(Methods.DashboardSubscribe)).toBe(2)

    sock().drop()
    connection.retryNow()
    await open(plugins)
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    expect(pending(Methods.DashboardSubscribe)?.params).toEqual({})
    await fail(Methods.DashboardSubscribe, Codes.Unavailable)
    await fail(Methods.DashboardSubscribe, Codes.Unavailable)
    state.reconcile()
    expect(count(Methods.DashboardSubscribe)).toBe(2)
  })

  it('does not subscribe when every history widget is hidden', async () => {
    const { state, layout, reply, count } = await setup()
    for (const id of layout.HISTORY_WIDGETS) layout.toggleWidget(id)
    await flush()
    state.setVisible(true)
    expect(count(Methods.DashboardSubscribe)).toBe(0)
    layout.toggleWidget('activity')
    await flush()
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    await reply(Methods.DashboardSubscribe, snap(1))
    layout.toggleWidget('activity')
    await flush()
    expect(count(Methods.DashboardUnsubscribe)).toBe(1)
  })

  it('subscribes again after a reconnect and resets after a daemon restart', async () => {
    const { state, reply, sock, sockets, open, count } = await setup()
    state.setVisible(true)
    await reply(Methods.DashboardSubscribe, snap(7))
    sock().drop()
    await flush(10)
    await new Promise((r) => setTimeout(r, 300))
    const first = sockets.length
    await open() // same daemon
    expect(sockets.length).toBe(first)
    expect(count(Methods.DashboardSubscribe)).toBe(1)
    expect(state.dash.data?.revision).toBe(7) // kept for the same daemon
    await reply(Methods.DashboardSubscribe, snap(8))
    expect(state.dash.data?.revision).toBe(8)

    sock().drop()
    await flush(10)
    await new Promise((r) => setTimeout(r, 300))
    await open({ pid: 999, startedAt: 5000 }) // restarted: revisions start over
    expect(state.dash.data).toBeNull()
    await reply(Methods.DashboardSubscribe, snap(1))
    expect(state.dash.data?.revision).toBe(1)
  })

  it('does not retry on an older daemon', async () => {
    const { state, fail, count } = await setup()
    state.setVisible(true)
    await fail(Methods.DashboardSubscribe, Codes.UnknownMethod)
    expect(state.dash.off).toBe('unsupported')
    state.setVisible(false)
    state.setVisible(true)
    expect(count(Methods.DashboardSubscribe)).toBe(1)
  })
})

describe('worktree card', () => {
  it('reads fs.git with line counts, throttles and drops replies for another directory', async () => {
    const { state, reply, pending, count } = await setup()
    state.refreshGit('/p', true, 1000)
    const f = pending(Methods.FSGit)!
    expect(f.params).toEqual({ cwd: '/p', withLines: true })
    await reply(Methods.FSGit, { git: { branch: 'main', changedFiles: 2, linesKnown: true, addedLines: 3, deletedLines: 1 } })
    expect(state.dash.git?.branch).toBe('main')
    state.refreshGit('/p', false, 2000) // within five seconds
    expect(count(Methods.FSGit)).toBe(1)
    state.refreshGit('/p', false, 7000)
    expect(count(Methods.FSGit)).toBe(2)
    state.refreshGit('/q', false, 7100) // another directory: old reply dropped
    await reply(Methods.FSGit, { git: { branch: 'old' } })
    expect(state.dash.git).toBeNull()
    await reply(Methods.FSGit, {})
    expect(state.dash.gitReady).toBe(true)
    expect(state.dash.git).toBeNull()
  })
})
