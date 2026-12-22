import { mount, shallowMount } from '@vue/test-utils'
import { language } from '@/lib/i18n'
import { markRaw, nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import TranscriptView, { layoutTranscript } from '@/features/transcript/TranscriptView.vue'
import TurnView from '@/features/transcript/TurnView.vue'
import { buildBlocks } from '@/features/transcript/blocks'
import type { Item } from '@/protocol/types'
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
  let layout = layoutTranscript(items, undefined, opts)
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

    layout = layoutTranscript(items, layout, opts)
    const { blocks, thinking } = layout
    expect({ blocks, thinking }, `step ${step}`).toStrictEqual(buildBlocks(items, undefined, opts))
  }
})

it('preserves a tool run when a hidden thought in the middle changes', () => {
  const opts = { thinking: false, itemBase: 12 }
  const items = [{ id: 'a', role: 'tool' }, { id: 'b', role: 'thinking', text: 'draft' }, { id: 'c', role: 'tool' }]
  const first = layoutTranscript(items, undefined, opts)
  items[1] = { ...items[1], text: 'updated' }
  const before = first.blocks[0]
  const after = layoutTranscript(items, first, opts).blocks[0]
  if (before.kind !== 'turn' || after.kind !== 'turn') throw new Error('expected turn')
  expect(after.parts[0]).toBe(before.parts[0])
})

it('does not regroup the stable prefix or replace unchanged parts on a streaming tail', () => {
  const text = vi.fn(() => 'cached Markdown')
  const items: Item[] = [
    { id: 'reply', role: 'assistant', get text() { return text() } },
    { id: 'call', role: 'tool' },
    { id: 'last', role: 'assistant', thinking: 'plan', text: 'writing', running: true },
  ]
  const opts = { thinking: true, itemBase: 4 }
  const previous = layoutTranscript(items, undefined, opts)
  const old = previous.blocks[0]
  text.mockClear()
  items[2] = { ...items[2], text: 'writing more' }
  const next = layoutTranscript(items, previous, opts)
  expect(text).not.toHaveBeenCalled()
  const turn = next.blocks[0]
  if (old.kind !== 'turn' || turn.kind !== 'turn') throw new Error('expected turn')
  expect(turn.parts.map(p => p.kind)).toEqual(['text', 'tools', 'thinking', 'text'])
  for (let i = 0; i < 3; i++) expect(turn.parts[i]).toBe(old.parts[i])
  expect(turn.parts[3]).not.toBe(old.parts[3])
  expect(old.items[2].text).toBe('writing')

  // A deferred boundary can split the turn and rejoin it on materialization.
  const deferred = layoutTranscript([...items.slice(0, 2), { ...items[2], deferredBytes: 123 }], next, opts)
  const restored = layoutTranscript(items, deferred, opts)
  expect(text).not.toHaveBeenCalled()
  expect(restored.blocks).toStrictEqual(buildBlocks(items, undefined, opts).blocks)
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
