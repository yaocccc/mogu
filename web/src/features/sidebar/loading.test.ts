import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import { connectTestDaemon, loadPageStores, scriptedSockets, trackRequests } from '../../../tests/helpers'

async function boot(holdLive = false) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const { connection, daemonStore, workspace, sessions } = await loadPageStores()
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await connectTestDaemon(connection, sock)
  const { pending, reply, fail } = trackRequests(sock)
  if (!holdLive) await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }] })
  const Sidebar = (await import('./Sidebar.vue')).default
  const w = mount(Sidebar, { attachTo: document.body })
  await vi.advanceTimersByTimeAsync(200)
  return { w, sock, pending, reply, fail }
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
    const env = await boot(true)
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
    const env = await boot()
    await env.fail(Methods.SessionsList, 'backend')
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
