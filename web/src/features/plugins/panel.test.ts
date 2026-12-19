import { mount, type VueWrapper } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { nextTick, type Ref } from 'vue'
import { Methods, type PluginView } from '@/protocol/types'
import { bootTestPage, snapshot } from '../../../tests/helpers'
import { legacyText } from './panel'

const view: PluginView = {
  title: '\x1b[1mOverview\x1b[0m', container: 'modal',
  blocks: [{ kind: 'tabs', tabs: [
    {
      key: 'first', title: 'Fi\x1b[31mrst',
      blocks: [
        { kind: 'heading', text: 'Summary\u202e' },
        { kind: 'text', text: 'Line\n<img src=x>\x1b]0;hidden\x07' },
        { kind: 'meter', label: 'Rate\x1b[0m', percent: 38 },
        { kind: 'meter', label: 'Empty', percent: 0 },
        { kind: 'list', rows: [
          { key: 'a', spans: [{ text: 'One' }], blocks: [{ kind: 'text', text: 'Other' }] },
          { key: 'b', spans: [{ text: 'Tw\x1b[0mo' }], meta: [{ text: '4\x1b[0m' }], collapsed: true, blocks: [
            { kind: 'table', table: [['Label\x1b[0m', 'Value'], ['<b>literal</b>', 'A\x00B']] },
            { kind: 'text', text: '[link](https://example.org)' },
          ] },
        ] },
      ],
    },
    { key: 'second', title: 'Second', blocks: [{ kind: 'meter', label: 'Full', percent: 100 }] },
  ] }],
}

async function setup(enabled = true, legacyPanels = false) {
  const { connection, sessions, reply } = await bootTestPage({
    features: ['logicalSessionsV1', 'pluginsV1', ...(enabled ? ['pluginBlocksV1'] : legacyPanels ? ['pluginPanelsV1'] : [])], pluginCommands: ['demo.show'],
  })
  const layers = await import('@/stores/ui')
  const { runPlugin } = await import('../composer/plugins')
  const draft = sessions.newDraft()
  const tab = sessions.openSession({ session: 's1' })!
  await reply(Methods.SessionSubscribe, snapshot('s1', 1, []))
  sessions.activate(tab.id)
  const run = () => runPlugin(sessions.activeTab.value!, '/demo.show args', 'demo.show')
  const respond = (extra: { editor?: string; notify?: string; open?: PluginView } = {}) => reply(Methods.PluginsRun, { open: view, ...extra })
  return { connection, sessions, reply, layers, draft, tab, run, respond, stack: layers.ui.layers }
}

const root = '[data-testid="plugin-panel"]'
const item = '[data-testid="plugin-panel-item"]'
const detail = '[data-testid="plugin-panel-detail"]'
const back = '[data-testid="plugin-panel-back"]'

/** Mounts the modal for body, then unmounts it and restores the wide layout. */
async function withPanel(body: (w: VueWrapper, narrow: Ref<boolean>) => Promise<void>, doc = view, startNarrow = false) {
  const { default: Panel } = await import('./PluginViewShell.vue')
  const { narrow } = await import('@/lib/media')
  narrow.value = startNarrow
  const w = mount(Panel, { props: { view: doc }, attachTo: document.body })
  try {
    await body(w, narrow)
  } finally {
    w.unmount()
    narrow.value = false
  }
}

describe('plugin panels', () => {
  it('styles heading, text and meter without changing search or accessible names', async () => {
    const doc: PluginView = { container: 'modal', title: 'Title', blocks: [{ kind: 'list', rows: [
      { spans: [{ text: 'One' }], blocks: [{ kind: 'text', text: 'Other' }] },
      { spans: [{ text: 'Two' }], blocks: [
        { kind: 'heading', text: 'Count', spans: [{ text: 'Count', bold: true, tone: 'accent' }] },
        { kind: 'text', text: 'Look here', spans: [{ text: 'Look ', underline: true }, { text: 'here', strike: true }] },
        { kind: 'meter', label: 'Live', percent: 50, spans: [{ text: 'Live', tone: 'warning' }] },
      ] },
    ] }] }
    await withPanel(async w => {
      await w.get('input').setValue('ok he')
      expect(w.findAll(item)).toHaveLength(1)
      const preview = w.get(detail)
      expect(preview.get('h3 .font-bold.text-accent').text()).toBe('Count')
      expect(preview.get('.underline').text()).toBe('Look')
      expect(preview.get('.line-through').text()).toBe('here')
      expect(preview.get('.text-warning').text()).toBe('Live')
      expect(preview.get('[role="meter"]').attributes('aria-label')).toBe('Live')
    }, doc)
  })

  it('flattens legacy results as sanitized text only, skipping unusable blocks and bounding meter fractions', async () => {
    expect(legacyText({ title: 'Empty', tabs: [] })).toBe('')
    const panel = { title: 'Mixed', tabs: [{ title: 'Data', blocks: [
      null, { kind: 'html', text: '<img>' }, { kind: 'table', rows: [null] },
      { kind: 'meter', text: 'Low', value: -1 }, { kind: 'meter', text: 'High', value: 5 },
    ], items: [{ title: 'Entry', value: '7', detail: [{ kind: 'table', rows: [['Label', 'Value'], ['a', 'b\x1b[0m']] }] }] }] }
    const env = await setup(false, true)
    const done = env.run()
    expect((await env.reply(Methods.PluginsRun, { panel })).params)
      .toEqual({ name: 'demo.show', args: 'args', session: 's1', bindingEpoch: 0 })
    await done
    const layer = env.stack[0]
    const w = mount(layer.component, { props: layer.props })
    expect(w.find('img, table, [role="tab"], [role="meter"]').exists()).toBe(false)
    expect(w.text()).toMatch(/Mixed.*Data.*Low.*0%.*High.*100%.*Entry.*7.*Label.*Value.*a.*b/s)
    expect(w.text()).not.toMatch(/<img>|\x1b/)
    w.unmount()
    env.layers.closeLayer()
  })

  it('opens a read-only inspector over the current page, drops it on an epoch change', async () => {
    const env = await setup()
    env.layers.pushInspector({ key: 'prior', title: 'Prior', component: {} })
    const done = env.run()
    await env.respond({ open: { ...view, container: 'inspector' } })
    await done
    expect(env.stack).toHaveLength(0)
    const pages = env.layers.ui.inspector
    expect(pages.map(p => p.title)).toEqual(['Prior', 'Overview'])
    const w = mount(pages[1].component, { props: pages[1].props, attachTo: document.body })
    expect(w.find('[role="dialog"]').exists()).toBe(false)
    await w.get('input').setValue('literal')
    expect(w.findAll(item)).toHaveLength(1)
    await w.get(item).trigger('click')
    expect(w.get(detail).text()).toContain('A B')
    await w.get(detail).trigger('keydown', { key: 'Escape' })
    expect(document.activeElement).toBe(w.get(item).element)
    env.tab.snapshot = snapshot('s1', 2, [], { bindingEpoch: 3 })
    expect(pages.map(p => p.key)).toEqual(['prior'])
    w.unmount()
  })

  it('omits both fields on drafts and legacy daemons; a local panel does not need a session', async () => {
    for (const enabled of [false, true]) {
      const env = await setup(enabled)
      if (enabled) env.sessions.activate(env.draft.id)
      const done = env.run()
      expect((await env.respond()).params).toEqual({ name: 'demo.show', args: 'args', ...(enabled && { blocks: true }) })
      await done
      expect(env.stack).toHaveLength(enabled ? 1 : 0)
    }
  })

  it('previews the current item on wide screens without moving focus to the detail', async () => {
    await withPanel(async w => {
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
    })
  })

  it('filters local fields literally, resets the preview and leaves summary tabs unfiltered', async () => {
    await withPanel(async w => {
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
    })
  })

  it('indexes all sections of the active page and mounts only the selected breakdown', async () => {
    const rows = Array.from({ length: 120 }, (_, i) => ({
      key: String(i), spans: [{ text: 'Row ' + i }], hint: [{ text: 'hint-' + i }], meta: [{ text: 'meta-' + i }],
      blocks: [{ kind: 'section' as const, collapsed: true, label: 'Breakdown', blocks: [
        { kind: 'field' as const, label: 'Estimate', text: 'nested-' + i },
      ] }],
    }))
    const doc: PluginView = { title: 'Title', container: 'modal', blocks: [{ kind: 'tabs', tabs: [
      { key: 'items', title: 'Entries', blocks: [
        { kind: 'list', rows: rows.slice(0, 60) },
        { kind: 'section', label: 'More', collapsed: true, blocks: [{ kind: 'list', rows: rows.slice(60) }] },
      ] },
      { key: 'other', title: 'Other', blocks: [{ kind: 'list', rows: [rows[119]] }] },
    ] }] }
    await withPanel(async w => {
      expect(w.findAll(item)).toHaveLength(120)
      expect(w.findAll('article details')).toHaveLength(1)
      const last = w.findAll(item).at(-1)!
      await w.findAll(item)[0].trigger('keydown', { key: 'End' })
      expect(document.activeElement).toBe(last.element)
      expect(w.get(detail).text()).toContain('nested-119')
      await last.trigger('keydown', { key: '/' })
      const input = w.get('input')
      for (const text of ['hint-119', 'meta-119', 'nested-119']) {
        await input.setValue(text)
        expect(w.get('[role=status]').text()).toBe('1 / 120')
        expect(w.get(item).element).toBe(last.element)
        expect((w.get('section details').element as HTMLDetailsElement).open).toBe(true)
      }
      await input.trigger('keydown', { key: 'Enter' })
      const fold = w.get('article details').element as HTMLDetailsElement
      expect(fold.open).toBe(false)
      fold.open = true
      await w.get(detail).trigger('keydown', { key: 'Escape' })
      expect(document.activeElement).toBe(last.element)
      await w.get('[data-close]').trigger('keydown', { key: 'Tab', shiftKey: true })
      expect(document.activeElement).toBe(w.get('article summary').element)
    }, doc)
  })

  it('respects text editing and IME, then escapes from filtered detail to results, search and close', async () => {
    await withPanel(async w => {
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
    }, undefined, true)
  })

  it('keeps the selected row and reading focus when resizing between panes', async () => {
    await withPanel(async (w, narrow) => {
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
    })
  })

  it('sends epoch zero and drills into a plain-text document inside one narrow modal', async () => {
    const env = await setup()
    const done = env.run()
    expect((await env.respond()).params).toEqual({ name: 'demo.show', args: 'args', blocks: true, session: 's1', bindingEpoch: 0 })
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
      expect(w.findAll('[role="meter"]').map(el => el.attributes('aria-valuenow'))).toEqual(['38', '0'])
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
