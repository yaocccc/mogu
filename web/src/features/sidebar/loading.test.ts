import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { Frame } from '@/protocol/types'
import { FakeSocket, flush, info } from '../../../tests/helpers'

async function boot() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const sessions = await import('@/stores/sessions')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  let sock!: FakeSocket
  connection.setSocketFactory((url) => (sock = new FakeSocket(url)))
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  sock.open()
  sock.reply(sock.request(Methods.DaemonInfo)!.id!, info())
  await flush()
  const enable = sock.request(Methods.ClientEnableFeatures)
  if (enable) sock.reply(enable.id!, enable.params)
  await ready
  await flush()
  const answered = new Set<number>()
  const pending = (method: string): Frame | undefined => sock.sent.find((f) => f.method === method && !answered.has(f.id!))
  const take = (method: string) => {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method)
    answered.add(f.id!)
    return f.id!
  }
  const reply = async (method: string, result: unknown) => { sock.reply(take(method), result); await flush(10) }
  const fail = async (method: string) => { sock.fail(take(method), 'backend'); await flush(10) }
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }] })
  const Sidebar = (await import('./Sidebar.vue')).default
  const w = mount(Sidebar, { attachTo: document.body })
  await vi.advanceTimersByTimeAsync(200)
  return { w, sock: () => sock, pending, reply, fail }
}

afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('Sidebar history loading', () => {
  it('shows an inert skeleton instead of loading or empty text until the first list arrives', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    const skeleton = env.w.get('[data-testid="history-skeleton"]')
    expect(skeleton.attributes('role')).toBe('status')
    expect(skeleton.findAll('button, a, [tabindex]')).toHaveLength(0)
    expect(env.w.text()).not.toMatch(/No sessions found|暂未找到会话/)

    await env.reply(Methods.SessionsList, { sessions: [] })
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/No sessions found|暂未找到会话/)
    env.w.unmount()
  })

  it('replaces the skeleton with the failure notice', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    await env.fail(Methods.SessionsList)
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/History unavailable|历史不可用/)
    env.w.unmount()
  })

  it('keeps loaded rows while a background refresh is in flight', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    await env.reply(Methods.SessionsList, { sessions: [{ file: '/s/a.jsonl', nativeId: 'na', cwd: '/home/u/proj', modified: 1, name: 'Alpha' }] })
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.get('[data-testid="history-title"]').text()).toContain('Alpha')
    env.w.unmount()
  })
})
