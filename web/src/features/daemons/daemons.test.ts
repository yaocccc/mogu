import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import { FakeSocket, flush, info } from '../../../tests/helpers'

const A = 'ws://127.0.0.1:8765/ws'
const B = 'ws://127.0.0.1:9000/ws'
const CA = 'mogu_dev_' + 'a'.repeat(32)
const CB = 'mogu_dev_' + 'b'.repeat(32)
const PIN = '0123456'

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
  connection.setSocketFactory((url, protocols) => {
    const s = new FakeSocket(url, protocols)
    sockets.push(s)
    return s
  })
  const pairing = await import('@/lib/pairing')
  const pairSockets: FakeSocket[] = []
  pairing.setPairSocketFactory((url) => {
    const s = new FakeSocket(url)
    pairSockets.push(s)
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
  const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a', remember: false })
  const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b', remember: false })
  store.updateProfile(b.id, { url: B, name: 'build box' })
  const c = store.addProfile({ url: 'wss://mogu.example/ws' })
  const done = store.switchTo(a.id)
  await open([
    { session: '1', status: 'working', phase: 'live' },
    { session: '2', status: 'waiting', phase: 'live' },
  ])
  await done
  probe.setChecker((url) => Promise.resolve(url === B ? { status: 'online', working: 1, waiting: 0 } : { status: 'needs-pairing', working: 0, waiting: 0 }))
  const Panel = (await import('./DaemonPanel.vue')).default
  return { store, probe, sockets, sock, open, a, b, c, Panel, connection, pairing, pairSockets }
}

afterEach(() => {
  document.body.innerHTML = ''
})

describe('the daemon switcher', () => {
  it('restores only verified targets and invalidates a remembered address when edited', async () => {
    const env = await setup()
    const { store, a, b } = env
    const saved = () => JSON.parse(localStorage.getItem('mogu.web.v1:daemons')!).current
    const rejected = store.switchTo(b.id)
    const sock = env.sock()
    sock.open()
    sock.reply(sock.request(Methods.DaemonInfo)!.id!, info({ protocol: 999 }))
    await expect(rejected).rejects.toThrow()
    expect(saved()).toBe(a.id)
    const pending = store.switchTo(b.id)
    expect(store.daemons.current).toBe(b.id)
    store.updateProfile(b.id, { url: B, name: 'pending' })
    expect(saved()).toBe(a.id)
    await env.open()
    await pending
    expect(saved()).toBe(b.id)
    env.connection.disconnect()
    sessionStorage.clear()
    store.loadDaemons()
    expect(store.daemons.current).toBe(b.id)
    expect(store.isPaired(b.id)).toBe(false)
    store.updateProfile(b.id, { url: 'ws://localhost:9002/ws' })
    expect(saved()).toBe('')
  })

  it('lists every daemon with its address, state and running sessions, never a secret', async () => {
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
    expect(byId(env.c.id).attributes('data-status')).toBe('needs-pairing')
    expect(document.body.innerHTML).not.toContain('mogu_dev_')
    w.unmount()
    expect(env.probe._probing().active).toBe(false) // closing stops the probes
  })

  it('switches on a click, and opens the pairing form of a daemon this browser is not paired with', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find(`[data-daemon-row="${env.c.id}"]`).trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-pair"]').exists()).toBe(true)
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('wss://mogu.example/ws')
    await w.find('[data-testid="daemon-form-back"]').trigger('click')
    await nextTick()
    const before = env.sockets.length
    await w.find(`[data-daemon-row="${env.b.id}"]`).trigger('click')
    await flush(5)
    expect(env.sockets.length).toBe(before + 1)
    expect(env.sock().url).toContain(':9000/')
    expect(env.sock().protocols).toEqual(['mogu.v1', 'mogu.auth.' + CB])
    expect(env.store.daemons.current).toBe(env.b.id)
    w.unmount()
  })

  it('pairs a new daemon: PIN in the first frame only, check code, approval; does not switch', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    // A pasted native link is split into address and PIN; the query is dropped.
    await w.find('[data-testid="connect-url"]').setValue('ws://127.0.0.1:9100/ws?pin=' + PIN)
    await nextTick()
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('ws://127.0.0.1:9100/ws')
    expect((w.find('[data-testid="pair-pin"]').element as HTMLInputElement).value).toBe(PIN)
    await w.find('[data-testid="pair-label"]').setValue('my phone')
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    const ps = env.pairSockets[0]
    expect(ps.url).toBe('ws://127.0.0.1:9100/pair')
    ps.open()
    expect(ps.sent).toEqual([{ version: 1, invite: PIN, label: 'my phone' } as never])
    ps.push({ state: 'pending', check: '424242', expiresAt: Date.now() + 60_000 } as never)
    await nextTick()
    expect(w.find('[data-testid="pair-check"]').text()).toBe('424242')
    expect(env.store.profileByURL('ws://127.0.0.1:9100/ws')).toBeUndefined() // nothing before approval
    const cred = 'mogu_dev_' + 'n'.repeat(32)
    ps.push({ state: 'approved', credential: cred, deviceId: 'dev9' } as never)
    await flush(5)
    expect(ps.sent).toHaveLength(1) // nothing after the PIN
    expect(ps.closed).toBe(true)
    expect(w.find('[data-testid="pair-done"]').exists()).toBe(true)
    const p = env.store.profileByURL('ws://127.0.0.1:9100/ws')!
    expect(env.store.credentialOf(p.id)).toBe(cred)
    expect(p.remember).toBe(false)
    expect(JSON.stringify({ ...localStorage })).not.toContain(cred)
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain(PIN)
    expect(env.store.daemons.current).toBe(env.a.id) // the live daemon is kept
    expect(document.body.innerHTML).not.toContain('mogu_dev_')
    w.unmount()
  })

  it('refuses ws:// to another computer from an https:// page and a short PIN without opening a socket', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('ws://192.168.31.141:8765/ws')
    await nextTick()
    // Plain ws:// to another computer gets a note that it is not encrypted.
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(true)
    await w.find('[data-testid="connect-url"]').setValue('ws://12.12.123.32:8765/ws')
    await nextTick()
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(true)
    await w.find('[data-testid="connect-url"]').setValue('ws://127.0.0.1:8765/ws')
    await nextTick()
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(false)
    await w.find('[data-testid="connect-url"]').setValue('ws://12.12.123.32:8765/ws')
    vi.stubGlobal('location', new URL('https://web.example/'))
    await w.find('[data-testid="pair-pin"]').setValue(PIN)
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    expect(w.find('[data-testid="connect-error"]').text()).toContain('wss://')
    vi.unstubAllGlobals()
    await w.find('[data-testid="connect-url"]').setValue('wss://mogu.example/ws')
    await w.find('[data-testid="pair-pin"]').setValue('123')
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    expect(w.find('[data-testid="connect-error"]').exists()).toBe(true)
    expect(env.pairSockets).toHaveLength(0)
    w.unmount()
  })

  it('cancelling while waiting closes the pairing socket and keeps nothing', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('wss://mogu.example/ws')
    await w.find('[data-testid="pair-pin"]').setValue(PIN)
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    const ps = env.pairSockets[0]
    ps.open()
    ps.push({ state: 'pending', check: '111111', expiresAt: Date.now() + 60_000 } as never)
    await nextTick()
    await w.find('[data-testid="pair-cancel"]').trigger('click')
    await flush(3)
    expect(ps.closed).toBe(true)
    // A late approval on the closed socket changes nothing.
    ps.onmessage?.({ data: JSON.stringify({ state: 'approved', credential: 'mogu_dev_' + 'x'.repeat(32), deviceId: 'z' }) })
    await flush(3)
    expect(env.store.isPaired(env.c.id)).toBe(false)
    expect(w.find('[data-testid="pair-pin"]').exists()).toBe(true)
    w.unmount()
  })

  it('opens on a pairing link and asks to confirm its target', async () => {
    const env = await setup()
    env.store.daemons.pairLink = { daemon: 'wss://mogu.example/ws', pin: PIN }
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    expect(w.find('[data-testid="daemon-pair"]').exists()).toBe(true)
    expect(w.find('[data-testid="pair-confirm-target"]').text()).toContain('mogu.example:443')
    expect(env.store.daemons.pairLink).toBeNull()
    expect(env.pairSockets).toHaveLength(0) // nothing is sent before the user confirms
    w.unmount()
  })

  it('renames a daemon; a new address must be paired again', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    const row = () => w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!
    await row().find('[data-testid="daemon-edit"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-name"]').setValue('builder')
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await nextTick()
    expect(env.store.profileById(env.b.id)!.name).toBe('builder')
    expect(env.store.isPaired(env.b.id)).toBe(true)
    await row().find('[data-testid="daemon-edit"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('127.0.0.1:9001')
    await nextTick()
    expect(w.find('[data-testid="edit-repair-note"]').exists()).toBe(true)
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await nextTick()
    expect(env.store.isPaired(env.b.id)).toBe(false)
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
    expect(env.store.credentialOf(env.b.id)).toBe('')
    w.unmount()
  })
})

describe('scanning a pairing QR code', () => {
  afterEach(() => vi.unstubAllGlobals())

  function camera() {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    const getUserMedia = vi.fn(() => Promise.resolve(stream))
    vi.stubGlobal('navigator', { ...navigator, mediaDevices: { getUserMedia } })
    HTMLMediaElement.prototype.play = vi.fn(() => Promise.resolve())
    Object.defineProperty(HTMLMediaElement.prototype, 'readyState', { configurable: true, get: () => 4 })
    Object.defineProperty(HTMLMediaElement.prototype, 'srcObject', { configurable: true, get: () => null, set: () => {} })
    return { track, getUserMedia }
  }

  it('reads the code on this device with the back camera, then stops the camera', async () => {
    const cam = camera()
    let code = ''
    vi.stubGlobal(
      'BarcodeDetector',
      class {
        constructor(readonly opts: { formats: string[] }) {}
        detect() {
          return Promise.resolve(code ? [{ rawValue: code }] : [])
        }
      },
    )
    const Scanner = (await import('./PairScanner.vue')).default
    const w = mount(Scanner, { attachTo: document.body })
    await flush(10)
    expect(cam.getUserMedia).toHaveBeenCalledWith({ video: { facingMode: 'environment' }, audio: false })
    expect(w.find('[data-testid="pair-scanner"]').attributes('data-state')).toBe('scanning')
    code = 'https://web.example/#daemon=' + encodeURIComponent('wss://h.example/ws') + '&pin=' + PIN
    await new Promise((r) => setTimeout(r, 300))
    await flush(5)
    expect(w.emitted('result')?.[0]).toEqual([code])
    expect(cam.track.stop).toHaveBeenCalled()
    w.unmount()
  })

  it('explains the other ways without BarcodeDetector, and closing stops the camera', async () => {
    const cam = camera()
    vi.stubGlobal('BarcodeDetector', undefined)
    const Scanner = (await import('./PairScanner.vue')).default
    let w = mount(Scanner, { attachTo: document.body })
    await flush(5)
    expect(w.find('[data-testid="pair-scanner-unavailable"]').exists()).toBe(true)
    expect(cam.getUserMedia).not.toHaveBeenCalled()
    w.unmount()
    vi.stubGlobal(
      'BarcodeDetector',
      class {
        detect() {
          return Promise.resolve([])
        }
      },
    )
    w = mount(Scanner, { attachTo: document.body })
    await flush(10)
    w.unmount()
    expect(cam.track.stop).toHaveBeenCalled()
  })
})
