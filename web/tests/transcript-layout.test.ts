import { mount, shallowMount } from '@vue/test-utils'
import { language } from '@/lib/i18n'
import { defineComponent, h, markRaw, nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import TurnView from '@/features/transcript/TurnView.vue'
import { buildBlocks } from '@/features/transcript/blocks'
import { recordRun } from '@/features/transcript/stats'
import type { Item, Working } from '@/protocol/types'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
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

it('toggling pending echo only re-renders the final turn row and runStats skips user rows', async () => {
  const turns = 40
  const rawItems = markRaw(Array.from({ length: turns * 2 }, (_, i): Item => (
    i % 2 === 0 ? { id: `u${i >> 1}`, role: 'user', text: `q${i}` } : { id: `a${i >> 1}`, role: 'assistant', text: `a${i}` }
  )))
  sessions.tabs = [{ id: 't-memo', session: 's-memo', phase: 'ready', pending: '', snapshot: markRaw(snapshot('s-memo', 1, rawItems)) } as Tab]
  sessions.activeId = 't-memo'
  const reactiveTab = sessions.tabs[0]
  let turnRenders = 0, userRenders = 0
  const TurnStub = defineComponent({
    props: ['block', 'beforeBoundary', 'runStats'],
    setup: props => () => (turnRenders++, h('div', { 'data-turn': props.block.key, 'data-before-boundary': String(!!props.beforeBoundary) })),
  })
  const UserStub = defineComponent({
    props: ['block'],
    setup: props => () => (userRenders++, h('div', { 'data-user': props.block.key })),
  })
  const view = mount(TranscriptView, {
    props: { items: rawItems, session: 's-memo' },
    global: { stubs: { TurnView: TurnStub, UserMessage: UserStub, HistoryControl: true, QueuedMessages: true, Region: true, ImageStrip: true } },
  })
  try {
    expect([turnRenders, userRenders]).toEqual([turns, turns])
    turnRenders = userRenders = 0
    reactiveTab.pending = 'new prompt'
    await nextTick()
    expect([userRenders, turnRenders]).toEqual([0, 1])
    expect(view.findAll('[data-turn]').at(-1)?.attributes('data-before-boundary')).toBe('true')
    turnRenders = userRenders = 0
    reactiveTab.pending = ''
    await nextTick()
    expect([userRenders, turnRenders]).toEqual([0, 1])
    expect(view.findAll('[data-turn]').at(-1)?.attributes('data-before-boundary')).toBe('false')
    userRenders = 0
    const done: Working = { active: false, present: true, started: '2026-01-01T00:00:00Z', ended: '2026-01-01T00:00:04Z', turn: 1, input: 100, output: 50 }
    recordRun('s-memo', done, rawItems)
    await nextTick()
    expect(userRenders).toBe(0)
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
    global: { stubs: { TurnView: true, UserMessage: true, HistoryControl: true, QueuedMessages: true, Region: true } },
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
