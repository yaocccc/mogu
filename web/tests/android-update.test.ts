import { afterEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { Codes, Methods } from '@/protocol/types'
import { bootTestPage, startTestDaemon } from './helpers'

const plugin = vi.hoisted(() => ({ ready: vi.fn(), install: vi.fn(), restore: vi.fn() }))
vi.mock('@capacitor/core', () => ({ registerPlugin: () => plugin }))
const method = Methods.DaemonWebBundle
const id = 'a'.repeat(64)
const meta = { id: 'b'.repeat(64), sha256: 'c'.repeat(64), bridge: 1, build: '0.6.0 · abc123', size: 3 }
const zip = { ...meta, data: 'emlw' }

async function settings(updated = false) {
  const marker = document.createElement('meta')
  marker.name = 'mogu-android'
  marker.content = id
  document.head.append(marker)
  const page = await bootTestPage()
  marker.remove()
  const { addPairedDaemon, daemons } = await import('@/stores/daemons')
  const { androidReady } = await import('@/lib/androidUpdate')
  const url = page.connection.connection.url
  daemons.current = addPairedDaemon({ url, credential: 'mogu_dev_testcredential00000000', deviceId: 'phone' }).id
  const Component = (await import('@/features/settings/ConnectionSection.vue')).default
  plugin.ready.mockResolvedValue({ updated })
  await androidReady()
  const view = mount(Component)
  const click = (id: string) => view.get(`[data-testid="${id}"]`).trigger('click')
  return { ...page, view, click, url, daemons }
}

afterEach(() => vi.clearAllMocks())

it('checks manually and only downloads the confirmed digest from the paired socket', async () => {
  const { view, click, pending, reply, url, sock } = await settings()
  expect(plugin.ready).toHaveBeenCalledWith({ id })
  expect(sock().methods()).not.toContain(method)
  await click('web-check')
  expect((await reply(method, meta)).params).toEqual({})
  const message = view.get('[data-testid="confirm-message"]').text()
  for (const part of [url, meta.build, 'all saved pairings']) expect(message).toContain(part)
  await click('confirm-cancel')
  expect(pending(method)).toBeUndefined()
  expect(plugin.install).not.toHaveBeenCalled()
  await click('web-check')
  await reply(method, meta)
  await click('confirm-yes')
  expect((await reply(method, zip)).params).toEqual({ sha256: meta.sha256 })
  expect(plugin.install).toHaveBeenCalledExactlyOnceWith({ id: meta.id, sha256: meta.sha256, bridge: 1, data: zip.data })
  expect(sock().methods().filter(m => m === method)).toHaveLength(3)
  view.unmount()
})

it('does not offer an identical, incompatible, oversized or unavailable bundle', async () => {
  const { view, click, reply, fail } = await settings()
  for (const change of [{ id }, { bridge: 2 }, { size: 4194305 }, { data: zip.data }]) {
    await click('web-check')
    await reply(method, { ...meta, ...change })
    expect(view.find('[role="dialog"]').exists()).toBe(false)
    expect(view.get('[role="status"]').text()).toBeTruthy()
  }
  for (const code of [Codes.UnknownMethod, Codes.NotFound]) {
    await click('web-check')
    await fail(method, code)
    expect(view.text()).toContain('does not provide')
  }
  expect(plugin.install).not.toHaveBeenCalled()
  view.unmount()
})

it('invalidates approval on reconnect and rejects changed download metadata', async () => {
  const { view, click, reply, connection, sock } = await settings()
  await click('web-check')
  await reply(method, meta)
  await startTestDaemon(connection, sock)
  await flushPromises()
  expect(view.find('[role="dialog"]').exists()).toBe(false)
  await click('web-check')
  await reply(method, meta)
  await click('confirm-yes')
  await reply(method, { ...zip, sha256: 'd'.repeat(64) })
  expect(plugin.install).not.toHaveBeenCalled()
  expect(view.text()).toContain('Update failed')
  view.unmount()
})

it('does not use the foreground chat for a pinned workspace or finish a stale download', async () => {
  const { view, click, workspace, pending, url, connection } = await settings()
  workspace.pinWorkspace(url, false)
  connection.connection.url = 'ws://127.0.0.1:9999/ws'
  const rpc = vi.fn().mockResolvedValueOnce(meta).mockResolvedValueOnce(zip)
  workspace.pinned.value!.call = rpc
  await flushPromises()
  await click('web-check')
  await flushPromises()
  expect(view.get('[role="dialog"]').text()).toContain(url)
  const yes = click('confirm-yes')
  workspace.pinned.value!.call = undefined
  await yes
  await flushPromises()
  expect(pending(method)).toBeUndefined()
  expect(rpc).toHaveBeenCalledTimes(2)
  expect(plugin.install).not.toHaveBeenCalled()
  view.unmount()
})

it('can restore the APK offline without forgetting the pairing', async () => {
  const { view, click, connection, daemons } = await settings(true)
  connection.disconnect(true)
  await click('web-restore')
  expect(plugin.restore).not.toHaveBeenCalled()
  await click('confirm-yes')
  expect(plugin.restore).toHaveBeenCalledOnce()
  expect((await import('@/stores/daemons')).isPaired(daemons.current)).toBe(true)
  view.unmount()
})
