import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { Methods, type PluginPanel } from '@/protocol/types'
import { connectTestDaemon, loadPageStores, scriptedSockets, snapshot, trackRequests } from '../../../tests/helpers'
import { panelDocument } from './panel'

const panel: PluginPanel = {
  title: '\x1b[1mOverview\x1b[0m',
  tabs: [
    {
      title: 'Fi\x1b[31mrst',
      blocks: [
        { kind: 'heading', text: 'Summary\u202e' },
        { kind: 'text', text: 'Line\n<img src=x>\x1b]0;hidden\x07' },
        { kind: 'meter', text: 'Rate\x1b[0m', value: 0.375 },
        { kind: 'meter', text: 'Empty' },
      ],
      items: [
        { title: 'One', detail: [{ kind: 'text', text: 'Other' }] },
        { title: 'Tw\x1b[0mo', value: '4\x1b[0m', detail: [
          { kind: 'table', rows: [['Label\x1b[0m', 'Value'], ['<b>literal</b>', 'A\x00B']] },
          { kind: 'text', text: '[link](https://example.org)' },
        ] },
      ],
    },
    { title: 'Second', blocks: [{ kind: 'meter', text: 'Full', value: 1 }] },
  ],
}

async function setup(enabled = true) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const { connection, daemonStore, workspace, sessions } = await loadPageStores()
  const layers = await import('@/stores/ui')
  const { runPlugin } = await import('../composer/plugins')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await connectTestDaemon(connection, sock, {
    features: ['logicalSessionsV1', 'pluginsV1', ...(enabled ? ['pluginPanelsV1'] : [])], pluginCommands: ['demo.show'],
  })
  const { reply } = trackRequests(sock)
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  const draft = sessions.newDraft()
  const tab = sessions.openSession({ session: 's1' })!
  await reply(Methods.SessionSubscribe, snapshot('s1', 1, []))
  sessions.activate(tab.id)
  const run = () => runPlugin(sessions.activeTab.value!, '/demo.show args', 'demo.show')
  const respond = () => reply(Methods.PluginsRun, { panel })
  return { connection, sessions, layers, draft, tab, run, respond, stack: layers.ui.layers }
}

const root = '[data-testid="plugin-panel"]'
const item = '[data-testid="plugin-panel-item"]'
const detail = '[data-testid="plugin-panel-detail"]'

describe('plugin panels', () => {
  it('ignores unusable documents and unsupported blocks, and bounds meter fractions', () => {
    expect(panelDocument({ title: 'Empty', tabs: [] })).toBeUndefined()
    const input = { title: 'Mixed', tabs: [{ title: 'Data', blocks: [
      null, { kind: 'html', text: '<img>' }, { kind: 'table', rows: [null] },
      { kind: 'meter', text: 'Low', value: -1 }, { kind: 'meter', text: 'High', value: 5 },
    ] }] }
    expect(panelDocument(input as PluginPanel)?.tabs[0].blocks).toEqual([
      { kind: 'meter', text: 'Low', value: 0 }, { kind: 'meter', text: 'High', value: 1 },
    ])
  })

  it('omits both fields on drafts and legacy daemons; a local panel does not need a session', async () => {
    for (const enabled of [false, true]) {
      const env = await setup(enabled)
      if (enabled) env.sessions.activate(env.draft.id)
      const done = env.run()
      expect((await env.respond()).params).toEqual({ name: 'demo.show', args: 'args' })
      await done
      expect(env.stack).toHaveLength(enabled ? 1 : 0)
    }
  })

  it('sends epoch zero and navigates a plain-text document inside one modal', async () => {
    const env = await setup()
    const done = env.run()
    expect((await env.respond()).params).toEqual({ name: 'demo.show', args: 'args', session: 's1', bindingEpoch: 0 })
    await done
    expect(env.stack).toHaveLength(1)
    const layer = env.stack[0]
    const w = mount(layer.component, { props: layer.props, attachTo: document.body })
    try {
      const dialog = w.get('[role="dialog"]').element
      expect(w.get(root).text()).toContain('Overview')
      expect(w.get('h3').text()).toBe('Summary')
      expect(w.get('p').text()).toBe('Line\n<img src=x>')
      expect(w.find('img').exists()).toBe(false)
      expect(w.text().indexOf('Summary')).toBeLessThan(w.text().indexOf('One'))
      expect(w.findAll('[role="meter"]').map(el => el.attributes('aria-valuenow'))).toEqual(['0.375', '0'])
      expect(w.text()).toContain('Rate38%')
      expect(w.text()).toContain('Empty0%')
      const tabs = w.findAll('[role="tab"]')
      expect(tabs[0].text()).toBe('First')
      await tabs[1].trigger('click')
      expect(tabs[1].attributes('aria-selected')).toBe('true')
      expect(w.text()).toContain('Full100%')
      expect(w.find(item).exists()).toBe(false)
      await tabs[1].trigger('keydown', { key: 'ArrowLeft' })
      const list = w.get('[role="tabpanel"]').element
      const rows = w.findAll(item)
      expect(rows[1].text()).toBe('Two4')
      await tabs[0].trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(rows[0].element)
      await rows[0].trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(rows[1].element)
      list.scrollTop = 130
      await rows[1].trigger('keydown', { key: 'Enter' })
      expect(w.findAll('[role="dialog"]')).toHaveLength(1)
      expect(w.get('[role="dialog"]').element).toBe(dialog)
      expect(w.get('[role="tabpanel"]').isVisible()).toBe(false)
      expect(w.get(detail).get('th').text()).toBe('Label')
      expect(w.get(detail).findAll('td').map(cell => cell.text())).toEqual(['<b>literal</b>', 'A B'])
      expect(w.get(detail).find('b, a').exists()).toBe(false)
      await w.get(detail).trigger('keydown', { key: 'Tab' })
      expect(document.activeElement).toBe(w.get('[data-close]').element)
      await w.get('[data-close]').trigger('keydown', { key: 'Tab', shiftKey: true })
      expect(document.activeElement).toBe(w.get(detail).element)
      list.scrollTop = 0
      await w.get(detail).trigger('keydown', { key: 'Escape' })
      expect(w.emitted('close')).toBeUndefined()
      expect(document.activeElement).toBe(rows[1].element)
      expect(list.scrollTop).toBe(130)
      await rows[0].trigger('click')
      expect(w.get(detail).text()).toContain('Other')
      await w.get('[data-testid="plugin-panel-back"]').trigger('click')
      expect(document.activeElement).toBe(rows[0].element)
      await rows[0].trigger('keydown', { key: 'Escape' })
      expect(w.emitted('close')).toHaveLength(1)
    } finally {
      w.unmount()
      env.layers.closeLayer(layer.id)
    }
  })

  it('drops superseded runs and replies after switching away and back or rebinding', async () => {
    const env = await setup()
    const a = env.run()
    const b = env.run()
    await env.respond()
    await a
    expect(env.stack).toHaveLength(0)
    env.sessions.activate(env.draft.id)
    env.sessions.activate(env.tab.id)
    await env.respond()
    await b
    expect(env.stack).toHaveLength(0)
    const c = env.run()
    env.tab.snapshot = snapshot('s1', 2, [], { bindingEpoch: 7 })
    await env.respond()
    await c
    expect(env.stack).toHaveLength(0)
    const d = env.run()
    expect((await env.respond()).params).toMatchObject({ session: 's1', bindingEpoch: 7 })
    await d
    expect(env.stack).toHaveLength(1)
    env.tab.snapshot = snapshot('s1', 3, [], { bindingEpoch: 8 })
    expect(env.stack).toHaveLength(0)
  })

  it('never stacks or replaces dialogs, and retires on tab change and disconnect', async () => {
    const env = await setup()
    const waiting = env.run()
    const other = env.layers.openLayer({})
    await env.respond()
    await waiting
    expect(env.stack.map(l => l.id)).toEqual([other])
    env.layers.closeLayer(other)
    const show = async () => {
      const done = env.run()
      await env.respond()
      await done
      expect(env.stack).toHaveLength(1)
    }
    await show()
    const id = env.stack[0].id
    await show()
    expect(env.stack[0].id).toBe(id)
    const next = env.layers.openLayer({})
    expect(env.stack.map(l => l.id)).toEqual([next])
    env.layers.closeLayer(next)
    await show()
    env.sessions.activate(env.draft.id)
    expect(env.stack).toHaveLength(0)
    env.sessions.activate(env.tab.id)
    await show()
    env.connection.disconnect()
    expect(env.stack).toHaveLength(0)
  })
})
