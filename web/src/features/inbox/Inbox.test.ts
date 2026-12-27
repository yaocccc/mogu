import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Events, Methods, type InboxItem } from '@/protocol/types'
import { bootTestPage, flush, info, items, meta, snapshot } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'

enableAutoUnmount(afterEach)
afterEach(() => { vi.unstubAllGlobals() })

// Model a bottom-anchored reply with 48px of actions and space after it.
function layout(el: Element, height = 200) {
  const box = { height, statusHeight: 28, headerHeight: 0 }
  let top = 800 - height
  Object.defineProperties(el, {
    scrollHeight: { value: 800 }, clientHeight: { get: () => box.height },
    scrollTop: { get: () => top, set: (y: number) => { top = Math.min(y, 800 - box.height) } },
  })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function(this: HTMLElement) {
    if (this === el) return new DOMRect(0, 80, 600, box.height)
    if (this.dataset.testid === 'main-header') return new DOMRect(0, 80, 600, box.headerHeight)
    if (this.dataset.role === 'reply') return new DOMRect(20, 80 + 712 - top, 560, 40)
    if (this.dataset.testid === 'working') return new DOMRect(20, 80 + box.height, 560, box.statusHeight)
    return new DOMRect()
  })
  return box
}

async function start() {
  const run = live('h1', '/run', 'working', { logicalId: 'run', name: 'Build docs' })
  const env = await bootTestPage({}, { live: [run], projects: [{ name: 'Orchid', cwd: '/p' }] })
  const { installFeatures } = await import('@/features')
  installFeatures()
  const app = mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
  const working = { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 }
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { ...run, busy: true, working }))
  const row: InboxItem = { logicalId: 'run', session: 'h1', kind: 'working', title: run.name, at: 10, cwd: '/p' }
  const feed = async (...rows: InboxItem[]) => {
    env.sock().event(Events.SessionsLive, { sessions: [run], inbox: { items: rows } })
    await flush()
  }
  const get = (id: string) => app.get(`[data-testid="${id}"]`)
  return { app, env, get, feed, run, row, working }
}

it('uses only the host feed, opens directly and keeps the filter, scroll and active draft on reentry', async () => {
  const { app, env, get, feed, row, run, working } = await start()
  const inbox = get('open-inbox')
  expect(get('open-home').element.nextElementSibling).toBe(inbox.element)
  const draft = env.sessions.newDraft()
  draft.draft = 'keep me'
  await inbox.trigger('click')
  expect(env.sessions.activeTab.value).toBe(draft)
  expect(app.find('[data-testid="composer-input"]').exists()).toBe(false)
  await get('inbox-search').trigger('keydown', { key: 'l', ctrlKey: true })
  const { composer } = await import('@/features/composer/state')
  expect(composer.panelTab).toBe('')
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await feed({ ...row, summary: 'Streaming output' })
  expect(get('inbox-task').text()).not.toContain('Streaming output')
  expect(app.find('[data-testid="inbox-count"]').exists()).toBe(false)
  await get('inbox-search').setValue('unrelated')
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await get('inbox-search').setValue('ORCHID')
  expect(get('inbox-task').text()).toContain('Orchid')
  await feed({ ...row, kind: 'unread', version: 'v1', summary: 'Built 12 pages' })
  expect(get('inbox-count').text()).toBe('1')
  expect(get('inbox-task').attributes('data-kind')).toBe('unread')
  expect(get('inbox-task').text()).toContain('Built 12 pages')
  expect(env.sessions.tabBySession('h1')?.unread).toBe(false)
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  get('inbox-list').element.scrollTop = 110
  await get('inbox-task').trigger('click')
  await flush()
  expect(env.sessions.activeTab.value?.logicalId).toBe('run')
  expect(get('tab-title').text()).toBe('Build docs')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  await inbox.trigger('click')
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2,
    items: { start: 0, items: items('Built 12 pages') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  expect(env.sessions.activeTab.value?.unread).toBe(true)
  expect((get('inbox-search').element as HTMLInputElement).value).toBe('ORCHID')
  expect(get('inbox-list').element.scrollTop).toBe(110)
  expect(document.activeElement).toBe(get('inbox-task').element)
  await get('inbox-mark').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
  await env.reply(Methods.InboxMark, {})
  await feed()
  expect(env.sessions.activeTab.value?.unread).toBe(true)
  expect(get('tab-title').text()).toBe('Inbox')
  expect(draft.draft).toBe('keep me')
  env.sessions.forgetSession({ logicalId: 'run' })
  await flush()
  expect(get('tab-title').text()).toBe('Inbox')
})

it('offers one undo for an automatic read on an empty Inbox and leaves the restored reply unread', async () => {
  const { app, env, get, feed, row, run, working } = await start()
  const result = { ...row, kind: 'unread', version: 'v1' }
  await feed(result)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  layout(get('transcript').element)
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2, items: { start: 0, items: items('Final') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
  await feed()
  await env.reply(Methods.InboxMark, {})
  await get('open-inbox').trigger('click')
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await get('inbox-unread').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1', unread: true })
  await env.reply(Methods.InboxMark, {})
  expect(app.find('[data-testid="inbox-unread"]').exists()).toBe(false)
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await feed({ ...result, manual: true, version: 'restored' })
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  layout(scroller.element)
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 3, items: { start: 0, items: items('Final') } })
  await scroller.trigger('scroll')
  window.dispatchEvent(new Event('focus'))
  await flush()
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(2)
  await get('open-inbox').trigger('click')
  await get('inbox-mark').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'restored' })
})

it('does not undo a failed mark or retry a conflict against a replacement', async () => {
  const { app, env, get, feed, row } = await start()
  await get('open-inbox').trigger('click')
  const result = { ...row, kind: 'error', version: 'v1' }
  await feed(result)
  await get('inbox-mark').trigger('click')
  await env.fail(Methods.InboxMark, 'conflict')
  expect(app.find('[data-testid="inbox-unread"]').exists()).toBe(false)
  await get('inbox-mark').trigger('click')
  await env.reply(Methods.InboxMark, {})
  await feed({ ...result, version: 'v2', title: 'Replacement' })
  await get('inbox-unread').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1', unread: true })
  await env.fail(Methods.InboxMark, 'conflict')
  expect(get('inbox-task').text()).toContain('Replacement')
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(3)
})

it('marks only a settled visible full-chat tail, never the live update before the patch', async () => {
  const { env, get, feed, row, run, working } = await start()
  await feed(row)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  layout(scroller.element)
  scroller.element.scrollTop = 600
  await feed({ ...row, kind: 'unread', version: 'v1' })
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  scroller.element.scrollTop = 20
  await scroller.trigger('wheel', { deltaY: -100 })
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2,
    items: { start: 0, items: items('Final') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  const { ui, openLayer, closeLayer, openInspector, closeInspector } = await import('@/stores/ui')
  const { compact } = await import('@/lib/media')
  ui.drawerOpen = true
  scroller.element.scrollTop = 600
  await scroller.trigger('scroll')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  ui.drawerOpen = false
  openLayer({ render: () => null })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  closeLayer()
  compact.value = true
  openInspector({ key: 'cover', title: 'Details', component: { render: () => null } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  closeInspector()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  await flush()
  hidden.mockRestore()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  const focus = vi.spyOn(document, 'hasFocus').mockReturnValue(false)
  document.dispatchEvent(new Event('visibilitychange'))
  await flush()
  focus.mockRestore()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  window.dispatchEvent(new Event('focus'))
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
  await env.reply(Methods.InboxMark, {})
  await feed()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 3,
    meta: meta('h1', { ...run, status: 'idle', name: 'Renamed', working: { ...working, active: false } }) })
  await flush()
  await feed({ ...row, kind: 'unread', version: 'v2', at: 20 })
  document.dispatchEvent(new Event('visibilitychange'))
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 4, items: { start: 1, items: items('Second') } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v2' })
})

it('waits at Latest until resizing exposes the reply, not just actions and padding', async () => {
  let resize = () => {}
  vi.stubGlobal('ResizeObserver', class {
    constructor(readonly callback: () => void) {}
    observe(el: HTMLElement) { if (el.dataset.testid === 'transcript') resize = this.callback }
    unobserve() {}
    disconnect() {}
  })
  const { env, get, row, feed, run, working } = await start()
  await feed(row)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  const box = layout(scroller.element, 32)
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2, items: { start: 0, items: items('Final') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await feed({ ...row, kind: 'unread', version: 'v1' })
  await scroller.trigger('scroll')
  expect(scroller.text()).toContain('Final')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  box.height = 60
  resize()
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
})

async function settledChat() {
  const { env, get, row, run, working, feed } = await start()
  const settled = meta('h1', { ...run, status: 'idle', working: { ...working, active: false } })
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2, meta: settled,
    items: { start: 0, items: items('Previous') } })
  await flush()
  const result = { ...row, kind: 'unread' as const, version: 'v1' }
  return { env, get, result, settled, feed }
}

it('waits for an initially unread reply to emerge from beneath the full chat header', async () => {
  const { env, get, result, feed } = await settledChat()
  await feed(result)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  const box = layout(scroller.element, 104) // reply ends at y=136, exactly at the header edge
  box.headerHeight = 56
  expect(get('main-header').element.getBoundingClientRect().bottom).toBe(136)
  expect(scroller.get('[data-role="reply"]').element.getBoundingClientRect().bottom).toBe(136)
  await scroller.trigger('scroll')
  expect(scroller.text()).toContain('Previous')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  box.height++
  scroller.element.scrollTop = 800 - box.height
  expect(scroller.get('[data-role="reply"]').element.getBoundingClientRect().bottom).toBe(137)
  await scroller.trigger('scroll')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
})

it.each(['feed', 'patch'])('requires a fresh tail for a first unread without a live row (%s first)', async first => {
  const { env, get, result, settled } = await settledChat()
  env.sessions.activate(env.sessions.tabBySession('h1')!.id)
  await flush()
  const scroller = get('transcript')
  layout(scroller.element)
  await scroller.trigger('scroll')
  expect(scroller.text()).toContain('Previous')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  const unread = () => env.sock().event(Events.SessionsLive, { sessions: [], inbox: { items: [result] } })
  if (first === 'feed') unread()
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 3, meta: { ...settled, name: 'Renamed' } })
  await flush()
  window.dispatchEvent(new Event('focus'))
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 4, items: { start: 0, items: items('Previous') } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 5, items: { start: 1, items: items('Fresh') } })
  await flush()
  expect(scroller.text()).toContain('Fresh')
  if (first === 'patch') {
    expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
    unread()
    await flush()
  }
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
})

it('shares an in-flight manual mark with full chat and the remounted Inbox until failure', async () => {
  const { env, get, result, feed } = await settledChat()
  await feed(result)
  await get('open-inbox').trigger('click')
  await get('inbox-mark').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  layout(scroller.element)
  await scroller.trigger('scroll')
  expect(scroller.text()).toContain('Previous')
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
  await get('open-inbox').trigger('click')
  expect(get('inbox-mark').attributes('disabled')).toBeDefined()
  await feed({ ...result, version: 'v2' })
  expect(get('inbox-mark').attributes('disabled')).toBeUndefined()
  await feed(result)
  expect(get('inbox-mark').attributes('disabled')).toBeDefined()
  await env.fail(Methods.InboxMark, 'conflict')
  await get('inbox-mark').trigger('click')
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(2)
  await env.reply(Methods.InboxMark, {})
})

it('does not dismiss an unread result against an older binding on the same handle', async () => {
  const { env, get, row, run, working } = await start()
  const next = { ...run, status: 'idle' as const, bindingEpoch: 2, working: { ...working, active: false } }
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2, items: { start: 0, items: items('Previous') },
    meta: meta('h1', { ...next, bindingEpoch: 1 }) })
  env.sock().event(Events.SessionsLive, { sessions: [next], inbox: { items: [{ ...row, kind: 'unread', version: 'next' }] } })
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const scroller = get('transcript')
  layout(scroller.element)
  await scroller.trigger('scroll')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 3, items: { start: 1, items: items('New') }, meta: meta('h1', next) })
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'next' })
})

it('does not acknowledge a new exit against a previous error while the writer stops', async () => {
  const { env, get, row, feed, run, working } = await start()
  await feed(row)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const box = layout(get('transcript').element)
  box.statusHeight = 0
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2,
    items: { start: 0, items: [{ id: 'old', role: 'assistant', text: 'Previous error', error: true }] } })
  const exit = { ...row, kind: 'error' as const, version: 'exit' }
  await feed(exit)
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  let revision = 2
  for (const phase of ['live', 'stopping', 'failed'] as const) {
    env.sock().event(Events.SessionPatch, { session: 'h1', revision: ++revision,
      meta: meta('h1', { ...run, phase, status: 'idle', working: { ...working, active: false } }) })
    await flush()
    if (phase !== 'failed') expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  }
  expect(get('working').attributes('data-state')).toBe('error')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  box.statusHeight = 28
  window.dispatchEvent(new Event('focus'))
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'exit' })
  await env.reply(Methods.InboxMark, {})
  await feed()
  await feed(exit)
  expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
})

it('keeps an alert until the full error is rendered', async () => {
  const { env, get, row, feed, run, working } = await start()
  await feed({ ...row, kind: 'error', version: 'error' })
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  layout(get('transcript').element)
  const error = { id: 'err', role: 'assistant', error: true }
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2,
    items: { start: 0, items: [{ ...error, deferredBytes: 1000000 }] },
    meta: meta('h1', { ...run, phase: 'failed', status: 'error', working: { ...working, active: false } }) })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 3,
    items: { start: 0, items: [{ ...error, text: 'Error message' }] } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'error' })
})

it('groups filtered tasks in priority order, preserving sort order and counting empty lanes', async () => {
  const { app, get, row, feed } = await start()
  const waiting = { kind: 'waiting', cwd: '/p/tree', projectCwd: '/p', at: 20, title: 'Later', logicalId: 'later' }
  await feed(row, waiting, { ...waiting, at: 5, title: 'First', logicalId: 'first', summary: 'Review changes' },
    { ...waiting, kind: 'unread', title: 'Done', logicalId: 'done' })
  await get('open-inbox').trigger('click')
  const lanes = () => app.findAll('[data-testid="inbox-lane"]')
  const counts = () => lanes().map(lane => lane.get('[data-testid="inbox-lane-count"]').text())
  expect(lanes().map(lane => lane.attributes('data-kind'))).toEqual(['waiting', 'error', 'unread', 'working'])
  expect(counts()).toEqual(['2', '0', '1', '1'])
  const cards = lanes()[0].findAll('[data-testid="inbox-task"]')
  expect(cards[0].text()).toContain('First')
  expect(cards[0].text()).toContain('Orchid/tree')
  expect(cards[0].text()).not.toContain('Waiting')
  expect(cards[1].text()).toContain('Later')
  await get('inbox-search').setValue('review')
  expect(counts()).toEqual(['1', '0', '0', '0'])
  expect(get('inbox-task').text()).toContain('Review changes')
  await get('inbox-search').setValue('missing')
  expect(lanes()).toHaveLength(0)
  expect(get('inbox-list').text()).toContain('No matching tasks')
})

it('moves between enabled cards in list order and across columns at the closest row only when side by side', async () => {
  const { app, get, row, feed } = await start()
  const task = { kind: 'waiting', cwd: '/p', at: 10, title: 'Question', logicalId: 'a' }
  const unread = { ...task, kind: 'unread', logicalId: 'c', version: 'v1' }
  await feed(task, { ...task, logicalId: 'b' }, unread, { ...unread, logicalId: 'd' }, row)
  await get('open-inbox').trigger('click')
  const [first, second, third, fourth, last] = app.findAll('[data-testid="inbox-task"]')
  const search = get('inbox-search')
  await search.trigger('keydown', { key: 'ArrowDown' })
  expect(document.activeElement).toBe(first.element)
  await first.trigger('keydown', { key: 'ArrowDown' })
  expect(document.activeElement).toBe(second.element)
  await second.trigger('keydown', { key: 'ArrowRight' })
  expect(document.activeElement).toBe(second.element)
  // Model the same lanes after the container switches from stacked to four columns.
  app.findAll('[data-testid="inbox-lane"]').forEach((lane, i) => {
    Object.defineProperty(lane.element, 'offsetLeft', { value: i * 240 })
  })
  await second.trigger('keydown', { key: 'ArrowRight' })
  expect(document.activeElement).toBe(fourth.element)
  await fourth.trigger('keydown', { key: 'ArrowRight' })
  expect(document.activeElement).toBe(last.element)
  await last.trigger('keydown', { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(third.element)
  await third.trigger('keydown', { key: 'ArrowUp' })
  expect(document.activeElement).toBe(second.element)
  for (const control of [search, get('inbox-mark')]) {
    (control.element as HTMLElement).focus()
    const event = new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true })
    expect(control.element.dispatchEvent(event)).toBe(true)
    expect(document.activeElement).toBe(control.element)
  }
})

it('opens the filtered task with Enter, without fetching its transcript beforehand', async () => {
  const { env, get, row, feed } = await start()
  const cold = { logicalId: 'cold', title: 'Check me', kind: 'error', version: 'v', at: 20, cwd: '/p' }
  await feed(row, cold)
  const before = env.sock().methods()
  await get('open-inbox').trigger('click')
  const search = get('inbox-search')
  await search.setValue('Check')
  expect(env.sock().methods()).toEqual(before)
  await search.trigger('keydown', { key: 'Enter' })
  expect(env.sock().request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'cold' })
  env.sock().fail(env.sock().request(Methods.SessionOpen)!.id!, 'conflict')
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  const failed = env.sessions.activeTab.value!
  env.sessions.setDraft(failed.id, 'keep on retry')
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  expect(env.sock().methods().filter(m => m === Methods.SessionOpen)).toHaveLength(2)
  expect(env.sessions.activeTab.value).toBe(failed)
  expect(failed.draft).toBe('keep on retry')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
})

it.each([false, true])('reconnects passively and permits an explicit read (previous conflict: %s)', async conflict => {
  const { env, get, run, row, working, feed } = await start()
  await feed(row)
  await get('open-inbox').trigger('click')
  await get('inbox-task').trigger('click')
  const result = { ...row, kind: 'unread' as const, version: 'v1' }
  const settled = { ...run, status: 'idle' as const, working: { ...working, active: false } }
  if (conflict) {
    layout(get('transcript').element)
    env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2, items: { start: 0, items: items('Reply') }, meta: meta('h1', settled) })
    await feed(result)
    env.sock().fail(env.sock().request(Methods.InboxMark)!.id!, 'conflict')
    await feed()
    await feed(result)
    window.dispatchEvent(new Event('focus'))
    expect(env.sock().methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
  }
  env.sock().drop()
  env.connection.retryNow()
  env.sock().open()
  await env.reply(Methods.DaemonInfo, info())
  await env.reply(Methods.SessionsLive, { sessions: [settled], inbox: { items: [result] } })
  await env.reply(Methods.SessionOpen, { session: settled })
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 2, items('Reply'), settled))
  const scroller = get('transcript')
  if (!scroller.element.clientHeight) layout(scroller.element)
  await scroller.trigger('scroll')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  env.sessions.activate(env.sessions.activeTab.value!.id)
  await flush()
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1' })
})

it('does not consume a restored result or a retained snapshot while resubscribing', async () => {
  const first = await bootTestPage()
  const target = { session: 's1', logicalId: 'saved', cwd: '/p' }
  first.sessions.openSession(target)
  const snap = snapshot('s1', 1, items('Reply'), target)
  await first.reply(Methods.SessionSubscribe, snap)
  first.connection.disconnect()
  const env = await bootTestPage({}, { keepStorage: true })
  await env.reply(Methods.SessionOpen, { session: target })
  await env.reply(Methods.SessionSubscribe, snap)
  const app = mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
  const scroller = app.get('[data-testid="transcript"]')
  layout(scroller.element)
  const result = { ...target, kind: 'unread', version: 'v1', title: 'Saved', at: 10 }
  env.sock().event(Events.SessionsLive, { sessions: [], inbox: { items: [result] } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  const tab = env.sessions.activeTab.value!
  env.sock().event(Events.SessionsLive, { sessions: [], inbox: { items: [{ ...result, session: 'other' }] } })
  env.sessions.activate(tab.id)
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  void env.sessions.resubscribe(tab)
  env.sock().event(Events.SessionsLive, { sessions: [], inbox: { items: [result] } })
  await flush()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  await env.reply(Methods.SessionSubscribe, snap)
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'saved', version: 'v1' })
})
