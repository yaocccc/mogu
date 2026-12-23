import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods, type Item, type Working } from '@/protocol/types'
import { bootTestPage, connectTestDaemon, flush, installTestPage, snapshot, trackRequests } from './helpers'

const CRED = 'mogu_dev_testcredential00000000'

describe('web store stability regressions', () => {
  beforeEach(() => {
    vi.resetModules()
    localStorage.clear()
    sessionStorage.clear()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('unblocks tab B history reads when switching away from an in-flight read on tab A', async () => {
    const { connection, sessions: sessionsStore, sock, reply, pending } = await bootTestPage()
    const history = await import('@/stores/sessionHistory')

    const tabA = sessionsStore.openSession({ session: 'sa', logicalId: 'log-sa', cwd: '/home/u/proj' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('sa', 1, [{ id: 'a2', role: 'user', text: 'a2' }], { logicalId: 'log-sa' }), itemBase: 1 })
    const tabB = sessionsStore.openSession({ session: 'sb', logicalId: 'log-sb', cwd: '/home/u/proj' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('sb', 1, [{ id: 'b2', role: 'user', text: 'b2' }], { logicalId: 'log-sb' }), itemBase: 1 })

    // Start an in-flight older history read on tab A and leave it unresolved.
    sessionsStore.activate(tabA.id)
    const readA = history.loadOlder(tabA)
    const reqA = pending(Methods.SessionHistory)
    expect(reqA?.params).toMatchObject({ session: 'sa', before: 1 })
    expect(history.historyRead.value).toEqual({ tab: tabA.id, index: undefined })

    // Switch to tab B while tab A's RPC is still pending: tab B must start immediately.
    sessionsStore.activate(tabB.id)
    expect(history.historyRead.value).toBeNull()
    const readB = history.loadOlder(tabB)
    const allHist = sock().sent.filter(f => f.method === Methods.SessionHistory)
    expect(allHist).toHaveLength(2)
    const reqB = allHist[1]
    expect(reqB.params).toMatchObject({ session: 'sb', before: 1 })
    expect(history.historyRead.value).toEqual({ tab: tabB.id, index: undefined })

    // Late error from tab A must neither clear tab B's active read nor mark tab B failed.
    sock().fail(reqA!.id!, 'backend_error', 'stale A failed')
    expect(await readA).toBe(false)
    expect(history.historyRead.value).toEqual({ tab: tabB.id, index: undefined })
    expect(history.historyFailed(tabB)).toBe(false)

    // Completing tab B succeeds cleanly.
    sock().reply(reqB.id!, { revision: 1, itemBase: 0, items: [{ id: 'b1', role: 'user', text: 'b1' }] })
    expect(await readB).toBe(true)
    expect(tabB.snapshot?.itemBase).toBe(0)
    expect(tabB.snapshot?.items.map(i => i.id)).toEqual(['b1', 'b2'])
    expect(history.historyRead.value).toBeNull()
    connection.disconnect()
  })

  it('does not overwrite a newer projects.changed push with a stale projects.list reply', async () => {
    const { connection, daemonStore, sock } = await installTestPage()
    await connectTestDaemon(connection, sock)
    const { pending } = trackRequests(sock)

    const req = pending(Methods.ProjectsList)
    expect(req).toBeTruthy()
    // Newer push arrives before initial projects.list returns.
    sock().event('projects.changed', { projects: [{ name: 'newer', cwd: '/newer' }] })
    expect(daemonStore.daemon.projects).toEqual([{ name: 'newer', cwd: '/newer' }])

    // Stale projects.list response must not clobber the newer list.
    sock().reply(req!.id!, { projects: [{ name: 'older', cwd: '/older' }] })
    await flush()
    expect(daemonStore.daemon.projects).toEqual([{ name: 'newer', cwd: '/newer' }])
    expect(daemonStore.daemon.projectsLoaded).toBe(true)
    connection.disconnect()
  })

  it('prevents an aborted probe round from underflowing the active round counter', async () => {
    vi.useFakeTimers()
    await installTestPage()
    const daemonsStore = await import('@/stores/daemons')
    const probe = await import('@/features/daemons/probe')
    daemonsStore.loadDaemons()
    daemonsStore.addPairedDaemon({ url: 'ws://127.0.0.1:8766/ws', credential: CRED, deviceId: 'd2' })

    const resolvers: Array<() => void> = []
    let calls = 0
    probe.setChecker(() => {
      calls++
      return new Promise(resolve => {
        resolvers.push(() => resolve({ status: 'online', working: 0, waiting: 0 }))
      })
    })

    // Round 1 starts, then switcher closes and immediately reopens (round 2).
    probe.startProbing()
    expect(calls).toBe(1)
    probe.stopProbing()
    probe.startProbing()
    expect(calls).toBe(2)

    // Round 1 finishes late: must NOT decrement round 2's running counter.
    resolvers[0]()
    await vi.advanceTimersByTimeAsync(0)

    // Interval fires while round 2 is still running: must NOT launch a 3rd overlapping round.
    await vi.advanceTimersByTimeAsync(10_000)
    expect(calls).toBe(2)

    // Once round 2 finishes, the next interval starts round 3 normally.
    resolvers[1]()
    await vi.advanceTimersByTimeAsync(0)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(calls).toBe(3)

    probe.stopProbing()
    probe.setChecker(null)
  })

  it('ignores stale answerDialog failures after reconnect or daemon switch', async () => {
    const { connection, sock, pending } = await bootTestPage()
    const answers = await import('@/features/dialogs/answers')
    const { ui } = await import('@/stores/ui')
    answers.installAnswers()

    const replying = answers.answerDialog('s1', 'd1', { confirmed: true })
    const req = pending(Methods.SessionDialog)
    expect(req).toBeTruthy()
    expect(answers.answered.value.has('s1\u0000d1')).toBe(true)

    // Disconnect and reconnect (new generation) before the old error resolves.
    connection.disconnect()
    await connectTestDaemon(connection, sock)
    ui.toasts.splice(0)

    // Old socket's failure must not emit a toast on the new connection.
    expect(await replying).toBe('unknown')
    expect(ui.toasts).toHaveLength(0)
    connection.disconnect()
  })

  it('bounds readonlyViewports and transcript run stats and clears stats on reset', async () => {
    const connection = await import('@/stores/connection')
    const sessionsStore = await import('@/stores/sessions')
    const stats = await import('@/features/transcript/stats')

    const seen = new Set<object>()
    for (let i = 0; i < 90; i++) {
      seen.add(sessionsStore.sessionViewport(null, `ro-${i}`))
    }
    // Oldest entry evicted, newest entry preserved with same object identity.
    const newest = sessionsStore.sessionViewport(null, 'ro-89')
    expect(seen.has(newest)).toBe(true)
    const evicted = sessionsStore.sessionViewport(null, 'ro-0')
    expect(seen.has(evicted)).toBe(false)

    const w: Working = {
      active: false,
      present: true,
      started: '2026-01-01T00:00:00Z',
      ended: '2026-01-01T00:00:05Z',
      turn: 1,
      input: 100,
      output: 50,
    }
    const items: Item[] = [{ id: 'a1', role: 'assistant', text: 'ok' }]
    for (let i = 0; i < 90; i++) {
      stats.recordRun(`s-${i}`, w, items)
    }
    expect(stats.runStatsFor('s-0')).toBeUndefined()
    expect(stats.runStatsFor('s-89')?.get('a1')).toBeTruthy()

    connection.disconnect()
    expect(stats.runStatsFor('s-89')).toBeUndefined()
  })
})
