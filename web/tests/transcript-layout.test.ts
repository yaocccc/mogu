import { mount, shallowMount } from '@vue/test-utils'
import { language } from '@/lib/i18n'
import { markRaw, nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import TurnView from '@/features/transcript/TurnView.vue'
import { buildBlocks } from '@/features/transcript/blocks'
import type { Item } from '@/protocol/types'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { ui } from '@/stores/ui'
import { snapshot } from './helpers'

it('matches full layout across streaming, regrouping and window changes', () => {
  let seed = 39
  function random(n: number) {
    seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0
    return Math.floor(seed / 2 ** 32 * n)
  }
  let id = 0
  function item(): Item {
    const role = ['assistant', 'thinking', 'user', 'system', 'tool', 'toolResult', 'other'][random(7)]
    return { id: String(++id), role, text: random(2) ? 'text' : '', thinking: 'thought',
      deferredBytes: random(10) ? undefined : 42, error: random(10) === 0 }
  }
  let items: Item[] = [{ id: 'u', role: 'user' }, { id: 'a', role: 'assistant' }]
  const opts = { thinking: true, itemBase: 40 }
  let layout = buildBlocks(items, undefined, opts)
  for (let step = 0; step < 500; step++) {
    if (random(2)) items = items.slice()
    const action = random(12)
    if (!items.length || action < 3) items.push(item())
    else if (action === 3) items[random(items.length)] = item()
    else if (action === 4) items.splice(random(items.length))
    else if (action === 5) opts.thinking = !opts.thinking
    else if (action === 6) opts.itemBase = random(100)
    else if (action === 7) items.unshift(item())
    else if (action === 8) items[items.length - 1] = item()
    else items[items.length - 1] = { ...items.at(-1)!, text: 'delta ' + step }

    layout = buildBlocks(items, layout, opts)
    expect(layout, `step ${step}`).toStrictEqual(buildBlocks(items, undefined, opts))
  }
})

it('preserves a tool run when a hidden thought in the middle changes', () => {
  const opts = { thinking: false, itemBase: 12 }
  const items = [{ id: 'a', role: 'tool' }, { id: 'b', role: 'thinking', text: 'draft' }, { id: 'c', role: 'tool' }]
  const first = buildBlocks(items, undefined, opts)
  items[1] = { ...items[1], text: 'updated' }
  const before = first.blocks[0]
  const after = buildBlocks(items, first, opts).blocks[0]
  if (before.kind !== 'turn' || after.kind !== 'turn') throw new Error('expected turn')
  expect(after.parts[0]).toBe(before.parts[0])
})

it('matches a fresh render as deferred rows move, translate and gain earlier rows', async () => {
  const originalLanguage = language.value
  language.value = 'en'
  const items: Item[] = [
    { id: 'u', role: 'user', text: 'question' },
    { id: 'a', role: 'assistant', text: 'reply' },
    { id: 'v', role: 'user', deferredBytes: 1200 },
    { id: 'b', role: 'assistant', text: 'tail' },
  ]
  const render = () => mount(TranscriptView, { props: { items: items.slice(), readonly: true } })
  const view = render()
  async function check(indices: number[], label = 'Loading message…') {
    await view.setProps({ items: items.slice() })
    const fresh = render()
    try {
      const deferred = view.findAll('[data-testid="history-deferred"]')
      expect(deferred.map(el => el.attributes('data-id'))).toEqual(indices.map(i => 'deferred:' + i))
      expect(deferred.map(el => el.text())).toEqual(indices.map(() => label))
      expect(view.element.innerHTML).toBe(fresh.element.innerHTML)
    } finally { fresh.unmount() }
  }
  try {
    items[3] = { ...items[3], text: 'tail delta' }
    await check([2])
    items[2] = { id: 'v', role: 'user', text: 'next' }
    items[3] = { id: 'b', role: 'assistant', deferredBytes: 2400 }
    await check([3])
    items.unshift({ id: 'older', role: 'user', text: 'older' })
    await check([4])
    language.value = 'zh'
    await check([4], '正在加载消息…')
    items[4] = { id: 'b', role: 'assistant', text: 'loaded' }
    await check([])
    expect(view.text()).toContain('loaded')
  } finally {
    view.unmount()
    language.value = originalLanguage
  }
})

it('shows only sanitized plain previews while deferred messages await hydration', async () => {
  const original = ui.showThinking
  ui.showThinking = false
  const items = snapshot('s', 1, [
    { id: 'u', role: 'user', deferredBytes: 1000, text: '\x1b[31mquestion\u202e' },
    { id: 'th', role: 'thinking', deferredBytes: 1000, text: 'secret' },
    { id: 'a', role: 'assistant', deferredBytes: 1000, thinking: 'secret', text: '**reply** <img>' },
  ]).items
  const view = mount(TranscriptView, { props: { items, readonly: true } })
  try {
    const rows = view.findAll('[data-testid="history-deferred"]')
    expect(rows[0].text()).toContain('question')
    expect(rows[2].text()).toContain('**reply** <img>')
    expect(view.text()).not.toMatch(/secret|\x1b|\u202e/)
    expect(rows.map(row => row.find('.sr-only').exists())).toEqual([false, true, false])
    await view.setProps({ items: [{ id: 'u', role: 'user', text: 'complete' }] })
    expect(view.text()).toContain('complete')
    expect(view.text()).not.toContain('question')
  } finally {
    view.unmount()
    ui.showThinking = original
  }
})

it('prefers the current deferred tool preview to a cached tail and keeps its hydration target', async () => {
  const state = connection.state
  connection.state = 'open'
  const tool = { id: 't', role: 'tool', running: true, toolName: 'shell' }
  const items = [{ ...tool, text: 'stale' }]
  sessions.tabs = [{ id: 't', session: 's', phase: 'ready', snapshot: snapshot('s', 1, items) } as Tab]
  sessions.activeId = 't'
  const view = mount(TranscriptView, { props: { items, session: 's' } })
  try {
    const next = [{ ...tool, deferredBytes: 1000, text: 'current' }]
    activeTab.value!.snapshot = snapshot('s', 2, next)
    await view.setProps({ items: next })
    expect(view.get('.mg-history-stub').attributes('data-history-index')).toBe('0')
    expect(view.get('[data-testid="history-deferred"]').text()).toContain('current')
    expect(view.text()).not.toContain('stale')
  } finally {
    view.unmount()
    sessions.tabs = []
    sessions.activeId = ''
    connection.state = state
  }
})

it('renders replacements in the same raw array and updates adjacent row spacing', async () => {
  const items = markRaw<Item[]>([{ id: 'u', role: 'user' }, { id: 'a', role: 'assistant', text: 'first' }])
  const windowOf = (revision: number) => markRaw(snapshot('s', revision, items))
  sessions.tabs = [{ id: 't', session: 's', snapshot: windowOf(1) } as Tab]
  sessions.activeId = 't'
  const view = shallowMount(TranscriptView, { props: { items, session: 's' } })
  try {
    const tab = activeTab.value!
    const turn = () => view.getComponent(TurnView).props()
    expect(turn().beforeBoundary).toBe(false)
    items[1] = { ...items[1], text: 'second' }
    tab.snapshot = windowOf(2)
    await nextTick()
    expect(turn().block.items[0]).toBe(items[1])
    items.push({ id: 'next', role: 'user' })
    tab.snapshot = windowOf(3)
    await nextTick()
    expect(turn().beforeBoundary).toBe(true)
  } finally {
    view.unmount()
    sessions.tabs = []
    sessions.activeId = ''
  }
})

it('useHistory skips forced scroller layout measurement when no older pages or stubs exist', async () => {
  let rafCb: FrameRequestCallback | undefined
  const raf = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => { rafCb = cb; return 1 })
  const caf = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
  const items: Item[] = [{ id: 'u1', role: 'user', text: 'hi' }, { id: 'a1', role: 'assistant', text: 'hello' }]
  sessions.tabs = [{ id: 't-hist', session: 's-hist', phase: 'ready', snapshot: markRaw(snapshot('s-hist', 1, items)) } as Tab]
  sessions.activeId = 't-hist'
  const view = mount(TranscriptView, {
    props: { items, session: 's-hist' },
    global: { stubs: { TurnView: true, UserMessage: true, HistoryControl: true, QueuedMessages: true, InlineDialogs: true } },
  })
  try {
    const scroller = view.get('[data-testid="transcript"]').element as HTMLElement
    const rectSpy = vi.spyOn(scroller, 'getBoundingClientRect')
    const nextItems = markRaw([items[0], { id: 'a1', role: 'assistant', text: 'hello world' }])
    sessions.tabs[0].snapshot = markRaw(snapshot('s-hist', 2, nextItems))
    await view.setProps({ items: nextItems })
    await nextTick()
    rectSpy.mockClear()
    if (rafCb) rafCb(16)
    expect(rectSpy).not.toHaveBeenCalled()
  } finally {
    view.unmount()
    raf.mockRestore()
    caf.mockRestore()
    sessions.tabs = []
    sessions.activeId = ''
  }
})
