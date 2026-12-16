import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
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
  const respond = (extra: { editor?: string; notify?: string } = {}) => reply(Methods.PluginsRun, { panel, ...extra })
  return { connection, sessions, layers, draft, tab, run, respond, stack: layers.ui.layers }
}

const root = '[data-testid="plugin-panel"]'
const item = '[data-testid="plugin-panel-item"]'
const detail = '[data-testid="plugin-panel-detail"]'
const back = '[data-testid="plugin-panel-back"]'

describe('plugin panels', () => {
  it('styles heading, text and meter without changing search or accessible names', async () => {
    const { default: Panel } = await import('./PluginPanelModal.vue')
    const doc = panelDocument({ title: 'Title', tabs: [{ title: 'Main', items: [
      { title: 'One', detail: [{ kind: 'text', text: 'Other' }] },
      { title: 'Two', detail: [
        { kind: 'heading', text: 'Count', spans: [{ text: 'Count', bold: true, tone: 'accent' }] },
        { kind: 'text', text: 'Look here', spans: [{ text: 'Look ', underline: true }, { text: 'here', strike: true }] },
        { kind: 'meter', text: 'Live', value: 0.5, spans: [{ text: 'Live', tone: 'warning' }] },
      ] },
    ] }] })!
    const w = mount(Panel, { props: { panel: doc }, attachTo: document.body })
    try {
      await w.get('input').setValue('ok he')
      expect(w.findAll(item)).toHaveLength(1)
      const preview = w.get(detail)
      expect(preview.get('h3 .font-bold.text-accent').text()).toBe('Count')
      expect(preview.get('.underline').text()).toBe('Look')
      expect(preview.get('.line-through').text()).toBe('here')
      expect(preview.get('.text-warning').text()).toBe('Live')
      expect(preview.get('[role="meter"]').attributes('aria-label')).toBe('Live')
    } finally {
      w.unmount()
    }
  })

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

  it('previews the current item on wide screens without moving focus to the detail', async () => {
    const { default: Panel } = await import('./PluginPanelModal.vue')
    const w = mount(Panel, { props: { panel: panelDocument(panel)! }, attachTo: document.body })
    try {
      const tabs = w.findAll('[role="tab"]')
      const rows = w.findAll(item)
      const list = w.get('[role="tabpanel"]')
      const preview = w.get(detail)
      expect(document.activeElement).toBe(tabs[0].element)
      expect(list.isVisible()).toBe(true)
      expect(preview.text()).toContain('Other')
      expect(rows[0].attributes('aria-current')).toBe('true')
      await tabs[0].trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(rows[0].element)
      preview.element.scrollTop = 55
      await rows[0].trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(rows[1].element)
      expect(rows[0].attributes('aria-current')).toBeUndefined()
      expect(rows[1].attributes('aria-current')).toBe('true')
      expect(preview.get('th').text()).toBe('Label')
      expect(preview.element.scrollTop).toBe(0)
      list.element.scrollTop = 80
      await rows[1].trigger('keydown', { key: 'ArrowRight' })
      expect(document.activeElement).toBe(preview.element)
      expect(list.isVisible()).toBe(true)
      const down = new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })
      expect(preview.element.dispatchEvent(down)).toBe(true)
      await preview.trigger('keydown', { key: 'Escape' })
      expect(w.emitted('close')).toBeUndefined()
      expect(document.activeElement).toBe(rows[1].element)
      expect(list.element.scrollTop).toBe(80)
      await rows[0].trigger('click')
      expect(document.activeElement).toBe(rows[0].element)
      expect(preview.text()).toContain('Other')
      await rows[0].trigger('keydown', { key: 'Enter' })
      expect(document.activeElement).toBe(preview.element)
      await w.get(back).trigger('click')
      expect(document.activeElement).toBe(rows[0].element)
      await w.get('[data-close]').trigger('keydown', { key: 'Tab', shiftKey: true })
      expect(document.activeElement).toBe(w.get(back).element)
      await w.get(back).trigger('keydown', { key: 'Tab' })
      expect(document.activeElement).toBe(w.get('[data-close]').element)
      await tabs[1].trigger('click')
      expect(w.find(detail).exists()).toBe(false)
      expect(w.find(item).exists()).toBe(false)
      expect(list.attributes('tabindex')).toBe('0')
      expect(list.element.scrollTop).toBe(0)
      await list.trigger('keydown', { key: 'Tab' })
      expect(document.activeElement).toBe(w.get('[data-close]').element)
    } finally {
      w.unmount()
    }
  })

  it('filters local fields literally, resets the preview and leaves summary tabs unfiltered', async () => {
    const { default: Panel } = await import('./PluginPanelModal.vue')
    const w = mount(Panel, { props: { panel: panelDocument(panel)! }, attachTo: document.body })
    try {
      const tabs = w.findAll('[role="tab"]')
      const list = w.get('[role="tabpanel"]')
      const input = list.get<HTMLInputElement>('input[type="search"]')
      await w.findAll(item)[1].trigger('click')
      list.element.scrollTop = 100
      w.get(detail).element.scrollTop = 60
      await w.findAll(item)[1].trigger('keydown', { key: '/' })
      expect(document.activeElement).toBe(input.element)
      await input.setValue('oTHer')
      expect(list.element.scrollTop).toBe(0)
      expect(w.get(detail).element.scrollTop).toBe(0)
      expect(w.get(detail).get('h2').text()).toBe('One')
      for (const term of ['tW', '4', '[LiNk](', 'LABEL', '<b>Lit', 'a b']) {
        await input.setValue(term)
        expect(list.get('[role="status"]').text()).toBe('1 / 2')
        expect(w.findAll(item).map(row => row.text())).toEqual(['Two4'])
        expect(w.get(item).attributes('aria-current')).toBe('true')
        expect(w.get(detail).get('h2').text()).toBe('Two')
        expect(document.activeElement).toBe(input.element)
      }
      expect(w.find('b, a').exists()).toBe(false)
      for (const term of ['.*', 'Summary']) {
        await input.setValue(term)
        expect(list.get('[role="status"]').text()).toBe('0 / 2')
        expect(list.text()).toContain('No matches')
        expect(w.find(item).exists()).toBe(false)
        expect(w.find(detail).exists()).toBe(false)
        await input.trigger('keydown', { key: 'Enter' })
        expect(document.activeElement).toBe(input.element)
      }
      const clear = list.get('[aria-label="Clear search"]')
      await w.get('[data-close]').trigger('keydown', { key: 'Tab', shiftKey: true })
      expect(document.activeElement).toBe(clear.element)
      await clear.trigger('keydown', { key: 'Tab' })
      expect(document.activeElement).toBe(w.get('[data-close]').element)
      await clear.trigger('click')
      expect(document.activeElement).toBe(input.element)
      expect(input.element.value).toBe('')
      expect(w.findAll(item)).toHaveLength(2)
      await input.setValue('two')
      await tabs[1].trigger('click')
      expect(list.find('input').exists()).toBe(false)
      await tabs[1].trigger('keydown', { key: '/' })
      expect(document.activeElement).toBe(tabs[1].element)
      await tabs[0].trigger('click')
      expect(list.get<HTMLInputElement>('input').element.value).toBe('')
      expect(w.get(detail).get('h2').text()).toBe('One')
    } finally {
      w.unmount()
    }
  })

  it('respects text editing and IME, then escapes from filtered detail to results, search and close', async () => {
    const { default: Panel } = await import('./PluginPanelModal.vue')
    const { narrow } = await import('@/lib/media')
    narrow.value = true
    const w = mount(Panel, { props: { panel: panelDocument(panel)! }, attachTo: document.body })
    try {
      const tab = w.get('[role="tab"]')
      const input = w.get<HTMLInputElement>('input[type="search"]')
      await tab.trigger('keydown', { key: '/', ctrlKey: true })
      expect(document.activeElement).toBe(tab.element)
      await tab.trigger('keydown', { key: '/' })
      for (const key of ['/', 'Home', 'End', 'ArrowLeft', 'ArrowRight']) {
        const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
        expect(input.element.dispatchEvent(event)).toBe(true)
      }
      await input.trigger('compositionstart')
      input.element.value = 'literal'
      await input.trigger('input')
      for (const key of ['ArrowDown', 'Enter', 'Escape']) await input.trigger('keydown', { key, isComposing: true })
      expect(document.activeElement).toBe(input.element)
      expect(w.findAll(item)).toHaveLength(2)
      expect(w.emitted('close')).toBeUndefined()
      await input.trigger('compositionend')
      expect(w.findAll(item)).toHaveLength(1)
      await input.trigger('keydown', { key: 'ArrowUp' })
      expect(document.activeElement).toBe(w.get(item).element)
      await w.get(item).trigger('keydown', { key: '/' })
      await input.trigger('keydown', { key: 'Enter' })
      expect(w.get(detail).get('h2').text()).toBe('Two')
      expect(w.text()).toContain('1 / 1')
      await w.get(detail).trigger('keydown', { key: '/' })
      expect(document.activeElement).toBe(w.get(detail).element)
      await w.get(detail).trigger('keydown', { key: 'Escape' })
      expect(document.activeElement).toBe(w.get(item).element)
      expect(input.element.value).toBe('literal')
      await w.get(item).trigger('keydown', { key: 'Escape' })
      expect(document.activeElement).toBe(input.element)
      expect(input.element.value).toBe('')
      expect(w.findAll(item)).toHaveLength(2)
      expect(w.emitted('close')).toBeUndefined()
      await input.trigger('keydown', { key: 'Escape' })
      expect(w.emitted('close')).toHaveLength(1)
    } finally {
      w.unmount()
      narrow.value = false
    }
  })

  it('keeps the selected row and reading focus when resizing between panes', async () => {
    const { default: Panel } = await import('./PluginPanelModal.vue')
    const { narrow } = await import('@/lib/media')
    const w = mount(Panel, { props: { panel: panelDocument(panel)! }, attachTo: document.body })
    try {
      const row = w.findAll(item)[1]
      const list = w.get('[role="tabpanel"]')
      await row.trigger('click')
      narrow.value = true
      await nextTick()
      expect(w.find(detail).exists()).toBe(false)
      expect(document.activeElement).toBe(row.element)
      await row.trigger('keydown', { key: 'ArrowRight' })
      expect(list.isVisible()).toBe(false)
      expect(w.text()).toContain('2 / 2')
      const article = w.get(detail).element
      article.scrollTop = 40
      narrow.value = false
      await nextTick()
      expect(list.isVisible()).toBe(true)
      expect(row.attributes('aria-current')).toBe('true')
      expect(document.activeElement).toBe(article)
      expect(article.scrollTop).toBe(40)
      narrow.value = true
      await nextTick()
      expect(list.isVisible()).toBe(false)
      expect(document.activeElement).toBe(article)
      await w.get(detail).trigger('keydown', { key: 'Escape' })
      expect(document.activeElement).toBe(row.element)
      narrow.value = false
      await nextTick()
      expect(w.get(detail).get('h2').text()).toBe('Two')
      await row.trigger('keydown', { key: 'Enter' })
      ;(w.get(back).element as HTMLButtonElement).focus()
      narrow.value = true
      await nextTick()
      await nextTick()
      expect(document.activeElement).toBe(w.get(detail).element)
    } finally {
      w.unmount()
      narrow.value = false
    }
  })

  it('sends epoch zero and drills into a plain-text document inside one narrow modal', async () => {
    const env = await setup()
    const done = env.run()
    expect((await env.respond()).params).toEqual({ name: 'demo.show', args: 'args', session: 's1', bindingEpoch: 0 })
    await done
    expect(env.stack).toHaveLength(1)
    const layer = env.stack[0]
    const { narrow } = await import('@/lib/media')
    narrow.value = true
    const w = mount(layer.component, { props: layer.props, attachTo: document.body })
    try {
      const dialog = w.get('[role="dialog"]').element
      expect(w.get(root).text()).toContain('Overview')
      expect(w.find(detail).exists()).toBe(false)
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
      await w.get(back).trigger('click')
      expect(document.activeElement).toBe(rows[0].element)
      await rows[0].trigger('keydown', { key: 'Escape' })
      expect(w.emitted('close')).toHaveLength(1)
    } finally {
      w.unmount()
      narrow.value = false
      env.layers.closeLayer(layer.id)
    }
  })

  it.each(['unsent', ''])('drops a delayed panel after editing the draft to "%s" but keeps notifications', async draft => {
    const env = await setup()
    const done = env.run()
    env.sessions.setDraft(env.tab.id, 'unsent')
    if (!draft) env.sessions.setDraft(env.tab.id, '')
    await env.respond({ notify: 'Finished' })
    await done
    expect(env.tab.draft).toBe(draft)
    expect(env.layers.ui.toasts.at(-1)?.text).toBe('Finished')
    expect(env.stack).toHaveLength(0)
  })

  it('opens the panel alongside editor text from the same reply', async () => {
    const env = await setup()
    const done = env.run()
    await env.respond({ editor: 'Generated' })
    await done
    expect(env.tab.draft).toBe('Generated')
    expect(env.stack).toHaveLength(1)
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
