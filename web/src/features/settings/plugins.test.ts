import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Codes, Events, Methods } from '@/protocol/types'
import type { Frame, PluginList } from '@/protocol/types'
import { FakeSocket, flush, info } from '../../../tests/helpers'

const FEATURES = { features: ['pluginsV1', 'pluginSettingsV1'] }

async function setup(infoFields: Record<string, unknown> = FEATURES) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const plugins = await import('./plugins')
  const i18n = await import('@/lib/i18n')
  i18n.language.value = 'en'
  daemonStore.installDaemonStore()
  plugins.installPluginSettings()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const sock = () => sockets[sockets.length - 1]
  const answered = new Set<Frame>()
  const all = (method: string) => sock().sent.filter((f) => f.method === method && !answered.has(f))
  async function reply(method: string, result: unknown, which = 0) {
    const f = all(method)[which]
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    answered.add(f)
    sock().reply(f.id!, result)
    await flush(10)
  }
  async function fail(method: string, code: string) {
    const f = all(method)[0]
    answered.add(f)
    sock().fail(f.id!, code)
    await flush(10)
  }
  async function open(over: Record<string, unknown> = infoFields) {
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info(over))
    await flush(10)
  }
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  await open()
  await ready
  const count = (method: string) => sock().sent.filter((f) => f.method === method).length
  const { mount } = await import('@vue/test-utils')
  const Section = (await import('./PluginsSection.vue')).default
  const show = async () => {
    const w = mount(Section)
    await flush(10)
    return w
  }
  return { connection, plugins, sock, reply, fail, pending: all, open, count, show }
}

const src = (instanceId: string, provider: string, item: string, enabled = true) =>
  ({ id: 'planUsage', instanceId, provider, item, label: `${instanceId} ${provider}\u001b[31m\n${item}`, enabled })

function list(over: Partial<PluginList> = {}): PluginList {
  return {
    plugins: [
      { id: 'devFlow', name: 'Dev Flow', description: 'flow', enabled: false, active: false, available: true },
      { id: 'planUsage', name: 'Plan usage', description: 'quota', enabled: true, active: true, available: true, usage: true },
    ],
    usageSources: [src('pi', 'codex', '5h'), src('pi', 'claude', '5h'), src('pi', 'fable', '5h'), src('codex', 'codex', '5h', false)],
    ...over,
  }
}

beforeEach(() => vi.useRealTimers())

describe('plugin settings', () => {
  it('queries only while shown, lists real ids and one switch per usage source', async () => {
    const { count, reply, show } = await setup()
    expect(count(Methods.PluginsList)).toBe(0)
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(1)
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['devFlow', 'planUsage'])
    expect(w.text()).not.toContain('Dev Flow')
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('host')
    const rows = w.findAll('[data-plugin="planUsage"] [data-source]')
    expect(rows).toHaveLength(4)
    expect(rows.map((r) => r.text())).toEqual(['pi codex 5h', 'pi claude 5h', 'pi fable 5h', 'codex codex 5h'])
    expect(w.findAll('[data-plugin="devFlow"] [data-source]')).toHaveLength(0)
    expect(count(Methods.UsagePlans)).toBe(0)
    w.unmount()
    expect(count(Methods.UsageUnsubscribe)).toBe(0)
  })

  it('toggles each of the 4 sources independently and never resends a write', async () => {
    const { count, reply, pending, show } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list())
    const boxes = () => w.findAll('[data-plugin="planUsage"] [data-source-toggle]')
    for (const b of boxes()) await b.trigger('change')
    expect(count(Methods.PluginsSetUsageSource)).toBe(4)
    expect(pending(Methods.PluginsSetUsageSource).map((f) => f.params)).toEqual([
      { id: 'planUsage', instanceId: 'pi', provider: 'codex', item: '5h', enabled: false },
      { id: 'planUsage', instanceId: 'pi', provider: 'claude', item: '5h', enabled: false },
      { id: 'planUsage', instanceId: 'pi', provider: 'fable', item: '5h', enabled: false },
      { id: 'planUsage', instanceId: 'codex', provider: 'codex', item: '5h', enabled: true },
    ])
    // In flight: disabled, and a second click sends nothing.
    expect(boxes().every((b) => (b.element as HTMLInputElement).disabled)).toBe(true)
    await boxes()[0].trigger('change')
    expect(count(Methods.PluginsSetUsageSource)).toBe(4)
    await reply(Methods.PluginsSetUsageSource, list({ usageSources: [src('pi', 'codex', '5h', false), src('pi', 'claude', '5h'), src('pi', 'fable', '5h'), src('codex', 'codex', '5h', false)] }))
    expect((boxes()[0].element as HTMLInputElement).checked).toBe(false)
    expect((boxes()[0].element as HTMLInputElement).disabled).toBe(false)
    expect((boxes()[1].element as HTMLInputElement).disabled).toBe(true)

    await w.find('[data-plugin="devFlow"] [data-plugin-toggle]').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map((f) => f.params)).toEqual([{ id: 'devFlow', enabled: true }])
    // The box keeps the daemon's value until the reply.
    expect((w.find('[data-plugin="devFlow"] [data-plugin-toggle]').element as HTMLInputElement).checked).toBe(false)
    expect(count(Methods.UsagePlans)).toBe(0)
  })

  it('drops stale replies: an older list, and any reply of an older connection', async () => {
    const { reply, sock, show, connection, open, count, plugins } = await setup()
    const w = await show()
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ plugins: [{ id: 'fresh', name: 'f', description: '', enabled: true, active: true, available: true }] }), 1)
    await reply(Methods.PluginsList, list()) // older request answered late
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['fresh'])

    // A write in flight when the connection drops is not resent on reconnect.
    await w.find('[data-plugin-toggle]').trigger('change')
    expect(count(Methods.PluginsSetEnabled)).toBe(1)
    const old = sock()
    const write = old.sent.find((f) => f.method === Methods.PluginsSetEnabled)!
    old.drop()
    connection.retryNow()
    await open()
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    expect(count(Methods.PluginsList)).toBe(1)
    old.reply(write.id!, list({ plugins: [] })) // late reply of the old connection
    await flush(10)
    expect(plugins.pluginSettings.loaded).toBe(false)
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]')).toHaveLength(2)
    expect((w.find('[data-plugin-toggle]').element as HTMLInputElement).disabled).toBe(false)
  })

  it('refreshes on plugins.changed only while shown; failures resync without resending', async () => {
    const { reply, fail, sock, show, count } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list())
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ usageSources: [] }))
    expect(w.findAll('[data-source]')).toHaveLength(0)
    expect(w.text()).toContain('No usage sources reported')

    await w.find('[data-plugin="planUsage"] [data-plugin-toggle]').trigger('change')
    await fail(Methods.PluginsSetEnabled, Codes.Unavailable)
    expect(count(Methods.PluginsSetEnabled)).toBe(1)
    expect(count(Methods.PluginsList)).toBe(3) // resync, not a resend
    await reply(Methods.PluginsList, list())

    w.unmount()
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(3)
    expect(count(Methods.UsagePlans)).toBe(0)
  })

  it('does not query a daemon without pluginSettingsV1', async () => {
    const { count, show } = await setup({ features: ['pluginsV1'] })
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(0)
    expect(w.text()).toContain('cannot manage plugins')
  })

  it('accepts camelCase plugin ids in command names', async () => {
    await setup({ features: ['pluginsV1'], pluginCommands: ['devFlow.start', 'Bad.x'] })
    const { pluginCommands } = await import('@/stores/daemon')
    expect([...pluginCommands.value.keys()]).toEqual(['devFlow.start', 'start'])
  })
})
