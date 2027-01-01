import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const { scan, minimize, listen, setBars } = vi.hoisted(() => ({
  scan: vi.fn(), minimize: vi.fn(), listen: vi.fn(), setBars: vi.fn(),
}))
vi.mock('@capacitor/core', () => ({
  registerPlugin: (name: string) => name === 'MoguWindow' ? { setBars } : { scan },
}))
vi.mock('@capacitor/app', () => ({ App: { addListener: listen, minimizeApp: minimize } }))

const androidMeta = document.createElement('meta')
androidMeta.name = 'mogu-android'
androidMeta.content = 'a'.repeat(64)
document.head.append(androidMeta)
const { installAndroidBack, syncAndroidBars } = await import('@/lib/android')
const { useVisualViewport } = await import('@/lib/viewport')
const { pairingURL, isAllowedDaemonURL } = await import('@/protocol/auth')
const { default: DaemonPair } = await import('@/features/daemons/DaemonPair.vue')
androidMeta.remove()

afterEach(() => {
  vi.clearAllMocks()
  document.body.replaceChildren()
})

describe('Android client', () => {
  it('uses the resized native WebView even when visualViewport still reports the old height', () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    vi.stubGlobal('visualViewport', Object.assign(new EventTarget(), { height: 800, offsetTop: 50, scale: 1 }))
    const view = mount({ setup() { useVisualViewport() }, render: () => null })
    const style = document.documentElement.style
    try {
      expect(style.getPropertyValue('--mg-viewport-height')).toBe('')
      expect(style.getPropertyValue('--mg-viewport-top')).toBe('')
    } finally {
      view.unmount()
      vi.unstubAllGlobals()
    }
  })

  it('uses the page or open drawer background for both system bars after a palette change', async () => {
    const style = document.documentElement.style
    try {
      style.setProperty('--mg-bg', '#fbfbfa')
      style.setProperty('--mg-sidebar', '#fff') // Vite shortens #ffffff in production.
      await syncAndroidBars(false)
      await syncAndroidBars(true)
      style.setProperty('--mg-bg', '#0d1117')
      style.setProperty('--mg-sidebar', '#010409')
      style.setProperty('--mg-surface', '#161b22')
      await syncAndroidBars(true)
      await syncAndroidBars(false)
      expect(setBars.mock.calls).toEqual([
        [{ color: '#fbfbfa' }], [{ color: '#ffffff' }], [{ color: '#010409' }], [{ color: '#0d1117' }],
      ])
    } finally {
      style.removeProperty('--mg-bg')
      style.removeProperty('--mg-sidebar')
      style.removeProperty('--mg-surface')
    }
  })

  it('permits private IPs and loopback for ws, otherwise requires wss for pairing and reconnect', () => {
    for (const host of ['127.0.0.1', '[::1]', '10.7.0.1', '172.16.0.1', '172.31.255.254', '192.168.1.2']) {
      expect(pairingURL('ws://' + host + ':8765/ws')).toBe('ws://' + host + ':8765/pair')
    }
    for (const host of ['172.15.1.2', '172.32.0.1', '10.1.2.3.example', '192.168.evil', 'example.org', '203.0.113.1']) {
      const url = 'ws://' + host + '/ws'
      expect(isAllowedDaemonURL(url)).toBe(false)
      expect(pairingURL(url)).toBe('')
    }
    expect(pairingURL('wss://example.org/m/ws')).toBe('wss://example.org/m/pair')
    expect(pairingURL('wss://example.org/ws?pin=bad')).toBe('')
  })

  it('returns to manual entry on cancellation and requires confirmation after a native scan', async () => {
    const form = mount(DaemonPair, { props: { inline: true } })
    const button = () => form.get('[data-testid="pair-scan"]').trigger('click')
    const pin = 'A'.repeat(43)
    scan.mockResolvedValueOnce({}).mockResolvedValueOnce({ text: 'http://192.168.0.3:8765/#pin=' + pin })
    await button()
    await flushPromises()
    expect(form.get<HTMLInputElement>('[data-testid="connect-url"]').element.value).toBe('')
    await button()
    await flushPromises()
    expect(scan).toHaveBeenCalledTimes(2)
    expect(form.get('[data-testid="pair-confirm-target"]').text()).toContain('192.168.0.3:8765')
    expect(form.get<HTMLInputElement>('[data-testid="pair-pin"]').element.value).toBe(pin)
    expect(form.find('[data-testid="pair-waiting"]').exists()).toBe(false)
    form.unmount()
  })

  it('backs out of a dialog before minimizing and never sends Escape to a focused composer', async () => {
    await installAndroidBack()
    const back = listen.mock.calls.find(([name]) => name === 'backButton')![1]
    const { default: Modal } = await import('@/ui/Modal.vue')
    const dialog = mount(Modal, { attachTo: document.body, props: { title: 'Settings', dismissable: true } })
    back()
    expect(dialog.emitted('close')).toHaveLength(1)
    expect(minimize).not.toHaveBeenCalled()
    dialog.unmount()
    const composer = document.body.appendChild(document.createElement('textarea'))
    const stop = vi.fn()
    composer.addEventListener('keydown', stop)
    composer.focus()
    back()
    expect(stop).not.toHaveBeenCalled()
    expect(minimize).toHaveBeenCalledOnce()
  })
})
