import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Events, Methods } from '@/protocol/types'
import { bootTestPage, flush, items, meta, snapshot } from '../../../tests/helpers'

const widget = { kind: 'summary', id: 'updatePlan.plan', title: 'Plan' }
const method = 'session.summary'
const button = '[data-testid="session-summary"]'
const panel = () => document.querySelector<HTMLElement>('[data-testid="summary-panel"]')
const card = (text: string) => ({ id: widget.id, title: 'Plan', text: '', blocks: [{ kind: 'text', text }] })
const result = (text: string, revision = 1) => ({ revision, cards: [card(text)] })
let header: VueWrapper | undefined
let disconnect: (() => void) | undefined

afterEach(() => {
  header?.unmount()
  header = undefined
  disconnect?.()
  disconnect = undefined
  vi.useRealTimers()
})

async function setup(pluginWidgets: unknown = [widget]) {
  const env = await bootTestPage({ pluginWidgets })
  disconnect = env.connection.disconnect
  const tab = env.sessions.openSession({ session: 'h1' })!
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, items('first')))
  const Header = (await import('@/shell/MainHeader.vue')).default
  const w = header = mount(Header, { attachTo: document.body, global: {
    stubs: { HeaderMenu: { template: '<div><slot /></div>' }, Region: true },
  } })
  const socket = env.sock()
  const count = () => socket.methods().filter(m => m === method).length
  const toggle = () => w.get(button).trigger('click')
  const patch = (revision: number, bindingEpoch = 0) => socket.event(Events.SessionPatch, {
    session: 'h1', revision, meta: meta('h1', { bindingEpoch }),
  })
  const invalidate = () => socket.event('plugins.summaryChanged', {})
  return { ...env, w, tab, socket, count, toggle, patch, invalidate }
}

describe('session Summary', () => {
  it('requires a registered summary, not a legacy daemon, malformed id, dashboard or draft', async () => {
    const { w, socket, count, sessions, tab, invalidate } = await setup(null)
    expect(w.find(button).exists()).toBe(false)
    socket.event(Events.PluginsChanged, { widgets: [null, { ...widget, kind: 'card' },
      { ...widget, id: 'bad' }, { ...widget, id: 'a.Bad' }, { ...widget, title: ' ' }] })
    invalidate()
    await flush()
    expect(w.find(button).exists()).toBe(false)
    socket.event(Events.PluginsChanged, { widgets: [widget, { ...widget, id: 'other.notes' }] })
    await flush()
    expect(w.findAll(button)).toHaveLength(1)
    expect((await import('@/stores/pluginWidgets')).pluginWidgets.value.size).toBe(0)
    sessions.newDraft()
    await nextTick()
    expect(w.find(button).exists()).toBe(false)
    sessions.activate(tab.id)
    tab.snapshot = snapshot('h1', 2, [])
    await nextTick()
    expect(w.find(button).exists()).toBe(false)
    expect(count()).toBe(0)
  })

  it('reads only on open, sends zero, renders registered blocks without actions, stays open outside until Esc or toggle', async () => {
    const notes = { kind: 'summary', id: 'notes.current', title: 'Notes' }
    const { w, reply, pending, count, toggle, invalidate, patch } = await setup([widget, notes])
    expect(count()).toBe(0)
    await toggle()
    expect(pending(method)?.params).toEqual({ session: 'h1', bindingEpoch: 0 })
    expect(w.get(button).attributes('aria-expanded')).toBe('true')
    expect(panel()?.textContent).toContain('Loading')
    await reply(method, { revision: 1, cards: [
      { ...card(''), blocks: [{ kind: 'list', rows: [{ spans: [{ text: 'step <img>' }], action: { id: 'go', label: 'Go' } }] }] },
      { ...card('next steps'), id: notes.id, title: notes.title },
      { ...card('unknown'), id: 'other.notes' },
    ] })
    expect(Array.from(panel()!.querySelectorAll('h3'), el => el.textContent)).toEqual(['Plan', 'Notes'])
    const { language } = await import('@/lib/i18n')
    for (const [locale, label] of [['zh', '摘要'], ['en', 'Summary']] as const) {
      language.value = locale
      await nextTick()
      expect(panel()!.getAttribute('role')).toBe('region')
      expect(panel()!.getAttribute('aria-label')).toBe(label)
      expect(w.get(button).attributes('aria-label')).toBe(label)
      expect(w.get(button).attributes('title')).toBe(label)
      expect(panel()!.textContent?.trim()).toMatch(/^Plan/)
      expect(panel()!.querySelector('h2')).toBeNull()
    }
    expect(panel()?.textContent).toContain('next steps')
    expect(panel()?.textContent).toContain('step <img>')
    expect(panel()?.textContent).not.toContain('unknown')
    expect(panel()?.querySelector('img,button')).toBeNull()
    expect(document.activeElement).toBe(panel())
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(w.get(button).element)
    await toggle()
    expect(panel()?.textContent).not.toContain('step')
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await nextTick()
    expect(panel()).not.toBeNull()
    await toggle()
    await reply(method, result('late'))
    patch(2)
    invalidate()
    await flush()
    expect(panel()).toBeNull()
    expect(count()).toBe(2)
  })

  it('updates checklist progress while folded, without actions or carrying folds into a new opening', async () => {
    const notes = { kind: 'summary', id: 'notes.current', title: 'Review' }
    const { toggle, reply, socket, patch } = await setup([notes])
    vi.useFakeTimers()
    const checklist = (revision: number, title: string, second: string) => ({ revision, cards: [{
      id: notes.id, title, text: '', blocks: [{ kind: 'list', rows: [
        { marker: [{ text: '✓' }], spans: [{ text: 'First' }] },
        { marker: [{ text: second }], spans: [{ text: 'Second' }] },
        { marker: [{ text: '☐' }], spans: [{ text: 'Third' }] },
      ] }],
    }] })
    await toggle()
    await reply(method, checklist(1, 'Review', '[loading]'))
    const fold = () => panel()!.querySelector<HTMLButtonElement>('section button[aria-expanded]')!
    expect(fold()?.textContent).toBe('Review1/3')
    expect(fold().getAttribute('aria-expanded')).toBe('true')
    expect(panel()!.querySelectorAll('li')).toHaveLength(3)
    expect(panel()!.querySelector('li button, input, [role=checkbox]')).toBeNull()
    patch(2)
    await vi.advanceTimersByTimeAsync(500)
    await reply(method, checklist(2, 'Updated', '✓'))
    expect(fold().textContent).toBe('Updated2/3')
    expect(panel()!.querySelector('[data-display-loading]')).toBeNull()
    const before = socket.methods()
    panel()!.querySelector('li')!.click()
    fold().click()
    await nextTick()
    expect(panel()!.querySelector('li')).toBeNull()
    expect(socket.methods()).toEqual(before)
    patch(3)
    await vi.advanceTimersByTimeAsync(500)
    const refreshed = checklist(3, 'Revised', '☐')
    await reply(method, refreshed)
    expect(fold().textContent).toBe('Revised1/3')
    expect(fold().getAttribute('aria-expanded')).toBe('false')
    expect(panel()!.querySelector('li')).toBeNull()
    await toggle()
    await toggle()
    await reply(method, refreshed)
    expect(fold().getAttribute('aria-expanded')).toBe('true')
    expect(panel()!.querySelectorAll('li')).toHaveLength(3)
  })

  it('does not count an omitted tail, empty list or only part of a summary', async () => {
    const { toggle, reply } = await setup()
    const list = { kind: 'list', rows: [{ marker: [{ text: '☐' }], spans: [{ text: 'Task' }] }] }
    for (const blocks of [[{ ...list, omitted: 3 }], [{ kind: 'list', rows: [] }], [list, { kind: 'text', text: 'More' }]]) {
      await toggle()
      await reply(method, { revision: 1, cards: [{ ...card(''), blocks }] })
      expect(panel()!.querySelector('section :is(h2,h3)')?.textContent).toBe('Plan')
      if ('omitted' in blocks[0]) {
        expect(panel()!.querySelector('section button[aria-expanded=true]')).not.toBeNull()
        expect(panel()!.textContent).toContain('3 omitted')
      } else {
        expect(panel()!.querySelector('section button')).toBeNull()
      }
      await toggle()
    }
  })

  it('uses composer Escape for completion, then Summary, then the busy run', async () => {
    const { tab, toggle, reply, socket } = await setup()
    tab.snapshot = snapshot('h1', 2, items('first'), { busy: true, status: 'working' })
    const Composer = (await import('@/features/composer/Composer.vue')).default
    const composer = mount(Composer, { props: { tab }, attachTo: document.body })
    try {
      await toggle()
      await reply(method, result('working', 2))
      const input = composer.get('textarea')
      input.element.focus()
      const start = socket.sent.length
      const requests = () => socket.sent.slice(start).map(({ method, params }) => ({ method, params }))
      await input.setValue('@a')
      await input.trigger('keyup')
      const completion = '[data-testid="completion"]'
      expect(composer.find(completion).exists()).toBe(true)
      await input.trigger('keydown', { key: 'Escape' })
      expect(composer.find(completion).exists()).toBe(false)
      expect(panel()).not.toBeNull()
      expect(requests()).toEqual([])
      await input.trigger('keydown', { key: 'Escape' })
      await flush()
      expect(requests()).toEqual([])
      expect(panel()).toBeNull()
      expect(document.activeElement).toBe(input.element)
      await input.trigger('keydown', { key: 'Escape' })
      await flush()
      expect(requests()).toEqual([{ method: Methods.SessionAbort, params: { session: 'h1' } }])
    } finally {
      composer.unmount()
    }
  })

  it('offers retry and replaces failures with the localized empty state', async () => {
    const { toggle, reply, fail } = await setup()
    const { language } = await import('@/lib/i18n')
    language.value = 'zh'
    await toggle()
    await fail(method, 'internal', undefined, 'private details')
    expect(panel()?.textContent).not.toContain('private details')
    const retry = panel()!.querySelector('button')!
    expect(retry.textContent).toContain('重试')
    retry.click()
    await reply(method, { revision: 1, cards: [] })
    expect(panel()?.textContent).toContain('当前会话暂无摘要')
  })

  it('coalesces patches and invalidations into one trailing read without starving a stream', async () => {
    const { toggle, count, reply, patch, invalidate, socket } = await setup()
    vi.useFakeTimers()
    await toggle()
    for (let i = 2; i <= 10; i++) { patch(i); invalidate() }
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(1)
    await reply(method, result('first read'))
    expect(panel()?.textContent).toContain('first read')
    await vi.advanceTimersByTimeAsync(500)
    expect(count()).toBe(2)
    await reply(method, result('caught up', 10))
    socket.event(Events.SessionPatch, { session: 'background', revision: 2 })
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(2)
    invalidate()
    await flush()
    expect(count()).toBe(3)
    await reply(method, result('plugin change', 10))
    for (let i = 11; i <= 20; i++) {
      patch(i)
      await vi.advanceTimersByTimeAsync(50)
    }
    expect(count()).toBe(4)
    await toggle()
    await reply(method, result('too late', 19))
    await vi.advanceTimersByTimeAsync(1000)
    expect(count()).toBe(4)
  })

  it('drops the previous plugin generation even when reloaded with the same id', async () => {
    const { toggle, socket, count, reply, invalidate, w } = await setup()
    vi.useFakeTimers()
    await toggle()
    await reply(method, result('old card'))
    invalidate()
    await vi.advanceTimersByTimeAsync(500)
    socket.event(Events.PluginsChanged, {}) // unchanged registrations, new renderer
    await nextTick()
    expect(panel()?.textContent).not.toContain('old card')
    await reply(method, result('stale reply'))
    expect(panel()?.textContent).not.toContain('stale reply')
    await vi.advanceTimersByTimeAsync(500)
    expect(count()).toBe(3)
    await reply(method, result('new card'))
    expect(panel()?.textContent).toContain('new card')
    socket.event(Events.PluginsChanged, { widgets: [] })
    await nextTick()
    expect(w.find(button).exists()).toBe(false)
    expect(panel()).toBeNull()
  })

  it('closes on a logicalId patch with the same handle and epoch and ignores a late reply', async () => {
    const { socket, toggle, tab, pending, count } = await setup()
    const identify = (revision: number, logicalId: string) => socket.event(Events.SessionPatch, {
      session: 'h1', revision, meta: meta('h1', { logicalId, bindingEpoch: 0 }),
    })
    identify(2, 'A')
    await toggle()
    const old = pending(method)!
    identify(3, 'B')
    await nextTick()
    expect(tab.logicalId).toBe('B')
    expect(panel()).toBeNull()
    await toggle()
    expect(count()).toBe(2)
    const current = socket.sent.filter(f => f.method === method)[1]
    socket.reply(current.id!, result('current card', 3))
    await flush(10)
    socket.reply(old.id!, result('old card', 2))
    await flush(10)
    expect(panel()?.textContent).toContain('current card')
    expect(panel()?.textContent).not.toContain('old card')
  })

  it('reads another subscribed tab immediately and keeps its trailing read when the old request finishes', async () => {
    const { sessions, tab, toggle, reply, count, invalidate } = await setup()
    const other = sessions.openSession({ session: 'h2' })!
    await reply(Methods.SessionSubscribe, snapshot('h2', 1, items('second')))
    sessions.activate(tab.id)
    await nextTick()
    vi.useFakeTimers()
    await toggle()
    sessions.activate(other.id)
    await nextTick()
    expect(panel()).toBeNull()
    await toggle()
    expect(count()).toBe(2)
    invalidate()
    await vi.advanceTimersByTimeAsync(500)
    await reply(method, result('old tab'))
    expect(panel()?.textContent).not.toContain('old tab')
    expect(count()).toBe(2)
    const current = await reply(method, result('new tab'))
    expect(current.params).toEqual({ session: 'h2', bindingEpoch: 0 })
    expect(panel()?.textContent).toContain('new tab')
    expect(count()).toBe(3)
    await reply(method, result('caught up'))
    expect(panel()?.textContent).toContain('caught up')
  })

  it('isolates rapid reopen, rebinding, switching, resubscription and disconnect', async () => {
    const { sessions, toggle, reply, patch, pending, tab, count, socket, w } = await setup()
    await toggle()
    await toggle()
    await toggle()
    expect(count()).toBe(1)
    await reply(method, result('closed'))
    expect(panel()?.textContent).not.toContain('closed')
    patch(2, 7)
    await reply(method, result('wrong epoch'))
    expect(panel()).toBeNull()
    await toggle()
    expect(pending(method)?.params).toEqual({ session: 'h1', bindingEpoch: 7 })
    sessions.newDraft('/other')
    await reply(method, result('wrong tab', 2))
    expect(panel()).toBeNull()
    sessions.activate(tab.id)
    await nextTick()
    await toggle()
    void sessions.resubscribe(tab)
    await reply(Methods.SessionSubscribe, snapshot('h1', 2, items('first'), { bindingEpoch: 7 }))
    await reply(method, result('old subscription', 2))
    expect(panel()).toBeNull()
    await toggle()
    await reply(method, result('before disconnect', 2))
    socket.drop()
    await nextTick()
    expect(panel()).toBeNull()
    expect(w.find(button).exists()).toBe(false)
  })
})
