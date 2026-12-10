import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import { FakeSocket, flush, info } from '../../../tests/helpers'

const A = 'ws://127.0.0.1:8765/ws'
const B = 'ws://127.0.0.1:9000/ws'

async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  document.body.innerHTML = ''
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const sessions = await import('@/stores/sessions')
  const store = await import('@/stores/daemons')
  const probe = await import('./probe')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const sock = () => sockets[sockets.length - 1]
  async function open(live: unknown[] = []) {
    const s = sock()
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info({ hostname: 'alpha', version: '0.9.1' }))
    await flush(10)
    for (const [m, r] of [
      [Methods.SessionsLive, { sessions: live }],
      [Methods.ProjectsList, { projects: [] }],
    ] as const) {
      const f = s.sent.find((x) => x.method === m)
      if (f) s.reply(f.id!, r)
    }
    await flush(10)
  }
  store.loadDaemons()
  const a = store.addProfile({ url: A, token: 'secret-a' })
  const b = store.addProfile({ url: B, token: 'secret-b', name: 'build box' })
  const c = store.addProfile({ url: 'ws://10.0.0.5:8765/ws' })
  const done = store.switchTo(a.id)
  await open([
    { session: '1', status: 'working', phase: 'live' },
    { session: '2', status: 'waiting', phase: 'live' },
  ])
  await done
  probe.setChecker((url) => Promise.resolve(url === B ? { status: 'online', working: 1, waiting: 0 } : { status: 'needs-token', working: 0, waiting: 0 }))
  const Panel = (await import('./DaemonPanel.vue')).default
  return { store, probe, sockets, sock, open, a, b, c, Panel, connection }
}

afterEach(() => {
  document.body.innerHTML = ''
})

describe('the daemon switcher', () => {
  it('lists every daemon with its address, state and running sessions, never a token', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await nextTick()
    const rows = w.findAll('[data-testid="daemon-row"]')
    expect(rows.map((r) => r.attributes('data-id'))[0]).toBe(env.a.id) // the current one first
    const byId = (id: string) => rows.find((r) => r.attributes('data-id') === id)!
    const cur = byId(env.a.id)
    expect(cur.attributes('data-current')).toBe('true')
    expect(cur.find('[data-testid="daemon-row-name"]').text()).toBe('localhost')
    expect(cur.find('[data-testid="daemon-row-address"]').text()).toBe('127.0.0.1:8765')
    expect(cur.attributes('data-status')).toBe('online')
    expect(cur.find('[data-testid="daemon-row-working"]').text()).toMatch(/1/)
    expect(cur.find('[data-testid="daemon-row-waiting"]').text()).toMatch(/\? 1/)
    expect(cur.find('[data-testid="daemon-detail"]').text()).toContain('0.9.1')
    expect(byId(env.b.id).find('[data-testid="daemon-row-name"]').text()).toBe('build box')
    expect(byId(env.b.id).attributes('data-status')).toBe('online')
    expect(byId(env.c.id).attributes('data-status')).toBe('needs-token')
    expect(document.body.innerHTML).not.toMatch(/secret/)
    w.unmount()
    expect(env.probe._probing().active).toBe(false) // closing stops the probes
  })

  it('switches on a click, and asks for the token of a daemon without one', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find(`[data-daemon-row="${env.c.id}"]`).trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-form"]').attributes('data-mode')).toBe('token')
    expect(w.find('[data-testid="connect-url"]').exists()).toBe(false)
    await w.find('[data-testid="daemon-form-back"]').trigger('click')
    await nextTick()
    const before = env.sockets.length
    await w.find(`[data-daemon-row="${env.b.id}"]`).trigger('click')
    await flush(5)
    expect(env.sockets.length).toBe(before + 1)
    expect(env.sock().url).toContain(':9000/')
    expect(env.store.daemons.current).toBe(env.b.id)
    w.unmount()
  })

  it('points at a saved address instead of adding it twice', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('127.0.0.1:9000')
    await w.find('[data-testid="connect-token"]').setValue('x')
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await flush(5)
    expect(w.find('[data-testid="connect-error"]').text()).toContain('build box')
    await w.find('[data-testid="connect-show-duplicate"]').trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-list"]').exists()).toBe(true)
    expect(env.store.daemons.profiles).toHaveLength(3)
    w.unmount()
  })

  it('offers "Save anyway" when the new daemon does not answer', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('ws://127.0.0.1:9100/ws')
    await w.find('[data-testid="connect-token"]').setValue('t9')
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('down'))))
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await flush(3)
    env.sock().drop() // the test connection fails
    await flush(20)
    await nextTick()
    expect(w.find('[data-testid="connect-error"]').attributes('data-status')).toBe('offline')
    expect(env.store.daemons.current).toBe(env.a.id) // the live daemon is kept
    await w.find('[data-testid="connect-save-anyway"]').trigger('click')
    await nextTick()
    expect(env.store.profileByURL('ws://127.0.0.1:9100/ws')).toBeDefined()
    expect(env.store.daemons.current).toBe(env.a.id)
    vi.unstubAllGlobals()
    w.unmount()
  })

  it('removes a daemon only after asking', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    const row = w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!
    await row.find('[data-testid="daemon-remove"]').trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-remove-confirm"]').text()).toContain('build box')
    await w.find('[data-testid="daemon-remove-cancel"]').trigger('click')
    await nextTick()
    expect(env.store.daemons.profiles).toHaveLength(3)
    await w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!.find('[data-testid="daemon-remove"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="daemon-remove-ok"]').trigger('click')
    await nextTick()
    expect(env.store.profileById(env.b.id)).toBeUndefined()
    expect(env.store.tokenOf(env.b.id)).toBe('')
    w.unmount()
  })
})
