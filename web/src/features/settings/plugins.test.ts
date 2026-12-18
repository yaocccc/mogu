import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Codes, Events, Methods } from '@/protocol/types'
import type { Frame, PluginList } from '@/protocol/types'
import { flush, info, scriptedSockets } from '../../../tests/helpers'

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
  const { sock } = scriptedSockets(connection.setSocketFactory)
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
  const showUsage = async () => {
    const settings = await import('./index')
    settings.install()
    const w = mount((await import('./SettingsModal.vue')).default)
    await w.get('[data-testid="settings-tab-usage"]').trigger('click')
    await flush(10)
    return w
  }
  return { connection, plugins, sock, reply, fail, pending: all, open, count, show, showUsage }
}

const src = (instanceId: string, provider: string, item: string, enabled = true) =>
  ({ id: 'quota', instanceId, provider, item, label: `${instanceId} ${provider}\u001b[31m\n${item}`, enabled })

function list(over: Partial<PluginList> = {}): PluginList {
  return {
    plugins: [
      { id: 'devFlow', name: 'Dev Flow', description: 'flow', enabled: false, active: false, available: true },
      { id: 'quota', name: 'Quota', description: 'quota', enabled: true, active: true, available: true, usage: true },
    ],
    usageSources: [src('pi', 'codex', '5h'), src('pi', 'claude', '5h'), src('pi', 'fable', '5h'), src('codex', 'codex', '5h', false)],
    ...over,
  }
}

beforeEach(() => vi.useRealTimers())

describe('built-in plan quota settings', () => {
  const features = ['usageSettingsV1']
  const off = { available: true, enabled: false, sources: [] }
  const source = { instanceId: 'pi', provider: 'codex', item: '5h', enabled: true, label: 'Codex' }
  const on = { available: true, enabled: true, sources: [source, { ...source, instanceId: 'other' }] }

  it('enables discovery and selects by the whole source identity, not a plugin id or label', async () => {
    const { showUsage, reply, sock, pending } = await setup({ features })
    expect(sock().methods()).not.toContain('usage.settings')
    const w = await showUsage()
    await reply('usage.settings', off)
    expect(w.text()).toMatch(/enable.*automatically/i)
    const toggle = w.get<HTMLInputElement>('[data-usage-toggle]')
    await toggle.trigger('change')
    expect(toggle.element.disabled).toBe(true)
    expect(toggle.element.checked).toBe(false)
    expect(pending('usage.setEnabled').map(f => f.params)).toEqual([{ enabled: true }])
    await reply('usage.setEnabled', { ...on, sources: [] })
    expect(toggle.element.checked).toBe(true)
    expect(w.text()).toMatch(/automatically/)
    sock().event('usage.settingsChanged', {})
    await reply('usage.settings', on)
    const sources = () => w.findAll<HTMLInputElement>('[data-usage-source]')
    expect(sources()).toHaveLength(2)
    await sources()[1].trigger('change')
    expect(pending('usage.setSource').map(f => f.params)).toEqual([
      { instanceId: 'other', provider: 'codex', item: '5h', enabled: false },
    ])
    // An invalidation may arrive before the write's own (older) snapshot.
    sock().event('usage.settingsChanged', {})
    await reply('usage.setSource', on)
    await reply('usage.settings', { ...on, sources: [source, { ...on.sources[1], enabled: false }] })
    expect(sources().map(b => b.element.checked)).toEqual([true, false])
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    sock().event('usage.settingsChanged', {})
    await flush()
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual([
      'usage.settings', 'usage.setEnabled', 'usage.settings', 'usage.setSource', 'usage.settings',
    ])
    w.unmount()
  })

  it('keeps the saved preference read-only when unavailable and the Dashboard switch local even without a widget', async () => {
    const { showUsage, reply, sock, show } = await setup({ features })
    const { savePref, loadPref } = await import('@/stores/prefs')
    savePref('dashboard', [{ id: 'meter:planUsage', hidden: true }])
    const layout = await import('../dashboard/layout')
    layout.loadDashboardPrefs()
    const w = await showUsage()
    await reply('usage.settings', { ...on, available: false })
    expect(w.text()).toContain('--no-plan-usage')
    const toggle = w.get<HTMLInputElement>('[data-usage-toggle]')
    expect(toggle.element.checked).toBe(true)
    expect(toggle.element.disabled).toBe(true)
    expect(w.get<HTMLInputElement>('[data-usage-source]').element.disabled).toBe(true)
    const local = w.get<HTMLInputElement>('[data-meter-toggle]')
    expect(local.element.checked).toBe(false)
    await local.trigger('change')
    expect(loadPref('dashboard', [])).toContainEqual({ id: 'meter:quota' })
    expect(layout.enabled('meter:planUsage')).toBe(false)
    w.unmount()
    const plugins = await show()
    expect(plugins.find('[data-plugin-fallback]').exists()).toBe(false)
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual(['usage.settings'])
    plugins.unmount()
  })

  it('identifies the foreground daemon by hostname and port without exposing URL details', async () => {
    const { showUsage, reply, connection } = await setup({ features, hostname: 'chat-box' })
    const w = await showUsage()
    await reply('usage.settings', off)
    const notice = () => w.get('[data-testid="settings-usage"] p').text()
    expect(notice()).toContain('chat-box')
    expect(notice()).toContain('127.0.0.1:8765')
    connection.connection.url = 'ws://127.0.0.1:8766/private?token=secret'
    await flush()
    expect(notice()).toContain('chat-box')
    expect(notice()).toContain('127.0.0.1:8766')
    expect(notice()).not.toMatch(/8765|private|token|secret/)
    w.unmount()
  })

  it('coalesces invalidations, drops stale snapshots, re-reads failed writes and reconnects without replay', async () => {
    const { showUsage, reply, fail, sock, connection, open, count } = await setup({ features })
    const w = await showUsage()
    for (let i = 0; i < 12; i++) sock().event('usage.settingsChanged', {})
    await flush()
    expect(count('usage.settings')).toBe(1)
    await reply('usage.settings', off)
    expect(w.find('[data-usage-toggle]').exists()).toBe(false)
    await reply('usage.settings', on)
    expect(count('usage.settings')).toBe(2)
    const toggle = () => w.get<HTMLInputElement>('[data-usage-toggle]')
    expect(toggle().element.checked).toBe(true)
    await toggle().trigger('change')
    await fail('usage.setEnabled', 'bad_request')
    await reply('usage.settings', on)
    expect(toggle().element.checked).toBe(true)
    await toggle().trigger('change')
    const old = sock()
    const write = old.sent.at(-1)!
    expect(write.params).toEqual({ enabled: false })
    old.drop()
    await flush()
    expect(w.find('[data-usage-toggle]').exists()).toBe(false)
    connection.retryNow()
    await open()
    await reply('usage.settings', on)
    old.reply(write.id!, off)
    await flush()
    expect(toggle().element.checked).toBe(true)
    expect(toggle().element.disabled).toBe(false)
    expect(sock().methods().filter(m => m.startsWith('usage.'))).toEqual(['usage.settings'])
    w.unmount()
  })

  it('does not send new methods to an old daemon, even on invalidation', async () => {
    const { showUsage, sock } = await setup(FEATURES)
    const w = await showUsage()
    sock().event('usage.settingsChanged', {})
    await flush()
    expect(w.get('[data-testid="settings-usage"]').text()).toContain('Plugins')
    expect(w.find('[data-usage-toggle]').exists()).toBe(false)
    expect(sock().methods().filter(m => m.startsWith('usage.'))).toEqual([])
    w.unmount()
  })
})

describe('plugin settings', () => {
  it('lists the declared backend and tool names for active plugin views', async () => {
    const { reply, show } = await setup()
    const w = await show()
    const data = list()
    data.plugins[1].toolViews = ['pi:review', 'codex:report']
    data.plugins[1].toolViewRPCs = ['worker.transcript']
    await reply(Methods.PluginsList, data)
    expect(w.findAll('[data-tool-views]')).toHaveLength(1)
    expect(w.get('[data-plugin="quota"] [data-tool-views]').text()).toContain('pi:review, codex:report')
    expect(w.findAll('[data-tool-view-rpcs]')).toHaveLength(1)
    expect(w.get('[data-plugin="quota"] [data-tool-view-rpcs]').text()).toContain('worker.transcript')
    w.unmount()
  })

  it('queries only while shown, lists real ids and one switch per usage source', async () => {
    const { count, reply, show } = await setup()
    expect(count(Methods.PluginsList)).toBe(0)
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(1)
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['devFlow', 'quota'])
    expect(w.findAll('[data-plugin-name]').map(r => r.text())).toEqual(['Dev Flow', 'Quota'])
    expect(w.text()).toContain('devFlow')
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('host')
    const rows = w.findAll('[data-plugin="quota"] [data-source]')
    expect(rows).toHaveLength(4)
    expect(rows.map((r) => r.find('[data-source-label]').text())).toEqual(['pi codex 5h', 'pi claude 5h', 'pi fable 5h', 'codex codex 5h'])
    expect(rows.map((r) => r.find('[data-source-id]').text())).toEqual(['pi / codex / 5h', 'pi / claude / 5h', 'pi / fable / 5h', 'codex / codex / 5h'])
    expect(w.find('[data-plugin="devFlow"] [data-plugin-description]').text()).toBe('flow')
    // Daemon-wide and local scopes are both spelled out; only quota has meters here.
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('only affect this browser')
    expect(w.findAll('[data-plugin="quota"] [data-meter-toggle]')).toHaveLength(1)
    expect(w.findAll('[data-plugin="devFlow"] [data-meter-toggle]')).toHaveLength(0)
    expect(w.findAll('[data-plugin="devFlow"] [data-source]')).toHaveLength(0)
    expect(count(Methods.UsagePlans)).toBe(0)
    w.unmount()
    expect(count(Methods.UsageUnsubscribe)).toBe(0)
  })

  it('toggles each of the 4 sources independently and never resends a write', async () => {
    const { count, reply, pending, show } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list())
    const boxes = () => w.findAll('[data-plugin="quota"] [data-source-toggle]')
    for (const b of boxes()) await b.trigger('change')
    expect(count(Methods.PluginsSetUsageSource)).toBe(4)
    expect(pending(Methods.PluginsSetUsageSource).map((f) => f.params)).toEqual([
      { id: 'quota', instanceId: 'pi', provider: 'codex', item: '5h', enabled: false },
      { id: 'quota', instanceId: 'pi', provider: 'claude', item: '5h', enabled: false },
      { id: 'quota', instanceId: 'pi', provider: 'fable', item: '5h', enabled: false },
      { id: 'quota', instanceId: 'codex', provider: 'codex', item: '5h', enabled: true },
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
    await flush()
    expect(w.find('[data-plugin-fallback] [data-meter-toggle]').exists()).toBe(true)
    expect(w.find('[data-plugin-toggle]').exists()).toBe(false)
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

    await w.find('[data-plugin="quota"] [data-plugin-toggle]').trigger('change')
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

  it('does not query a daemon without pluginSettingsV1 and keeps the local quota switch', async () => {
    const { count, show } = await setup({ features: ['pluginsV1'] })
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(0)
    expect(w.text()).toContain('cannot manage plugins')
    expect(w.find('[data-plugins-refresh]').exists()).toBe(false)
    const layout = await import('../dashboard/layout')
    await w.find('[data-plugin-fallback] [data-meter-toggle]').trigger('change')
    expect(layout.enabled('meter:quota')).toBe(false)
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('dashboard', [])).toContainEqual({ id: 'meter:quota', hidden: true })
    expect(count(Methods.PluginsSetEnabled) + count(Methods.UsagePlans)).toBe(0)
  })

  it('shows the local quota switch after a failed read; refresh re-reads, empty lists are not unsupported', async () => {
    const { count, fail, reply, show } = await setup()
    const w = await show()
    await fail(Methods.PluginsList, Codes.Unavailable)
    expect(w.find('[data-testid="plugins-error"]').exists()).toBe(true)
    expect(w.find('[data-plugin-fallback] [data-meter-toggle]').exists()).toBe(true)
    await w.find('[data-plugins-refresh]').trigger('click')
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ plugins: [], usageSources: [] }))
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    expect(w.find('[data-testid="plugins-empty"]').text()).toContain('plugins/')
    expect(w.text()).not.toContain('cannot manage plugins')
  })

  it('follows the TUI switch rules: no source cannot start, a running plugin can stop', async () => {
    const { pending, reply, show } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list({ plugins: [
      { id: 'gone', name: '', description: '', enabled: false, active: false, available: false },
      { id: 'stray', name: '', description: '', enabled: false, active: true, available: true },
    ] }))
    const box = (id: string) => w.find(`[data-plugin="${id}"] [data-plugin-toggle]`)
    expect((box('gone').element as HTMLInputElement).disabled).toBe(true)
    expect(w.find('[data-plugin="gone"] [data-plugin-status]').text()).toBe('Source missing')
    expect(w.find('[data-plugin="gone"] [data-plugin-description]').text()).toBe('No description')
    expect((box('stray').element as HTMLInputElement).checked).toBe(true)
    expect(w.find('[data-plugin="stray"] [data-plugin-status]').text()).toBe('Running')
    await box('gone').trigger('change')
    await box('stray').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map((f) => f.params)).toEqual([{ id: 'stray', enabled: false }])
  })

  it('shows the active and file versions, reloads just the selected plugin and refreshes on failure', async () => {
    const { pending, reply, fail, show, count } = await setup({ features: [...FEATURES.features, 'pluginReloadV1'] })
    const w = await show()
    const demo = { id: 'demo', name: 'Demo', description: 'old', active: true, enabled: true, available: true,
      version: '2.0', activeVersion: '1.0', sourceChanged: true }
    await reply(Methods.PluginsList, list({ plugins: [demo] }))
    expect(w.get('[data-plugin-status]').text()).toBe('Reload needed')
    expect(w.get('[data-file-version]').text()).toBe('File 2.0')
    expect(w.get('[data-running-version]').text()).toBe('Running 1.0')
    const reload = () => w.get('[data-plugin-reload]')
    await reload().trigger('click')
    expect(pending(Methods.PluginsReload).map(f => f.params)).toEqual([{ id: 'demo' }])
    expect(reload().attributes('disabled')).toBeDefined()
    expect(w.get('[data-plugin-toggle]').attributes('disabled')).toBeDefined()
    await fail(Methods.PluginsReload, Codes.Backend)
    await reply(Methods.PluginsList, list({ plugins: [{ ...demo, loadError: 'compile' }] }))
    expect(w.get('[data-plugin-status]').text()).toMatch(/Previous version/)
    expect(w.get('[data-plugin-diagnostic]').text()).toContain('Lua syntax error')
    expect(count(Methods.PluginsReload)).toBe(1)
    await reload().trigger('click')
    await reply(Methods.PluginsReload, list({ plugins: [{ ...demo, sourceChanged: false, activeVersion: '2.0' }] }))
    expect(w.get('[data-running-version]').text()).toBe('Running 2.0')
    expect(w.find('[data-plugin-diagnostic]').exists()).toBe(false)
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })

  it('shares each Dashboard switch with the layout and retains saved preferences across unloads', async () => {
    const widgets = [{ kind: 'meter', id: 'devFlow', title: 'Quota' }]
    const { count, reply, show, sock } = await setup({ ...FEATURES, pluginWidgets: widgets })
    const layout = await import('../dashboard/layout')
    const w = await show()
    await reply(Methods.PluginsList, list())
    const box = () => w.find('[data-plugin="devFlow"] [data-meter-toggle]')
    expect((box().element as HTMLInputElement).checked).toBe(true)
    await box().trigger('change')
    expect(layout.enabled('meter:devFlow')).toBe(false)
    expect(layout.activeLayout.value.find(w => w.id === 'meter:devFlow')?.hidden).toBe(true)
    sock().event(Events.PluginsChanged, { widgets: [] })
    await flush(10)
    await reply(Methods.PluginsList, list())
    expect(box().exists()).toBe(false)
    expect(layout.activeLayout.value.some(w => w.id === 'meter:devFlow')).toBe(false)
    sock().event(Events.PluginsChanged, { widgets })
    await flush(10)
    await reply(Methods.PluginsList, list())
    expect((box().element as HTMLInputElement).checked).toBe(false)
    layout.toggleWidget('meter:devFlow')
    await flush()
    expect((box().element as HTMLInputElement).checked).toBe(true)
    expect(w.find('[data-meter-hint]').exists()).toBe(false)
    expect(count(Methods.PluginsSetEnabled) + count(Methods.PluginsSetUsageSource)).toBe(0)
    w.unmount()
  })

  it('accepts camelCase plugin ids in command names', async () => {
    await setup({ features: ['pluginsV1'], pluginCommands: ['devFlow.start', 'Bad.x'] })
    const { pluginCommands } = await import('@/stores/daemon')
    expect([...pluginCommands.value.keys()]).toEqual(['devFlow.start', 'start'])
  })

  it('distinguishes equally titled cards, meters and sidebar registrations with the same local name', async () => {
    const pluginWidgets = [
      { kind: 'card', id: 'devFlow.summary', title: 'Coverage' },
      { kind: 'meter', id: 'devFlow', title: 'Coverage' },
      { kind: 'sidebar', id: 'devFlow.summary', title: 'Coverage' },
    ]
    const { count, reply, show } = await setup({ ...FEATURES, pluginWidgets })
    const w = await show()
    await reply(Methods.PluginsList, list())
    const rows = w.findAll('[data-plugin="devFlow"] [data-widget-toggle]')
    expect(rows.map(row => row.element.parentElement?.textContent?.trim())).toEqual([
      'Show on Dashboard · devFlow.summary · Coverage',
      'Show on Dashboard · devFlow · Coverage',
      'Show in sidebar',
    ])
    await rows[0].trigger('change')
    expect(rows.map(row => (row.element as HTMLInputElement).checked)).toEqual([false, true, true])
    await rows[2].trigger('change')
    expect(rows.map(row => (row.element as HTMLInputElement).checked)).toEqual([false, true, false])
    expect(count(Methods.PluginsSetEnabled) + count(Methods.PluginsSetUsageSource)).toBe(0)
    w.unmount()
  })
})
