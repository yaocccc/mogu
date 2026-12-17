import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { connectTestDaemon, flush, loadPageStores, scriptedSockets, startTestDaemon, trackRequests } from './helpers'

async function setup() {
  vi.resetModules()
  const env = await loadPageStores()
  const sockets = scriptedSockets(env.connection.setSocketFactory)
  const previews = await import('@/stores/modelPreviews')
  return { ...env, ...sockets, ...trackRequests(sockets.sock), previews }
}

const catalog = (id: string) => ({ current: { id }, models: [{ id }], thinking: '' })

describe('model previews', () => {
  let env: Awaited<ReturnType<typeof setup>>
  beforeEach(async () => {
    env = await setup()
  })
  afterEach(() => env.connection.disconnect())

  it.each([false, true])('discards a late preview across generations (routed: %s)', async routed => {
    env.daemonStore.installDaemonStore()
    await connectTestDaemon(env.connection, env.sock, { features: routed ? ['modelRoutesV1'] : [] })
    expect(env.previews.routed()).toBe(routed)
    const tab = env.sessions.newDraft('/p')
    const key = env.previews.previewKey(tab)
    const first = env.previews.loadPreview(tab)
    env.connection.connection.generation++
    expect(env.previews.previewKey(tab)).not.toBe(key)
    await env.reply(Methods.ModelsPreview, catalog('old'))
    await expect(first).resolves.toBeNull()
    expect(env.previews.previews.value).toEqual({})
  })

  it('never serves a directory preview of another daemon', async () => {
    await connectTestDaemon(env.connection, env.sock)
    const tab = env.sessions.newDraft('/p')
    const first = env.previews.loadPreview(tab)
    await env.reply(Methods.ModelsPreview, catalog('a-model'))
    await expect(first).resolves.toMatchObject({ current: { id: 'a-model' } })

    const ready = startTestDaemon(env.connection, env.sock, { pid: 200 }, 'ws://127.0.0.1:9876/ws')
    await ready
    await flush()
    expect(env.previews.previews.value[env.previews.previewKey(tab)]).toBeUndefined()
    const second = env.previews.loadPreview(tab)
    expect(env.pending(Methods.ModelsPreview)?.params).toEqual({ cwd: '/p' })
    await env.reply(Methods.ModelsPreview, catalog('b-model'))
    await expect(second).resolves.toMatchObject({ current: { id: 'b-model' } })
  })

  it('evicts the previews of earlier connections on reconnect', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      await connectTestDaemon(env.connection, env.sock)
      for (const cwd of ['/p', '/q']) {
        const loaded = env.previews.loadPreview(env.sessions.newDraft(cwd))
        await env.reply(Methods.ModelsPreview, catalog(cwd))
        await loaded
      }
      expect(Object.keys(env.previews.previews.value)).toHaveLength(2)
      const generation = env.connection.connection.generation
      env.sock().drop()
      await vi.advanceTimersByTimeAsync(1000)
      const s = env.sock()
      s.open()
      s.reply(s.request(Methods.DaemonInfo)!.id!, (await import('./helpers')).info())
      await flush()
      expect(env.connection.connection.generation).toBe(generation + 1)
      expect(env.previews.previews.value).toEqual({})
      const loaded = env.previews.loadPreview(env.sessions.newDraft('/r'))
      await env.reply(Methods.ModelsPreview, catalog('/r'))
      await loaded
      expect(Object.keys(env.previews.previews.value)).toHaveLength(1)
    } finally {
      vi.useRealTimers()
    }
  })
})
