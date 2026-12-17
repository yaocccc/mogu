import { mount, shallowMount } from '@vue/test-utils'
import { language } from '@/lib/i18n'
import { markRaw, nextTick } from 'vue'
import { expect, it } from 'vitest'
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

it('matches a fresh render as segment boundaries move, translate and gain earlier rows', async () => {
  const originalLanguage = language.value
  language.value = 'en'
  const first = { segmentId: 'one', source: 'pi' }
  const second = { segmentId: 'two', source: 'codex' }
  const items: Item[] = [
    { ...first, id: 'u', role: 'user', text: 'question' },
    { ...first, id: 'a', role: 'assistant', text: 'reply' },
    { ...second, id: 'v', role: 'user', text: 'next' },
    { ...second, id: 'b', role: 'assistant', text: 'tail' },
  ]
  const render = () => mount(TranscriptView, { props: { items: items.slice(), readonly: true } })
  const view = render()
  async function check(labels: string[]) {
    await view.setProps({ items: items.slice() })
    const fresh = render()
    try {
      expect(view.findAll('[data-testid="segment-source"]').map(el => el.text())).toEqual(labels)
      expect(view.element.innerHTML).toBe(fresh.element.innerHTML)
    } finally { fresh.unmount() }
  }
  try {
    items[3] = { ...items[3], text: 'tail delta' }
    await check(['Source · pi', 'Source · codex'])
    items[2] = { ...items[2], ...first }
    await check(['Source · pi', 'Source · codex'])
    items.unshift({ ...first, id: 'older', role: 'user', text: 'older' })
    items[4] = { ...items[4], ...first }
    await check(['Source · pi'])
    items[3] = { ...second, id: 'gap', role: 'history_gap', historyGap: 'missing' }
    language.value = 'zh'
    await check(['来源 · pi', '来源 · codex', '来源 · pi'])
    expect(view.text()).toContain('历史不可读或尚未核验 · missing')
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
