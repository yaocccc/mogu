import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { installFeatures } from '@/features'
import * as i18n from '@/lib/i18n'
import { Codes, Events, Methods } from '@/protocol/types'
import type { Frame, PluginList } from '@/protocol/types'
import * as connection from '@/stores/connection'
import * as daemonStore from '@/stores/daemon'
import { flush, info, resetTestPage, scriptedSockets } from '../../../tests/helpers'
import * as plugins from './plugins'
import PluginsSection from './PluginsSection.vue'
import SettingsModal from './SettingsModal.vue'

async function setup(infoFields: Record<string, unknown> = {}) {
  resetTestPage()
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
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000' })
  await open()
  await ready
  const count = (method: string) => sock().sent.filter((f) => f.method === method).length
  const show = async () => {
    const w = mount(PluginsSection)
    await flush(10)
    return w
  }
  const showSettings = async (section: string) => {
    installFeatures()
    const w = mount(SettingsModal)
    await w.get(`[data-testid="settings-tab-${section}"]`).trigger('click')
    await flush(10)
    return w
  }
  return { connection, plugins, sock, reply, fail, pending: all, open, count, show,
    showUsage: () => showSettings('usage'), showTools: () => showSettings('backend-tools') }
}

function list(over: Partial<PluginList> = {}): PluginList {
  return {
    plugins: [
      { id: 'devFlow', name: 'Dev Flow', description: 'flow', enabled: false, active: false, available: true },
      { id: 'quota', name: 'Quota', description: 'quota', enabled: true, active: true, available: true },
    ],
    ...over,
  }
}

beforeEach(() => vi.useRealTimers())

describe('backend tools settings', () => {
  const fixed = { instanceId: 'one', label: 'Local', tools: ['Read'], customNames: false, disabledTools: [] }
  const custom = { instanceId: 'two', label: 'Remote', tools: [], customNames: true, disabledTools: ['extra:run'] }

  it('keeps instances without tool filtering selectable without offering changes', async () => {
    const { showTools, reply, count } = await setup()
    const w = await showTools()
    const unsupported = { ...fixed, instanceId: 'three', tools: [] }
    await reply(Methods.BackendTools, { instances: [fixed, unsupported, { ...custom, disabledTools: [] }] })
    const panel = w.get('[data-section="backend-tools"]')
    const select = panel.get<HTMLSelectElement>('select')
    await select.setValue('three')
    expect(select.element.value).toBe('three')
    expect(panel.text()).toContain('Mogu cannot disable tools for this instance.')
    expect(panel.text()).not.toContain('Changes are saved')
    expect(panel.find('form, input, button').exists()).toBe(false)
    await select.setValue('two')
    expect(panel.text()).toContain('Changes are saved')
    expect(panel.find('form input').exists()).toBe(true)
    expect(count(Methods.BackendSetToolDisabled)).toBe(0)
    w.unmount()
  })

  it('keeps an exact custom name after failure and checks saved state without repeating the write', async () => {
    const { showTools, reply, fail, sock, pending, count } = await setup()
    const w = await showTools()
    await reply(Methods.BackendTools, { instances: [custom] })
    const input = w.get<HTMLInputElement>('form input')
    for (const invalid of ['bad,*', ' plugin.tool', 'plugin.tool ']) {
      await input.setValue(invalid)
      expect(w.get<HTMLButtonElement>('form button').element.disabled).toBe(true)
    }
    await input.setValue('plugin.tool')
    await w.get('form').trigger('submit')
    expect(pending(Methods.BackendSetToolDisabled)[0].params).toEqual({
      instanceId: 'two', tool: 'plugin.tool', disabled: true,
    })
    sock().event(Events.BackendToolsChanged, {})
    await fail(Methods.BackendSetToolDisabled, Codes.Unavailable)
    await reply(Methods.BackendTools, { instances: [custom] })
    expect(count(Methods.BackendSetToolDisabled)).toBe(1)
    expect(input.element.value).toBe('plugin.tool')
    await w.get('form').trigger('submit')
    await reply(Methods.BackendSetToolDisabled, { instances: [{ ...custom, disabledTools: ['plugin.tool'] }] })
    expect(input.element.value).toBe('')
    expect(w.get('[data-tool="plugin.tool"]').text()).toContain('Disabled')
    w.unmount()
  })

  it('saves explicit exclusions, keeps the instance on invalidation and can undo custom exclusions', async () => {
    const { showTools, reply, sock, pending } = await setup()
    const w = await showTools()
    await reply(Methods.BackendTools, { instances: [fixed, custom] })
    const panel = w.get('[data-section="backend-tools"]')
    expect(panel.get('option').text()).toMatch(/Local.*one/)
    expect(panel.find('form').exists()).toBe(false)
    const toggle = panel.get<HTMLButtonElement>('[data-tool="Read"]')
    await toggle.trigger('click')
    expect(toggle.element.disabled).toBe(true)
    expect(pending(Methods.BackendSetToolDisabled).map(f => f.params)).toEqual([
      { instanceId: 'one', tool: 'Read', disabled: true },
    ])
    await reply(Methods.BackendSetToolDisabled, { instances: [{ ...fixed, disabledTools: ['Read'] }, custom] })
    expect(toggle.text()).toContain('Disabled')
    await panel.get('select').setValue('two')
    sock().event(Events.BackendToolsChanged, {})
    await reply(Methods.BackendTools, { instances: [custom, fixed] })
    await panel.get('[data-tool="extra:run"]').trigger('click')
    expect(pending(Methods.BackendSetToolDisabled).map(f => f.params)).toEqual([
      { instanceId: 'two', tool: 'extra:run', disabled: false },
    ])
    w.unmount()
  })
})

describe('built-in plan quota settings', () => {

  const off = { available: true, enabled: false, sources: [] }
  const source = { instanceId: 'pi', provider: 'codex', item: '5h', enabled: true, label: 'Codex' }
  const on = { available: true, enabled: true, sources: [source, { ...source, instanceId: 'other' }] }

  it('enables discovery and selects by the whole source identity, not a plugin id or label', async () => {
    const { showUsage, reply, sock, pending } = await setup({})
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

  it('shows and toggles each native source once, without touching plugins', async () => {
    const { showUsage, reply, pending, sock } = await setup()
    const w = await showUsage()
    const sources = [
      { instanceId: 'pi', provider: 'codex', item: '5h', enabled: true },
      { instanceId: 'pi', provider: 'claude', item: '5h', enabled: true },
      { instanceId: 'pi', provider: 'fable', item: '5h', enabled: true },
      { instanceId: 'codex', provider: 'codex', item: '5h', enabled: false },
    ].map(s => ({ ...s, label: s.instanceId + ' ' + s.provider + '\x1b[31m\n' + s.item }))
    await reply(Methods.UsageSettings, { ...on, sources })
    const boxes = () => w.findAll<HTMLInputElement>('[data-usage-source]')
    expect(boxes()).toHaveLength(4)
    for (const [i, s] of sources.entries()) {
      const { instanceId, provider, item, enabled } = s
      const box = boxes()[i]
      const label = box.element.closest('label')!.textContent!
      expect(label).toContain([instanceId, provider, item].join(' '))
      expect(label).toContain([instanceId, provider, item].join(' / '))
      await box.trigger('change')
      expect(box.element.disabled).toBe(true)
      await box.trigger('change')
      expect(pending(Methods.UsageSetSource).map(f => f.params)).toEqual([{ instanceId, provider, item, enabled: !enabled }])
      s.enabled = !enabled
      await reply(Methods.UsageSetSource, { ...on, sources })
      expect(boxes().map(b => b.element.checked)).toEqual(sources.map(row => row.enabled))
    }
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual([
      Methods.UsageSettings, ...Array(4).fill(Methods.UsageSetSource),
    ])
    w.unmount()
  })

  it('keeps the saved preference read-only when unavailable and the Dashboard switch local even without a widget', async () => {
    const { showUsage, reply, sock, show } = await setup({})
    const { savePref, loadPref } = await import('@/stores/prefs')
    savePref('dashboard', [{ id: 'meter:quota', hidden: true }, { id: 'meter:planUsage', hidden: true }])
    const layout = await import('../dashboard/layout')
    layout.loadDashboardPrefs()
    const w = await showUsage()
    await reply('usage.settings', { ...on, available: false })
    expect(w.text()).toContain('--no-plan-usage')
    const toggle = w.get<HTMLInputElement>('[data-usage-toggle]')
    expect(toggle.element.checked).toBe(true)
    expect(toggle.element.disabled).toBe(true)
    expect(w.get<HTMLInputElement>('[data-usage-source]').element.disabled).toBe(true)
    await toggle.trigger('change')
    await w.get('[data-usage-source]').trigger('change')
    const local = w.get<HTMLInputElement>('[data-meter-toggle]')
    expect(local.element.checked).toBe(false)
    await local.trigger('change')
    expect(loadPref('dashboard', [])).toContainEqual({ id: 'meter:quota' })
    expect(layout.enabled('meter:planUsage')).toBe(false)
    w.unmount()
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual(['usage.settings'])
    const plugins = await show()
    await reply(Methods.PluginsList, list({ plugins: [] }))
    expect(plugins.find('[data-plugin-fallback]').exists()).toBe(false)
    expect(plugins.find('[data-usage-toggle]').exists()).toBe(false)
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual(['usage.settings', Methods.PluginsList])
    plugins.unmount()
  })

  it('identifies the foreground daemon by hostname and port without exposing URL details', async () => {
    const { showUsage, reply, connection } = await setup({ hostname: 'chat-box' })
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
    const { showUsage, reply, fail, sock, connection, open, count } = await setup({})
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
})

describe('plugin settings', () => {
  it('lists the declared backend and tool names for active plugin views', async () => {
    const { reply, show } = await setup()
    const w = await show()
    const data = list()
    data.plugins[1].toolViews = ['pi:review', 'codex:report']
    await reply(Methods.PluginsList, data)
    expect(w.findAll('[data-tool-views]')).toHaveLength(1)
    expect(w.get('[data-plugin="quota"] [data-tool-views]').text()).toContain('pi:review, codex:report')
    w.unmount()
  })

  it('queries only while shown, lists real plugin IDs separately from usage settings', async () => {
    const { count, reply, pending, show } = await setup()
    expect(count(Methods.PluginsList)).toBe(0)
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(1)
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['devFlow', 'quota'])
    expect(w.findAll('[data-plugin-name]').map(r => r.text())).toEqual(['Dev Flow', 'Quota'])
    expect(w.text()).toContain('devFlow')
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('host')
    // Daemon-wide and local scopes are both spelled out.
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('only affect this browser')
    expect(w.find('[data-usage-source]').exists()).toBe(false)
    expect(count(Methods.UsagePlans)).toBe(0)
    await w.get('[data-plugin="devFlow"] [data-plugin-toggle]').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map(f => f.params)).toEqual([{ id: 'devFlow', enabled: true }])
    const updated = list()
    updated.plugins[0].enabled = updated.plugins[0].active = true
    await reply(Methods.PluginsSetEnabled, updated)
    expect(w.get<HTMLInputElement>('[data-plugin="devFlow"] [data-plugin-toggle]').element.checked).toBe(true)
    expect(count(Methods.UsageSetSource)).toBe(0)
    w.unmount()
    expect(count(Methods.UsageUnsubscribe)).toBe(0)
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
    expect(w.find('[data-plugin-toggle]').exists()).toBe(false)
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    connection.retryNow()
    await open()
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    expect(count(Methods.PluginsList)).toBe(1)
    old.reply(write.id!, list({ plugins: [] })) // late reply of the old connection
    await flush(10)
    expect(plugins.pluginSettings.loaded).toBe(false)
    expect(plugins.pluginSettings.plugins).toEqual([])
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
    await reply(Methods.PluginsList, list())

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

  it('keeps plugin controls separate from quota after a failed read; refresh re-reads, empty lists are not unsupported', async () => {
    const { count, fail, reply, show } = await setup()
    const w = await show()
    await fail(Methods.PluginsList, Codes.Unavailable)
    expect(w.find('[data-testid="plugins-error"]').exists()).toBe(true)
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    await w.find('[data-plugins-refresh]').trigger('click')
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ plugins: [] }))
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
    expect(w.find('[data-plugin="stray"] [data-plugin-status]').text()).toBe('Running · disabled in config')
    expect(w.find('[data-plugin-reload]').exists()).toBe(false)
    await box('gone').trigger('change')
    await box('stray').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map((f) => f.params)).toEqual([{ id: 'stray', enabled: false }])
  })

  it('shows the active and file versions, reloads just the selected plugin and refreshes on failure', async () => {
    const { pending, reply, fail, show, count } = await setup()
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
    const { count, reply, show, sock } = await setup({ pluginWidgets: widgets })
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
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })

  it('accepts camelCase plugin ids in command names', async () => {
    await setup({ pluginCommands: ['devFlow.start', 'Bad.x'] })
    const { pluginCommands } = await import('@/stores/daemon')
    expect([...pluginCommands.value.keys()]).toEqual(['devFlow.start', 'start'])
  })

  it('distinguishes equally titled cards, meters and sidebar registrations with the same local name', async () => {
    const pluginWidgets = [
      { kind: 'card', id: 'devFlow.summary', title: 'Coverage' },
      { kind: 'meter', id: 'devFlow', title: 'Coverage' },
      { kind: 'sidebar', id: 'devFlow.summary', title: 'Coverage' },
    ]
    const { count, reply, show } = await setup({ pluginWidgets })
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
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })

  it('syncs card and sidebar visibility across Plugins and Dashboard settings tabs and preserves order across reloads', async () => {
    const pluginWidgets = [
      { kind: 'card', id: 'todo.tasks', title: 'Todo' },
      { kind: 'sidebar', id: 'todo.tasks', title: 'Todo' },
      { kind: 'card', id: 'buildStats.usage', title: 'Build progress' },
      { kind: 'card', id: 'buildStats.queue', title: 'Build queue' },
      { kind: 'card', id: 'storage.usage', title: 'Disk usage' },
    ]
    const { reply, sock, count } = await setup({ pluginWidgets })
    const layout = await import('../dashboard/layout')
    installFeatures()
    const w = mount(SettingsModal)
    await w.get('[data-testid="settings-tab-plugins"]').trigger('click')
    await flush(10)
    await reply(Methods.PluginsList, list({
      plugins: [
        { id: 'todo', name: 'Todo', description: '', enabled: true, active: true, available: true },
        { id: 'buildStats', name: 'Build', description: '', enabled: true, active: true, available: true },
        { id: 'storage', name: 'Storage', description: '', enabled: true, active: true, available: true },
      ],
    }))
    const toggle = (id: string) => w.get<HTMLInputElement>(`[data-widget-toggle="${id}"]`)
    await toggle('card:todo.tasks').setValue(false)
    await toggle('card:buildStats.queue').setValue(false)
    await toggle('card:storage.usage').setValue(false)
    await toggle('sidebar:todo.tasks').setValue(false)
    expect(layout.enabled('card:todo.tasks')).toBe(false)
    expect(layout.enabled('card:buildStats.usage')).toBe(true)
    expect(layout.enabled('card:buildStats.queue')).toBe(false)
    expect(layout.enabled('card:storage.usage')).toBe(false)

    await w.get('[data-testid="settings-tab-dashboard"]').trigger('click')
    await flush(10)
    expect(w.find('[data-widget="plugin-meters"]').exists()).toBe(false)
    const todoRow = () => w.get('[data-widget="card:todo.tasks"]')
    expect(todoRow().get<HTMLInputElement>('input').element.checked).toBe(false)
    await todoRow().get<HTMLInputElement>('input').setValue(true)
    const up = todoRow().get<HTMLButtonElement>('[data-testid="move-up"]')
    while (!up.element.disabled) await up.trigger('click')
    expect(layout.visibleWidgets()[0]).toBe('card:todo.tasks')

    // Disable then re-enable the plugin via plugins.changed: position stays pinned at the top.
    sock().event(Events.PluginsChanged, { widgets: pluginWidgets.filter(item => !item.id.startsWith('todo.')) })
    await flush(10)
    expect(w.find('[data-widget="card:todo.tasks"]').exists()).toBe(false)
    await w.get('[data-widget="card:buildStats.usage"] input').setValue(false)
    sock().event(Events.PluginsChanged, { widgets: pluginWidgets })
    await flush(10)
    expect(w.find('[data-widget="card:todo.tasks"]').exists()).toBe(true)
    expect(layout.visibleWidgets()[0]).toBe('card:todo.tasks')
    expect(layout.enabled('card:buildStats.usage')).toBe(false)
    await w.get('[data-testid="settings-tab-plugins"]').trigger('click')
    await flush(10)
    await reply(Methods.PluginsList, list({
      plugins: [
        { id: 'todo', name: 'Todo', description: '', enabled: true, active: true, available: true },
        { id: 'buildStats', name: 'Build', description: '', enabled: true, active: true, available: true },
        { id: 'storage', name: 'Storage', description: '', enabled: true, active: true, available: true },
      ],
    }))
    expect(toggle('card:todo.tasks').element.checked).toBe(true)
    expect(toggle('sidebar:todo.tasks').element.checked).toBe(false)
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })
})
