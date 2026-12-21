import { mount } from '@vue/test-utils'
import { markRaw, nextTick } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import { isExpanded, setExpanded } from '@/features/transcript/folds'
import { sessions, type Tab } from '@/stores/sessions'
import { ui } from '@/stores/ui'
import { snapshot } from './helpers'
import fixtures from '../../tests/fixtures/transcript.json'
import { buildBlocks } from '@/features/transcript/blocks'

afterEach(() => {
  sessions.tabs = []
  sessions.activeId = ''
  ui.showThinking = true
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

// Synthetic geometry in happy-dom: only named parts have a height. Their
// document positions can move independently of the root's viewport offset.
function geometry(root: HTMLElement, positions: Record<string, number>) {
  Object.defineProperties(root, { clientHeight: { value: 400 }, scrollHeight: { value: 4000 } })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function(this: HTMLElement) {
    if (this === root) return new DOMRect(0, 80, 600, 400)
    const name = this.dataset.historyPart ?? this.dataset.historyTool
    if (!name) return new DOMRect(0, 80 - root.scrollTop, 600, 4000)
    return new DOMRect(0, 80 + (positions[name] ?? 0) - root.scrollTop, 600, 120)
  })
  root.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true }))
  root.scrollTop = 330
  root.dispatchEvent(new Event('scroll'))
}

function observeResize() {
  let resize = () => {}
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback }
    observe() {}
    disconnect() {}
  })
  return () => resize()
}

for (const fixture of fixtures) {
  it(fixture.name, () => {
    const { items, thinking, groups } = fixture
    const { blocks } = buildBlocks(items, undefined, { thinking })
    const parts = blocks.flatMap(block => block.kind === 'turn' ? block.parts : [])
    expect(parts.flatMap(part => part.kind === 'tools' ? [part.items.map(it => it.id)] : [])).toEqual(groups)
    expect(parts.flatMap(part => part.kind === 'text' && part.item.error ? [part.item.id] : []))
      .toEqual(items.filter(item => 'error' in item && item.error).map(it => it.id))
  })
  const prepend = fixture.prepend
  if (!prepend) continue
  it('migrates the shared prepend fixture’s explicit choices and header offset', async () => {
    const { count, from, to, expanded, earlier } = prepend
    const { items, thinking } = fixture
    ui.showThinking = thinking
    const windowOf = (itemBase: number) => markRaw({ ...snapshot('fixture', 1, items.slice(itemBase)), itemBase })
    sessions.tabs = [{ id: 'fixture', phase: 'ready', session: 'fixture', snapshot: windowOf(count) } as Tab]
    sessions.activeId = 'fixture'
    const tab = sessions.tabs[0]
    const before = 'fixture|tools:' + from
    setExpanded(before, expanded)
    setExpanded('earlier:' + before, earlier)
    const view = mount(TranscriptView, { props: { items: tab.snapshot!.items, session: 'fixture' } })
    try {
      const root = view.get('[data-testid="transcript"]').element as HTMLElement
      geometry(root, { ['tools:' + from]: 310, ['tools:' + to]: 520 })
      expect(view.get('[data-history-part]').attributes('data-history-part')).toBe('tools:' + from)
      tab.snapshot = windowOf(0)
      await view.setProps({ items: tab.snapshot.items })
      await nextTick()
      const after = 'fixture|tools:' + to
      expect(isExpanded(after, !expanded)).toBe(expanded)
      expect(isExpanded('earlier:' + after, !earlier)).toBe(earlier)
      expect(view.get('[data-history-part]').attributes('data-history-part')).toBe('tools:' + to)
      expect(root.scrollTop).toBe(540)
    } finally { view.unmount() }
  })
}

it('falls back to a merged header when a clipped tool row is folded away', async () => {
  const resize = observeResize()
  const stub = { id: '', role: 'tool', toolSummary: true }
  const items = [stub, { id: 'thought', role: 'thinking', text: 'plan' }, { ...stub }, { ...stub }]
  const view = mount(TranscriptView, { props: { readonly: true, items, session: 'clipped' } })
  try {
    const root = view.get('[data-testid="transcript"]').element as HTMLElement
    const groups = view.findAll('[data-testid="tool-group"]')
    expect(groups.map(g => g.attributes('data-history-part'))).toEqual(['tools:@0', 'tools:@2'])
    const toggle = groups[1].get('[data-testid="tool-group-toggle"]')
    await toggle.trigger('click')
    const positions = { 'tools:@0': 10, 'thinking:thought': 145, 'tools:@2': 255, '@2': 300, '@3': 340 }
    geometry(root, positions)
    await toggle.trigger('click')
    resize()
    expect(root.scrollTop).toBe(285)
    ui.showThinking = false
    positions['tools:@0'] = 240
    await nextTick()
    expect(root.scrollTop).toBe(270)
    expect(root.querySelectorAll('[data-history-part]')).toHaveLength(1)
  } finally { view.unmount() }
})

it('moves explicit group and earlier choices when thinking is hidden and a clipped ID resolves', async () => {
  const first = { id: '', role: 'tool', toolSummary: true }
  const items = [first, { id: 'plan', role: 'thinking', text: 'plan' }, { id: 'b', role: 'tool' }, { id: 'c', role: 'tool' }]
  const view = mount(TranscriptView, { props: { readonly: true, session: 'join', items } })
  try {
    await view.get('[data-testid="tool-group-toggle"]').trigger('click')
    setExpanded('earlier:join|tools:b', false)
    ui.showThinking = false
    await nextTick()
    const expanded = () => view.get('[data-testid="tool-group-toggle"]').attributes('aria-expanded')
    expect(expanded()).toBe('true')
    expect(isExpanded('join|tools:b', false)).toBe(false)
    expect(isExpanded('earlier:join|tools:@0', true)).toBe(false)
    await view.setProps({ items: [{ id: 'full', role: 'tool' }, ...items.slice(1)] })
    expect(expanded()).toBe('true')
    expect(isExpanded('earlier:join|tools:full', true)).toBe(false)
    expect(isExpanded('join|tools:@0', false)).toBe(false)
  } finally { view.unmount() }
})

it('keeps reading and following with each session across empty screens, remounts and handle changes', async () => {
  const items = [{ id: 'first', role: 'assistant', text: 'intro' }, { id: 'answer', role: 'assistant', text: 'reply' }]
  sessions.tabs = ['one', 'two'].map(id => ({
    id, logicalId: id, phase: 'ready', session: id, snapshot: markRaw(snapshot(id, 1, items)),
  } as Tab))
  const [one, two] = sessions.tabs
  const open = (tab: Tab) => {
    sessions.activeId = tab.id
    return mount(TranscriptView, { props: { session: tab.session, items: tab.snapshot!.items } })
  }
  const positions = { 'text:first': 20, 'text:answer': 300 }
  const initial = open(one)
  const root = initial.get('[data-testid="transcript"]').element as HTMLElement
  geometry(root, positions)
  // Leave after the scroll position changed but before its event was delivered.
  root.scrollTop += 5
  initial.unmount()
  sessions.activeId = ''
  one.session = ''
  const other = open(two)
  expect(other.find('[data-testid="latest"]').exists()).toBe(false)
  other.unmount()

  one.session = 'reopened'
  one.snapshot = markRaw(snapshot(one.session, 2, [...items, { id: 'more', role: 'assistant', text: 'new' }]))
  positions['text:answer'] = 600
  // Geometry has to be available to onMounted, before mount() returns.
  vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(4000)
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(400)
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    const y = this.dataset.historyPart === 'text:answer' ? positions['text:answer'] : 0
    const box = this.closest('[data-testid="transcript"]')
    return new DOMRect(0, this === box ? 0 : y - (box?.scrollTop ?? 0), 600, 120)
  })
  const back = open(one)
  try {
    await nextTick()
    expect(back.get('[data-testid="transcript"]').element.scrollTop).toBe(635)
    expect(back.get('[data-testid="latest"]').find('span').exists()).toBe(true)
    await back.get('[data-testid="latest"]').trigger('click')
  } finally { back.unmount() }
  const following = open(one)
  expect(following.find('[data-testid="latest"]').exists()).toBe(false)
  following.unmount()
})

it('restores a reading part after background updates, then tracks resize and streaming', async () => {
  const resize = observeResize()
  const reply = { id: 'answer', role: 'assistant', text: 'reply' }
  const items = [{ id: 'first', role: 'assistant', text: 'intro' }, reply]
  const view = mount(TranscriptView, { props: { readonly: true, items, session: 'one' } })
  try {
    const root = view.get('[data-testid="transcript"]').element as HTMLElement
    const positions = { 'text:first': 20, 'text:answer': 300 }
    geometry(root, positions)
    await view.setProps({ session: 'two', items: [] })
    await nextTick()
    expect(view.find('[data-testid="latest"]').exists()).toBe(false)
    positions['text:answer'] = 600
    await view.setProps({ session: 'one', items: [...items, { ...reply, id: 'new' }] })
    await nextTick()
    expect(root.scrollTop).toBe(630)
    expect(view.find('[data-testid="latest"]').exists()).toBe(true)
    positions['text:answer'] = 720
    resize()
    expect(root.scrollTop).toBe(750)
    positions['text:answer'] = 810
    await view.setProps({ items: [...items, { ...reply, id: 'new', text: 'updated' }] })
    await nextTick()
    expect(root.scrollTop).toBe(840)
  } finally { view.unmount() }
})
