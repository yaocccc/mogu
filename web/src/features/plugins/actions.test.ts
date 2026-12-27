import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Events, Methods, type DisplayBlock, type DisplayRow, type PluginCard } from '@/protocol/types'
import { bootTestPage, flush } from '../../../tests/helpers'

function task(key: string, text: string, checked: boolean, id?: string, remove?: string): DisplayRow {
  return {
    key, checked, spans: [{ text }],
    action: id ? { id, label: checked ? 'Mark incomplete' : 'Mark complete' } : undefined,
    actions: remove ? [{ id: remove, label: 'Delete task', icon: 'delete' }] : undefined,
  }
}
const list = (rows: DisplayRow[]): DisplayBlock => ({ kind: 'list', key: 'tasks', rows })
const card: PluginCard = {
  id: 'example.items', title: 'Todo', text: 'Plain list',
  blocks: [list([{ key: '3', spans: [{ text: '#3 中文 <img>\x1b[31m' }], action: { id: 'item3', label: 'Done' } }])],
}

async function setupHome() {
  const env = await bootTestPage({
    pluginSidebar: [card],
    pluginWidgets: [
      { kind: 'sidebar', id: card.id, title: card.title },
      { kind: 'card', id: card.id, title: card.title },
      { kind: 'meter', id: 'quota', title: 'Quota' },
    ],
  })
  const panel = (await import('../sidebar/PluginPanel.vue')).default
  const dashboard = (await import('../dashboard/EmptyMain.vue')).default
  const { dash } = await import('../dashboard/state')
  dash.data = { revision: 1, pluginCards: [card] }
  return { ...env, panel, dashboard }
}

async function setup() {
  const env = await setupHome()
  return { ...env, tab: env.sessions.newDraft() }
}

const action = '[data-testid="plugin-action"]'

describe('plugin actions', () => {
  const details = { title: 'Details', container: 'modal', blocks: [{ kind: 'text', text: 'Info' }] }

  it('opens only a local project draft for an editor result on Home', async () => {
    const env = await setupHome()
    const { ui } = await import('@/stores/ui')
    const w = mount(env.panel)
    const before = env.sock().methods().length
    await w.get(action).trigger('click')
    expect(env.sessions.onHome.value).toBe(true)
    await env.reply(Methods.PluginsAct, { editor: '\x1b[31mfresh', open: details })
    expect(ui.layers).toHaveLength(1)
    expect(env.sessions.activeTab.value).toMatchObject({ cwd: env.workspace.workspace.cwd, draft: 'fresh' })
    expect(env.sock().methods().slice(before)).toEqual([Methods.PluginsAct])
    w.unmount()
  })

  it('keeps an existing Home draft intact without losing the notification or view', async () => {
    const env = await setup()
    const { ui } = await import('@/stores/ui')
    env.sessions.setDraft(env.tab.id, 'keep')
    env.sessions.showHome()
    const w = mount(env.panel)
    await w.get(action).trigger('click')
    await env.reply(Methods.PluginsAct, { editor: 'extra', notify: 'Done', open: details })
    expect(env.tab.draft).toBe('keep')
    expect(env.sessions.onHome.value).toBe(true)
    expect(ui.toasts.map(t => t.text)).toContain('Done')
    expect(ui.layers).toHaveLength(1)
    w.unmount()
  })

  it.each(['project', 'tab', 'inbox'])('rejects a Home editor after navigating away and back via %s', async via => {
    const env = await setupHome()
    const w = mount(env.panel)
    await w.get(action).trigger('click')
    if (via === 'project') {
      const { project } = env.workspace.workspace
      env.workspace.selectProject({ name: 'other', cwd: '/other' })
      env.workspace.selectProject(project)
    } else if (via === 'inbox') {
      env.sessions.onInbox.value = true
      env.sessions.onInbox.value = false
    } else {
      env.sessions.newDraft('/other')
      env.sessions.showHome()
    }
    const { ui } = await import('@/stores/ui')
    await env.reply(Methods.PluginsAct, { editor: 'stale', open: details, notify: 'Done' })
    expect(ui.layers).toHaveLength(0)
    expect(ui.toasts.map(t => t.text)).toContain('Done')
    expect(env.sessions.onHome.value).toBe(true)
    expect(env.sessions.sessions.tabs.every(tab => !tab.draft)).toBe(true)
    w.unmount()
  })

  it('opens only fresh one-shot action results, without publishing their controls', async () => {
    const env = await setup()
    const { ui, closeLayer } = await import('@/stores/ui')
    const w = mount(env.panel, { attachTo: document.body })
    const open = { title: 'Details', container: 'modal', blocks: [
      { kind: 'text', text: 'Read only', action: { id: 'new', label: 'Bad' } },
    ] }
    await w.get(action).trigger('click')
    const next = env.sessions.openSession({ session: 'other', cwd: '/other-project' })!
    expect(next.id).not.toBe(env.tab.id)
    env.sessions.activate(env.tab.id)
    await env.reply(Methods.PluginsAct, { open })
    expect(ui.layers).toHaveLength(0)
    env.sessions.activate(next.id)
    const trigger = w.get(action).element as HTMLElement
    trigger.focus()
    await w.get(action).trigger('click')
    await env.reply(Methods.PluginsAct, { open })
    expect(ui.layers).toHaveLength(1)
    const modal = mount(ui.layers[0].component, { props: ui.layers[0].props, attachTo: document.body })
    expect(modal.text()).toContain('Read only')
    expect(modal.find('[aria-label="Bad"]').exists()).toBe(false)
    closeLayer()
    modal.unmount()
    await nextTick()
    expect(document.activeElement).toBe(trigger)
    w.unmount()
  })

  it('rejects queued clicks when both surfaces publish rows without actions', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const side = mount(env.panel)
    const dashboard = mount(env.dashboard, { props: { tab: env.tab } })
    const buttons = [side, dashboard].map(w => w.get(action).element as HTMLElement)
    const before = env.sock().methods()
    const row = { ...card.blocks![0].rows![0], action: undefined }
    const readOnly = { ...card, blocks: [list([row])] }
    env.sock().event(Events.PluginSidebarChanged, { items: [readOnly] })
    dash.data = { revision: 2, pluginCards: [readOnly] }
    for (const button of buttons) button.click()
    await nextTick()
    for (const w of [side, dashboard]) {
      const item = w.findAll('li').find(li => li.text().includes('#3 中文 <img>'))!
      expect(item.text()).toContain('#3 中文 <img>')
      expect(item.find('button').exists()).toBe(false)
      expect(w.find(action).exists()).toBe(false)
      await item.trigger('click')
      expect(env.sock().methods()).toEqual(before)
      w.unmount()
    }
    expect(env.sock().methods()).not.toContain(Methods.PluginsAct)
  })

  it('uses the plain fallback for invalid rows', async () => {
    const env = await setup()
    const w = mount(env.panel)
    const button = card.blocks![0].rows![0]
    const malformed = [
      null, { ...button, checked: 'yes' }, { ...button, action: { id: '', label: 'Act' } },
      { ...button, actions: [null] }, { ...button, actions: [{ id: '1', label: ' ' }] },
      { ...button, checked: false, actions: [button.action] },
    ].map(row => ({ kind: 'list', rows: [row] }))
    for (const block of [
      ...malformed, { kind: 'list', rows: null }, { kind: 'unknown', action: button.action },
      { kind: 'meter', label: 'x', percent: 101 }, { kind: 'text', text: 123 },
      { kind: 'list', rows: [{ ...button, key: 'r' }, { key: 'r' }] },
    ]) {
      env.sock().event(Events.PluginSidebarChanged, { items: [{
        ...card, blocks: [block], actions: [{ id: 'unpublished', label: 'Not a grant', text: 'Do not render' }],
      }] })
      await nextTick()
      expect(w.text()).toContain('Plain list')
      expect(w.text()).not.toContain('Do not render')
      expect(w.find('button').exists()).toBe(false)
    }
    expect(env.sock().methods()).not.toContain(Methods.PluginsAct)
    w.unmount()
  })

  it('decorates literal fallback cards on both surfaces and preserves sidebar line boundaries', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const multi: PluginCard = {
      ...card, blocks: undefined, text: 'A<img>\n\n**three**\nfour\nfive',
      spans: [{ text: 'A', tone: 'success' }, { text: '<img>\n\n**three**', code: true }, { text: '\nfour\nfive', bold: true }],
    }
    env.sock().event(Events.PluginSidebarChanged, { items: [multi] })
    dash.data = { revision: 2, pluginCards: [multi] }
    const sidebar = mount(env.panel)
    const dashboard = mount(env.dashboard, { props: { tab: env.tab } })
    const lines = sidebar.findAll('[data-testid="plugin-sidebar-text"] > span')
    expect(lines.map(l => l.attributes('title'))).toEqual(['A<img>', '', '**three**', 'four'])
    expect(lines[0].get('.text-success').text()).toBe('A')
    expect(lines[2].get('code').text()).toBe('**three**')
    expect(lines[3].get('.font-bold').text()).toBe('four')
    const body = dashboard.get('[data-testid="widget-card:example.items"] p')
    expect(body.element.textContent).toBe(multi.text)
    expect(body.get('code').text()).toBe('<img>\n\n**three**')
    expect(body.find('img,strong').exists()).toBe(false)
    const row = { action: { id: 'go', label: 'Act' }, spans: [{ text: 'Run it', italic: true }] }
    env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, blocks: [list([row])] }] })
    await nextTick()
    expect(sidebar.get('li .italic').text()).toBe('Run it')
    expect(sidebar.get(action).text()).toBe('Act')
    expect(sidebar.get(action).attributes('aria-label')).toBe('Act · Run it')
    sidebar.unmount()
    dashboard.unmount()
  })

  it('uses only the current snapshot even before Vue patches reused rows and detached controls', async () => {
    const env = await setup()
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id } })
    const publish = (id: string) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [list([task('same', 'Same', false, id, id + '-more')])],
    }] })
    publish('first')
    await nextTick()
    const old = w.get('[role=checkbox]').element as HTMLElement
    const more = w.get('[data-testid=plugin-delete]').element as HTMLElement
    expect(old.getAttribute('aria-label')).toContain('Mark complete')
    publish('new')
    old.click()
    more.click()
    await nextTick()
    old.click()
    more.click()
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    await w.get('[role=checkbox]').trigger('click')
    expect(env.pending(Methods.PluginsAct)?.params).toEqual({ cardId: card.id, actionId: 'new' })
    w.unmount()
  })

  it('lets only keyed sections keep their expansion across card updates', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    function publish(revision: number) {
      dash.data = { revision, pluginCards: [{ ...card, blocks: [
        { kind: 'section', label: 'Item ' + revision, collapsed: true },
        { kind: 'section', key: 'stable', label: 'More', collapsed: true },
      ] }] }
    }
    publish(2)
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const sections = () => w.get('[data-testid="widget-card:example.items"]').findAll('details')
    for (const section of sections()) section.element.open = true
    publish(3)
    await nextTick()
    expect(sections()[0].text()).toContain('Item 3')
    expect(sections().map(section => section.element.open)).toEqual([false, true])
    w.unmount()
  })

  it('does not retarget a leaf click when an opaque ID changes during an update', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    dash.data = { revision: 2, pluginCards: [{ ...card, blocks: [
      { kind: 'line', text: 'Details', action: { id: 'old', label: 'Inspect details' } },
    ] }] }
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const old = w.get('[aria-label="Inspect details"]').element as HTMLElement
    dash.data.pluginCards![0].blocks![0].action!.id = 'replacement'
    old.click()
    await nextTick()
    old.click()
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    await w.get('[aria-label="Inspect details"]').trigger('click')
    expect(env.pending(Methods.PluginsAct)?.params).toEqual({ cardId: card.id, actionId: 'replacement' })
    w.unmount()
  })

  it('hides an empty sidebar and exposes secondary actions on narrow rows without toggling them', async () => {
    const env = await setup()
    const { narrow } = await import('@/lib/media')
    narrow.value = true
    const publish = (rows: DisplayRow[]) => env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, blocks: [list(rows)] }] })
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id }, attachTo: document.body })
    publish([])
    await nextTick()
    expect(w.find('section').exists()).toBe(false)
    env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [list([]), { kind: 'meter', percent: 0, label: 'Usage' }],
    }] })
    await nextTick()
    expect(w.get('[role=meter]').attributes('aria-valuenow')).toBe('0')
    env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [{ kind: 'meter', percent: 12.5, label: 'Usage' }],
    }] })
    await nextTick()
    expect(w.get('[role=meter]').attributes('aria-valuenow')).toBe('12.5')
    expect(w.text()).toContain('12%')
    const row = task('1', 'Write', false, 'primary', 'remove')
    row.actions!.push({ id: 'pin', label: 'Pin item' })
    publish([row])
    await nextTick()
    await w.get('li > div').trigger('keydown', { key: 'ContextMenu' })
    await flush()
    const items = document.querySelectorAll<HTMLButtonElement>('[role=menuitem]')
    expect([...items].map(b => b.textContent?.trim())).toEqual(['Delete task', 'Pin item'])
    items[1].click()
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'pin' })
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    w.unmount()
  })

  it('keeps the marker, label and timer on actionable rows without a disclosure', async () => {
    const env = await setup()
    const row: DisplayRow = {
      key: 'job', spans: [{ text: 'Build' }], marker: [{ text: '◆' }], markerLabel: 'Running',
      meta: [{ text: 'linux' }], timer: { startedAt: 1000, finishedAt: 13000 },
      action: { id: 'start', label: 'Start' }, collapsed: true,
    }
    env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, blocks: [list([row])] }] })
    const w = mount(env.panel)
    const marker = w.get('[data-display-marker]')
    expect(marker.text()).toBe('◆')
    expect(marker.attributes('aria-label')).toBe('Running')
    expect(w.text()).toContain('linux')
    expect(w.text()).toContain('12s')
    expect(w.find('[data-activity-head]').exists()).toBe(false)
    await w.get(action).trigger('click')
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'start' })
    w.unmount()
  })

  it('folds a checked row locally while primary and secondary actions share one flight', async () => {
    const env = await setup()
    const row: DisplayRow = {
      ...task('job', 'Build', true, 'toggle', 'remove'), collapsed: true,
      marker: [{ text: '◆' }], markerLabel: 'Ready', timer: { startedAt: 1000, finishedAt: 13000 },
      blocks: [{ kind: 'button', action: { id: 'child', label: 'Details' } }],
    }
    env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, blocks: [list([row])] }] })
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id } })
    const acts = () => env.sock().methods().filter(m => m === Methods.PluginsAct)
    const check = async (actionId: string) => {
      expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId })
    }
    expect(w.text()).not.toContain('Details')
    const fold = w.get('button[data-activity-head]')
    const box = w.get('[role=checkbox]')
    const remove = w.get('[data-testid=plugin-delete]')
    expect(box.attributes('aria-checked')).toBe('true')
    expect(box.attributes('aria-label')).toContain('Mark incomplete')
    expect(w.get('[data-display-marker]').attributes('aria-label')).toBe('Ready')
    expect(w.text()).toContain('12s')
    expect(w.find('button button').exists()).toBe(false)
    await box.trigger('click', { detail: 0 })
    await remove.trigger('click')
    await fold.trigger('click')
    expect(fold.attributes('aria-expanded')).toBe('true')
    expect(w.text()).toContain('Details')
    expect(acts()).toHaveLength(1)
    await check('toggle')
    await remove.trigger('click')
    await box.trigger('click')
    await check('remove')
    const child = w.get<HTMLButtonElement>('[aria-label="Details"]')
    await child.trigger('click')
    await check('child')
    await fold.trigger('click')
    expect(fold.attributes('aria-expanded')).toBe('false')
    expect(w.text()).not.toContain('Details')
    child.element.click()
    expect(acts()).toHaveLength(3)

    const readOnly: DisplayRow = {
      ...row, action: undefined, actions: [], blocks: [{ kind: 'text', text: 'Details' }],
    }
    env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, blocks: [list([readOnly])] }] })
    await nextTick()
    expect(w.get('[role=checkbox]').attributes('disabled')).toBeDefined()
    expect(w.find('[data-testid=plugin-delete]').exists()).toBe(false)
    await w.get('button[data-activity-head]').trigger('click')
    expect(w.text()).toContain('Details')
    expect(w.find('[aria-label="Details"]').exists()).toBe(false)
    expect(acts()).toHaveLength(3)
    w.unmount()
  })

  it('keeps a fold on its stable row through reordering and never activates the containing row', async () => {
    const env = await setup()
    const w = mount(env.panel)
    const row = (key: string): DisplayRow => ({
      key, collapsed: true, spans: [{ text: key }],
      blocks: [{ kind: 'button', action: { id: key, label: 'Open ' + key } }],
    })
    const publish = (rows: DisplayRow[]) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [list([{ key: 'parent', action: { id: 'parent', label: 'Parent' }, blocks: [list(rows)] }])],
    }] })
    publish([row('A'), row('B')])
    await nextTick()
    await w.findAll('[data-activity-head]')[0].trigger('click')
    publish([row('B'), row('A')])
    await nextTick()
    expect(w.findAll('[data-activity-head]').map(b => b.attributes('aria-expanded'))).toEqual(['false', 'true'])
    await w.get('[aria-label="Open A"]').trigger('click')
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'A' })
    expect(env.sock().methods().filter(m => m === Methods.PluginsAct)).toHaveLength(1)
    w.unmount()
  })

  it('renders keyed tabs, folds, a literal table and an actionable zero meter independently per surface', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const meter: DisplayBlock = { kind: 'meter', label: 'Budget', percent: 0, resetAt: 0, tone: 'danger', action: { id: 'zero', label: 'Inspect' } }
    const tabs: DisplayBlock = { kind: 'tabs', key: 'main', tabs: [
      { key: 'a', title: 'Summary', blocks: [{ kind: 'field', label: 'Count', text: '42' }] },
      { key: 'b', title: 'Usage', blocks: [
        { kind: 'table', table: [['Name', 'Value'], ['<img>', '100\nsecond line']] }, meter,
        { kind: 'section', key: 'fold', label: 'More', collapsed: true, blocks: [
          { kind: 'button', action: { id: 'child', label: 'Do it' } },
        ] },
      ] },
    ] }
    const data = { ...card, blocks: [tabs] }
    env.sock().event(Events.PluginSidebarChanged, { items: [data] })
    dash.data = { revision: 2, pluginCards: [data] }
    const sidebar = mount(env.panel)
    const dashboard = mount(env.dashboard, { props: { tab: env.tab } })
    const widget = () => dashboard.get('[data-testid="widget-card:example.items"]')
    expect(widget().text()).toContain('Count')
    await widget().findAll('[role=tab]')[1].trigger('click')
    expect(sidebar.get('[aria-selected=true]').text()).toBe('Summary')
    expect(widget().get('th').text()).toBe('Name')
    expect(widget().get('td').text()).toBe('<img>')
    expect(widget().findAll('td')[1].text()).toBe('100\nsecond line')
    expect(widget().find('img').exists()).toBe(false)
    const bar = widget().get('[role=meter]')
    expect(bar.attributes('aria-valuenow')).toBe('0')
    expect(bar.attributes('aria-label')).toBe('Budget')
    expect(widget().get('.text-danger').text()).toContain('0%')
    expect(widget().get('time').attributes('datetime')).toBe(new Date(0).toISOString())
    await widget().get('[aria-label="Inspect"]').trigger('click')
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'zero' })
    const fold = widget().get('details').element as HTMLDetailsElement
    expect(fold.open).toBe(false)
    fold.open = true
    dash.data = { revision: 3, pluginCards: [{ ...data, blocks: [{ kind: 'line', text: 'New' }, { ...tabs, tabs: [...tabs.tabs!].reverse() }] }] }
    await nextTick()
    expect(widget().get('[aria-selected=true]').text()).toBe('Usage')
    expect((widget().get('details').element as HTMLDetailsElement).open).toBe(true)
    await widget().get('details button').trigger('click')
    expect(env.pending(Methods.PluginsAct)?.params).toEqual({ cardId: card.id, actionId: 'child' })
    expect(env.sock().methods().filter(m => m === Methods.PluginsAct)).toHaveLength(2)
    sidebar.unmount()
    dashboard.unmount()
  })

  it('keeps native quota popovers separate from block actions', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const Footer = (await import('../sidebar/PluginFooter.vue')).default
    const quota = { title: 'Usage', popover: 'click' as const, meters: [{ label: 'Plan', percent: 50 }] }
    env.sock().event(Events.PluginSidebarChanged, { items: [card], footer: quota })
    dash.data = { revision: 2, pluginCards: [card], pluginMeters: [{ id: 'quota', ...quota }] }
    const footer = mount(Footer, { props: { max: 1 }, attachTo: document.body })
    const dashboard = mount(env.dashboard, { props: { tab: env.tab }, attachTo: document.body })
    expect(dashboard.get('[data-testid="widget-card:example.items"]').get(action).text()).toBe('Done')
    await dashboard.get('[data-testid="widget-meter:quota"] button').trigger('click')
    await flush()
    expect(document.querySelector('[data-testid=plugin-meter-detail]')?.textContent).toContain('50%')
    await footer.get('button').trigger('click')
    await flush()
    expect(document.querySelector('[data-testid=plugin-footer-detail]')?.textContent).toContain('50%')
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    dashboard.unmount()
    footer.unmount()
  })

  it('clicks only buttons, preserves drafts, and follows sidebar replacements', async () => {
    const env = await setup()
    const w = mount(env.panel)
    expect(w.get(action).attributes('aria-label')).toBe('Done · #3 中文 <img>')
    expect(w.find('img').exists()).toBe(false)
    expect(w.text()).not.toContain('Plain list')
    await w.get('li span').trigger('click')
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    env.sessions.setDraft(env.tab.id, 'keep')
    await w.get(action).trigger('click')
    expect(w.get(action).attributes('disabled')).toBeDefined()
    await w.get(action).trigger('click')
    expect(env.sock().methods().filter(m => m === Methods.PluginsAct)).toHaveLength(1)
    const f = await env.reply(Methods.PluginsAct, { notify: 'Done', editor: 'would overwrite' })
    expect(f.params).toEqual({ cardId: card.id, actionId: 'item3' })
    expect(env.tab.draft).toBe('keep')
    env.sock().event(Events.PluginSidebarChanged, { items: [] })
    await nextTick()
    expect(w.find(action).exists()).toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    w.unmount()
  })

  it('keeps completed rows without an action read-only and counts checked rows', async () => {
    const env = await setup()
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id } })
    const publish = (checked: boolean) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [list([
        task('1', 'Find the input', true),
        task('2', 'Check the change', checked, checked ? undefined : 'current'),
      ])],
    }] })
    publish(false)
    await nextTick()
    const rows = () => w.findAll('[role="checkbox"]')
    expect(rows()).toHaveLength(2)
    expect(w.get('h2').text()).toContain('1/2')
    expect(w.find('[data-testid="plugin-action"]').exists()).toBe(false)
    expect(rows()[0].attributes('aria-checked')).toBe('true')
    expect(rows()[0].get('.line-through').classes()).toContain('text-dim')
    expect(rows()[0].get('.line-through').text()).toBe('Find the input')
    expect(rows()[0].attributes('disabled')).toBeDefined()
    await rows()[0].trigger('click')
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    expect(rows()[1].text()).toBe('Check the change')
    expect(rows()[1].attributes('aria-checked')).toBe('false')
    await rows()[1].get('[dir="auto"]').trigger('click')
    expect(rows()[1].attributes('disabled')).toBeDefined()
    const f = await env.reply(Methods.PluginsAct, {})
    expect(f.params).toEqual({ cardId: card.id, actionId: 'current' })
    publish(true)
    await nextTick()
    expect(rows()).toHaveLength(2)
    expect(rows()[1].get('.line-through').text()).toBe('Check the change')
    expect(rows()[1].attributes('aria-checked')).toBe('true')
    await rows()[1].get('[dir="auto"]').trigger('click')
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    expect(env.tab.draft).toBe('')
    w.unmount()
  })

  it('reopens an opted-in task, waits for the new snapshot and preserves the draft', async () => {
    const env = await setup()
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id }, attachTo: document.body })
    env.sessions.setDraft(env.tab.id, 'keep')
    const publish = (checked: boolean) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, blocks: [list([task('1', 'Deploy', checked, checked ? 'reopen' : 'complete')])],
    }] })
    publish(true)
    await nextTick()
    const row = () => w.get('[role="checkbox"]')
    const heading = w.get('h2 button')
    expect(heading.text()).toBe('Todo1/1')
    await heading.trigger('click')
    expect(heading.attributes('aria-expanded')).toBe('false')
    expect(row().isVisible()).toBe(false)
    await heading.trigger('click')
    expect(row().isVisible()).toBe(true)
    expect(row().attributes('aria-checked')).toBe('true')
    expect(row().attributes('disabled')).toBeUndefined()
    expect(row().find('[aria-hidden] span').exists()).toBe(true)
    expect(row().text()).toBe('Deploy')
    expect(row().get('.text-dim.line-through').text()).toBe('Deploy')
    await row().get('[aria-hidden]').trigger('click')
    expect(row().attributes('disabled')).toBeDefined()
    await row().trigger('click')
    expect(env.sock().methods().filter(m => m === Methods.PluginsAct)).toHaveLength(1)
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'reopen' })
    expect(row().attributes('aria-checked')).toBe('true')
    publish(false)
    await nextTick()
    expect(heading.text()).toBe('Todo0/1')
    expect(row().attributes('aria-checked')).toBe('false')
    expect(row().find('[aria-hidden] span').exists()).toBe(false)
    expect(row().find('.line-through').exists()).toBe(false)
    await row().get('[dir=auto]').trigger('click')
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'complete' })
    expect(env.tab.draft).toBe('keep')
    w.unmount()
  })

  it('addresses the pinned workspace only, even if its connection goes away', async () => {
    const env = await setup()
    env.workspace.pinWorkspace('ws://other/ws', false)
    const host = env.workspace.pinned.value!
    const w = mount(env.panel)
    expect(w.get(action).attributes('disabled')).toBeDefined()
    const send = vi.fn().mockResolvedValue({ editor: 'foreign' })
    host.call = send
    await nextTick()
    await w.get(action).trigger('click')
    expect(send).toHaveBeenCalledWith(Methods.PluginsAct, { cardId: card.id, actionId: 'item3' })
    host.call = undefined
    await nextTick()
    expect(w.get(action).attributes('disabled')).toBeDefined()
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    expect(env.tab.draft).toBe('')
    w.unmount()
  })

  it('deletes only the requested row and blocks its checkbox while waiting for a reply', async () => {
    const env = await setup()
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id } })
    const publish = (rows: DisplayRow[]) => env.sock().event(Events.PluginSidebarChanged, { items: [
      { ...card, blocks: [list(rows)] },
    ] })
    const open = {
      ...task('1', 'Deploy', false, 'open', 'del-open'),
      spans: [{ text: 'Deploy', tone: 'danger' as const, bold: true }],
    }
    const done = { ...task('2', 'Deploy', true, 'done', 'del-done'), spans: open.spans }
    publish([open, done, task('3', 'Deploy', false, 'other')])
    await nextTick()
    env.sessions.setDraft(env.tab.id, 'private draft')
    const remove = '[data-testid="plugin-delete"]'
    const boxes = () => w.findAll('[role="checkbox"]')
    expect(w.findAll(remove)).toHaveLength(2)
    expect(boxes()[1].find('button').exists()).toBe(false)
    expect(boxes()[0].get('.text-danger.font-bold').text()).toBe('Deploy')
    expect(boxes()[1].get('.text-dim .font-bold').text()).toBe('Deploy')
    expect(boxes()[1].find('.text-danger').exists()).toBe(false)
    expect(boxes()[1].classes()).not.toContain('line-through')
    const del = w.findAll(remove)[1]
    expect(del.classes()).not.toContain('line-through')
    expect(del.attributes('aria-label')).toContain('Deploy')
    await del.get('svg').trigger('click')
    expect(del.attributes('disabled')).toBeDefined()
    expect(boxes()[1].attributes('disabled')).toBeDefined()
    expect(boxes()[0].attributes('disabled')).toBeUndefined()
    await boxes()[1].trigger('click')
    await del.trigger('click')
    expect(env.sock().methods().filter(m => m === Methods.PluginsAct)).toHaveLength(1)
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'del-done' })
    expect(boxes()).toHaveLength(3)
    publish([open])
    await nextTick()
    expect(boxes()).toHaveLength(1)
    expect(boxes()[0].attributes('aria-checked')).toBe('false')
    await w.get(remove).trigger('click')
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'del-open' })
    expect(env.tab.draft).toBe('private draft')
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    w.unmount()
  })

  it('keeps keyboard focus on a remaining checkbox without stealing a later selection', async () => {
    const env = await setup()
    const w = mount(env.panel, { props: { section: 'sidebar:' + card.id }, attachTo: document.body })
    const publish = (rows: DisplayRow[]) => env.sock().event(Events.PluginSidebarChanged, { items: [
      { ...card, blocks: [list(rows)] },
    ] })
    const first = task('1', 'First', false, 'one', 'delete-one')
    const second = task('2', 'Second', false, 'two')
    const boxes = () => w.findAll<HTMLButtonElement>('[role="checkbox"]')
    publish([first, second])
    await nextTick()
    boxes()[0].element.focus()
    await boxes()[0].trigger('click', { detail: 0 })
    boxes()[1].element.focus()
    await env.reply(Methods.PluginsAct, {})
    publish([task('1', 'First', true, 'reopen', 'delete-done'), second])
    await nextTick()
    expect(document.activeElement).toBe(boxes()[1].element)
    const del = w.get<HTMLButtonElement>('[data-testid="plugin-delete"]')
    del.element.focus()
    await del.trigger('click', { detail: 0 })
    expect((await env.reply(Methods.PluginsAct, {})).params).toEqual({ cardId: card.id, actionId: 'delete-done' })
    publish([second])
    await nextTick()
    expect(document.activeElement).toBe(boxes()[0].element)
    expect(boxes()[0].text()).toContain('Second')
    w.unmount()
  })

  it('counts checklist blocks, keeping checked rows and no export or numbering', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const widget = () => w.get('[data-testid="widget-card:example.items"]')
    const empty: DisplayBlock = { kind: 'text', spans: [{ text: 'No tasks. ', bold: true }, { text: '/add <img>', code: true }] }
    const home = { ...card, title: 'TODO', blocks: [empty, list([])] }
    dash.data = { revision: 2, pluginCards: [home] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO0/0')
    expect(widget().get('.font-bold').text()).toBe('No tasks.')
    expect(widget().get('code').text()).toBe('/add <img>')
    expect(widget().find('img').exists()).toBe(false)
    const rows = ['在首页显示', '在侧栏显示', '手动管理跨会话共享的任务清单'].map((text, i) =>
      task(String(i), text, i < 2, 't' + i))
    dash.data = { revision: 3, pluginCards: [{ ...home, blocks: [list(rows)] }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO2/3')
    expect(widget().findAll('.text-dim.line-through').map(el => el.text())).toEqual(['在首页显示', '在侧栏显示'])
    expect(widget().text()).not.toMatch(/#\d|Export|Markdown|Done/)
    expect(widget().find(action).exists()).toBe(false)
    const last = widget().get('[aria-checked="false"]')
    await last.get('[aria-hidden]').trigger('click')
    const f = await env.reply(Methods.PluginsAct, {})
    expect(f.params).toEqual({ cardId: card.id, actionId: 't2' })
    dash.data = { revision: 4, pluginCards: [{ ...home, blocks: [list(rows.map(r => ({ ...r, checked: true, action: undefined })))] }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO3/3')
    expect(widget().findAll('[role="checkbox"]:disabled')).toHaveLength(3)
    dash.data = { revision: 5, pluginCards: [{ ...home, blocks: undefined }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('TODO')
    expect(widget().text()).toContain('Plain list')
    expect(widget().find('button').exists()).toBe(false)
    w.unmount()
  })

  it('does not insert a late editor reply into the tab behind Inbox', async () => {
    const env = await setup()
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    await w.get('[data-testid="widget-card:example.items"] button').trigger('click')
    env.sessions.onInbox.value = true
    await env.reply(Methods.PluginsAct, { editor: 'late' })
    expect(env.tab.draft).toBe('')
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    w.unmount()
  })

  it('inserts into an unchanged editor only and never retries failed actions', async () => {
    const env = await setup()
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const button = w.get('[data-testid="widget-card:example.items"] button')
    await button.trigger('click')
    await env.reply(Methods.PluginsAct, { editor: '\x1b[31mdraft' })
    expect(env.tab.draft).toBe('draft')
    env.sessions.setDraft(env.tab.id, '')
    await button.trigger('click')
    env.sessions.setDraft(env.tab.id, 'edited')
    env.sessions.setDraft(env.tab.id, '')
    await env.reply(Methods.PluginsAct, { editor: 'stale' })
    expect(env.tab.draft).toBe('')
    await button.trigger('click')
    await env.fail(Methods.PluginsAct, 'unknown')
    await flush()
    expect(env.pending(Methods.PluginsAct)).toBeUndefined()
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    w.unmount()
  })
})
