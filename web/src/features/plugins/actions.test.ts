import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Events, Methods, type PluginCard } from '@/protocol/types'
import { connectTestDaemon, flush, loadPageStores, scriptedSockets, trackRequests } from '../../../tests/helpers'

const features = ['logicalSessionsV1', 'pluginsV1', 'pluginActionsV1']
const card: PluginCard = {
  id: 'todo.tasks', title: 'Todo', text: 'Legacy list',
  actions: [{ id: 'item3', label: 'Done', text: '#3 中文 <img>\x1b[31m' }],
}

async function setup(enabled = true) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const { connection, daemonStore, workspace, sessions } = await loadPageStores()
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await connectTestDaemon(connection, sock, { features: enabled ? features : ['pluginsV1'], pluginSidebar: [card] })
  const requests = trackRequests(sock)
  await requests.reply(Methods.SessionsLive, { sessions: [] })
  await requests.reply(Methods.ProjectsList, { projects: [] })
  const tab = sessions.newDraft()
  const panel = (await import('../sidebar/PluginPanel.vue')).default
  const dashboard = (await import('../dashboard/EmptyMain.vue')).default
  const { dash } = await import('../dashboard/state')
  dash.data = { revision: 1, pluginCards: [card] }
  return { panel, dashboard, workspace, connection, sessions, sock, tab, ...requests }
}

const action = '[data-testid="plugin-action"]'

describe('plugin actions', () => {
  it('uses the plain fallback without the feature and for invalid rows', async () => {
    const env = await setup(false)
    const w = mount(env.panel)
    expect(w.text()).toContain('Legacy list')
    expect(w.find(action).exists()).toBe(false)
    const { daemon } = await import('@/stores/daemon')
    daemon.info!.features = features
    const button = card.actions![0]
    for (const row of [
      null, { ...button, canUncheck: true }, { ...button, checked: true, canUncheck: 'yes' },
      { ...button, deleteActionId: 'del' }, { ...button, checked: true, deleteActionId: true },
      { ...button, checked: false, deleteActionId: button.id },
    ]) {
      env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, actions: [row] }] })
      await nextTick()
      expect(w.text()).toContain('Legacy list')
      expect(w.find('button').exists()).toBe(false)
    }
    w.unmount()
  })

  it('decorates literal fallback cards on both surfaces and preserves sidebar line boundaries', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const multi: PluginCard = {
      ...card, actions: undefined, text: 'A<img>\n\n**three**\nfour\nfive',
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
    const body = dashboard.get('[data-testid="widget-card:todo.tasks"] p')
    expect(body.element.textContent).toBe(multi.text)
    expect(body.get('code').text()).toBe('<img>\n\n**three**')
    expect(body.find('img,strong').exists()).toBe(false)
    const row = { id: 'go', text: 'Run it', label: 'Act', spans: [{ text: 'Run it', italic: true }] }
    env.sock().event(Events.PluginSidebarChanged, { items: [{ ...card, actions: [row] }] })
    await nextTick()
    expect(sidebar.get('li .italic').text()).toBe('Run it')
    expect(sidebar.get(action).text()).toBe('Act')
    expect(sidebar.get(action).attributes('aria-label')).toBe('Act · Run it')
    sidebar.unmount()
    dashboard.unmount()
  })

  it('clicks only buttons, preserves drafts, and follows sidebar replacements', async () => {
    const env = await setup()
    const w = mount(env.panel)
    expect(w.get(action).attributes('aria-label')).toBe('Done · #3 中文 <img>')
    expect(w.find('img').exists()).toBe(false)
    expect(w.text()).not.toContain('Legacy list')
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

  it('keeps completed rows read-only by default and hides the lone list heading', async () => {
    const env = await setup()
    const w = mount(env.panel)
    const publish = (checked: boolean) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, actions: [
        { id: 'old', text: 'Find the input', label: 'Completed', checked: true },
        { id: 'current', text: 'Check the change', label: 'Mark complete', checked },
      ],
    }] })
    publish(false)
    await nextTick()
    const rows = () => w.findAll('[role="checkbox"]')
    expect(rows()).toHaveLength(2)
    expect(w.find('h2').exists()).toBe(false)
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
    const w = mount(env.panel, { props: { checklists: true }, attachTo: document.body })
    env.sessions.setDraft(env.tab.id, 'keep')
    const publish = (checked: boolean) => env.sock().event(Events.PluginSidebarChanged, { items: [{
      ...card, checklist: true, actions: [{
        id: checked ? 'reopen' : 'complete', text: 'Deploy', label: checked ? 'Mark incomplete' : 'Mark complete',
        checked, canUncheck: checked,
      }],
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
    env.workspace.pinWorkspace('ws://other/ws')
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
    const w = mount(env.panel, { props: { checklists: true } })
    const publish = (actions: PluginCard['actions']) => env.sock().event(Events.PluginSidebarChanged, { items: [
      { ...card, checklist: true, actions },
    ] })
    const open = {
      id: 'open', text: 'Deploy', label: 'Check', checked: false, deleteActionId: 'del-open',
      spans: [{ text: 'Deploy', tone: 'danger' as const, bold: true }],
    }
    const done = { ...open, id: 'done', checked: true, canUncheck: true, deleteActionId: 'del-done' }
    publish([open, done, { ...open, id: 'other', deleteActionId: undefined }])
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
    const w = mount(env.panel, { props: { checklists: true }, attachTo: document.body })
    const publish = (actions: PluginCard['actions']) => env.sock().event(Events.PluginSidebarChanged, { items: [
      { ...card, checklist: true, actions },
    ] })
    const first = { id: 'one', text: 'First', label: 'Check', checked: false, deleteActionId: 'delete-one' }
    const second = { id: 'two', text: 'Second', label: 'Check', checked: false }
    const boxes = () => w.findAll<HTMLButtonElement>('[role="checkbox"]')
    publish([first, second])
    await nextTick()
    boxes()[0].element.focus()
    await boxes()[0].trigger('click', { detail: 0 })
    boxes()[1].element.focus()
    await env.reply(Methods.PluginsAct, {})
    publish([{ ...first, id: 'reopen', checked: true, canUncheck: true, deleteActionId: 'delete-done' }, second])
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

  it('counts only a declared checklist, keeping checked rows and no export or numbering', async () => {
    const env = await setup()
    const { dash } = await import('../dashboard/state')
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const widget = () => w.get('[data-testid="widget-card:todo.tasks"]')
    const list = { ...card, title: 'TODO', checklist: true, actions: undefined }
    dash.data = { revision: 2, pluginCards: [list] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO0/0')
    const rows = ['在首页显示', '在侧栏显示', '手动管理跨会话共享的任务清单'].map((text, i) =>
      ({ id: 't' + i, text, label: 'Check', checked: i < 2 }))
    dash.data = { revision: 3, pluginCards: [{ ...list, actions: rows }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO2/3')
    expect(widget().findAll('.text-dim.line-through').map(el => el.text())).toEqual(['在首页显示', '在侧栏显示'])
    expect(widget().text()).not.toMatch(/#\d|Export|Markdown|Done/)
    expect(widget().find(action).exists()).toBe(false)
    const last = widget().get('[aria-checked="false"]')
    await last.get('[aria-hidden]').trigger('click')
    const f = await env.reply(Methods.PluginsAct, {})
    expect(f.params).toEqual({ cardId: card.id, actionId: 't2' })
    dash.data = { revision: 4, pluginCards: [{ ...list, actions: rows.map(r => ({ ...r, checked: true })) }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('☑TODO3/3')
    expect(widget().findAll('[role="checkbox"]:disabled')).toHaveLength(3)
    dash.data = { revision: 5, pluginCards: [{ ...list, actions: card.actions }] }
    await nextTick()
    expect(widget().get('header').text()).toBe('TODO')
    expect(widget().text()).toContain('Legacy list')
    expect(widget().find('button').exists()).toBe(false)
    w.unmount()
  })

  it('inserts into an unchanged editor only and never retries failed actions', async () => {
    const env = await setup()
    const w = mount(env.dashboard, { props: { tab: env.tab } })
    const button = w.get('[data-testid="widget-card:todo.tasks"] button')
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
    expect(env.sock().methods()).not.toContain(Methods.SessionPrompt)
    w.unmount()
  })
})
