import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, inject, nextTick } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import type { ToolCardProps, Unregister } from '@/ext'
import { overrideToolCard } from '@/features/tools/resolve'
import { language } from '@/lib/i18n'
import { connection } from '@/stores/connection'
import ToolFrame from '@/ui/ToolFrame.vue'
import { cardFold, foldChoices } from '@/ui/folds'
import ToolGroup from './ToolGroup.vue'
import { AUTO_CLOSE_MS, TOOL_FOLD_KEY, autoTool, type ToolFold } from './autofold'
import { setExpanded } from './folds'

// A card that shows what the group tells it: open by itself or not.
const Probe = defineComponent({
  props: ['item', 'tab', 'session', 'readonly'],
  setup(p: ToolCardProps) {
    const fold = inject<ToolFold>(TOOL_FOLD_KEY)!
    return () => h('div', { 'data-stub': p.item.id, 'data-auto': String(fold.auto(p.item.id)), 'data-scope': fold.scope })
  },
})

let undo: Unregister[] = []
let w: VueWrapper | undefined
beforeEach(() => {
  vi.useFakeTimers()
  language.value = 'en'
  connection.state = 'open'
  undo.push(overrideToolCard('*', { card: Probe }))
})
afterEach(() => {
  w?.unmount()
  w = undefined
  undo.forEach((u) => u())
  undo = []
  vi.useRealTimers()
})

let n = 0
function group(items: Item[], readonly = false) {
  w = mount(ToolGroup, { props: { id: 'g' + ++n, items, tab: null, session: 'h1', readonly } })
  return w
}
const auto = (id: string) => w!.find(`[data-stub="${id}"]`).attributes('data-auto')

describe('long tool groups', () => {
  const calls = Array.from({ length: 8 }, (_, i): Item => ({ id: 'long:' + i, role: 'tool', toolName: 'read', hasResult: true }))

  it('shows the last four calls plus older failures and live calls, and can show the rest in order', async () => {
    const items = [...calls]
    items[0] = { ...items[0], error: true }
    items[2] = { ...items[2], running: true, hasResult: false }
    const g = group(items)
    expect(g.get('[data-testid="tool-group"]').classes()).toEqual(expect.arrayContaining(['border', 'border-frame', 'bg-tile']))
    expect(g.get('[data-testid="tool-group-toggle"]').attributes('data-failed')).toBe('true')
    await g.get('[data-testid="tool-group-toggle"]').trigger('click')
    const ids = () => g.findAll('[data-stub]').map((s) => s.attributes('data-stub'))
    const earlier = g.get('[data-testid="tool-group-earlier"]')
    expect(earlier.text()).toContain('2 earlier calls')
    expect(ids()).toEqual(['long:0', 'long:2', 'long:4', 'long:5', 'long:6', 'long:7'])
    await earlier.trigger('click')
    expect(earlier.attributes('aria-expanded')).toBe('true')
    expect(ids()).toEqual(calls.map((it) => it.id))
    await earlier.trigger('click')
    expect(ids()).toHaveLength(6)
  })

  it('keeps a manually expanded row as new calls arrive, until the user closes it', async () => {
    const useFold = cardFold(foldChoices(10))
    const Card = defineComponent({
      props: ['item', 'tab', 'session', 'readonly'],
      setup(p: ToolCardProps) {
        const fold = useFold(p)
        return () => h(ToolFrame, { name: p.item.id, status: 'done', icon: 'tool', open: fold.open.value, onToggle: fold.toggle })
      },
    })
    undo.push(overrideToolCard('read', { card: Card }))
    const first = { ...calls[0], details: { durationMs: 2300 }, estimatedTokens: 1000 }
    const g = group([first, ...calls.slice(1, 4)])
    await g.get('[data-testid="tool-group-toggle"]').trigger('click')
    expect(g.find('[data-testid="tool-group-earlier"]').exists()).toBe(false)
    const row = '[data-tool="long:0"]'
    expect(g.get(row).text()).toContain('2.3s')
    await g.get(row + ' button').trigger('click')
    await g.setProps({ items: [first, ...calls.slice(1)] })
    expect(g.get(row).attributes('data-open')).toBe('true')
    expect(g.get('[data-testid="tool-group-earlier"]').text()).toContain('3 earlier calls')
    await g.get(row + ' button').trigger('click')
    expect(g.find(row).exists()).toBe(false)
    expect(g.get('[data-testid="tool-group-earlier"]').text()).toContain('4 earlier calls')
  })
})

describe('tool cards open by themselves', () => {
  it('auto-opens only native file changes by name', () => {
    expect(['edit', 'write', 'worker', 'functions.Edit', 'Worker', 'fileChange'].map(autoTool)).toEqual([true, true, false, true, false, true])
    expect(['read', 'bash', 'codemode', '', undefined].map(autoTool)).toEqual([false, false, false, false, false])
  })

  it('respects the display over a native default and never auto-opens by a plugin tool name', () => {
    group([
      { id: 'c1', role: 'tool', toolName: 'edit', running: true, display: { plugin: 'demo' } },
      { id: 'c2', role: 'tool', toolName: 'worker', running: true },
    ])
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it('opens a running edit and folds it 3 s after it ends', async () => {
    const it: Item = { id: 'e1', role: 'tool', toolName: 'edit', messageIndex: 1, running: true }
    group([it])
    expect(auto('e1')).toBe('true')
    await w!.setProps({ items: [{ ...it, running: false, hasResult: true }] })
    expect(auto('e1')).toBe('true')
    vi.advanceTimersByTime(AUTO_CLOSE_MS - 10)
    await nextTick()
    expect(auto('e1')).toBe('true')
    vi.advanceTimersByTime(20)
    await nextTick()
    expect(auto('e1')).toBe('false')
  })

  it('never opens a call that had ended when first shown, nor other tools', () => {
    group([
      { id: 'w1', role: 'tool', toolName: 'review', display: { plugin: 'demo', expanded: true }, messageIndex: 1, hasResult: true },
      { id: 'b1', role: 'tool', toolName: 'bash', messageIndex: 1, running: true },
    ])
    // A finished group starts folded: open it to see the cards.
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it.each([
    ['a display requests expansion', [
      { id: 'r1', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'w2', role: 'tool', toolName: 'review', display: { plugin: 'demo', expanded: true }, messageIndex: 1, running: true },
    ]],
    // With thinking hidden, calls of several messages form one group.
    ['an edit in a merged group runs', [
      { id: 'm1', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'm2', role: 'tool', toolName: 'bash', messageIndex: 2, hasResult: true },
      { id: 'm3', role: 'tool', toolName: 'edit', messageIndex: 3, running: true },
    ]],
  ] as [string, Item[]][])('opens the group while %s, then folds it again', async (_, items) => {
    const last = items.at(-1)!
    group(items)
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(true)
    expect(auto(last.id)).toBe('true')
    expect(auto(items[0].id)).toBe('false')
    await w!.setProps({ items: [...items.slice(0, -1), { ...last, running: false, hasResult: true }] })
    vi.advanceTimersByTime(AUTO_CLOSE_MS + 1)
    await nextTick()
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it('keeps a fold choice made while the call runs', async () => {
    const items: Item[] = [
      { id: 'r2', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'w3', role: 'tool', toolName: 'write', messageIndex: 1, running: true },
    ]
    group(items)
    await w!.find('[data-testid="tool-group-toggle"]').trigger('click')
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
    await w!.setProps({ items: [items[0], { ...items[1], running: false, hasResult: true }] })
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it('shows a call that starts after the group was folded by hand', async () => {
    const first: Item = { id: 'r3', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true }
    const two: Item = { id: 'r4', role: 'tool', toolName: 'bash', messageIndex: 1, hasResult: true }
    group([first, two])
    setExpanded('h1|g' + n, false)
    await w!.setProps({ items: [first, two, { id: 'e5', role: 'tool', toolName: 'edit', messageIndex: 1, running: true }] })
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(true)
  })

  it('opens nothing by itself in a read-only recording', () => {
    group([{ id: 'e6', role: 'tool', toolName: 'edit', messageIndex: 1, running: true }], true)
    expect(auto('e6')).toBe('false')
  })

  it('folds ended calls at once when the connection is lost, and clears timers on unmount', async () => {
    const it: Item = { id: 'e7', role: 'tool', toolName: 'edit', messageIndex: 1, running: true }
    group([it, { id: 'e8', role: 'tool', toolName: 'write', messageIndex: 1, running: true }])
    await w!.setProps({ items: [{ ...it, running: false, hasResult: true }, { id: 'e8', role: 'tool', toolName: 'write', messageIndex: 1, running: true }] })
    expect(auto('e7')).toBe('true')
    connection.state = 'reconnecting' as typeof connection.state
    await nextTick()
    expect(auto('e7')).toBe('false')
    expect(auto('e8')).toBe('true')
    connection.state = 'open'
    await w!.setProps({ items: [{ ...it, running: false, hasResult: true }, { id: 'e8', role: 'tool', toolName: 'write', messageIndex: 1, hasResult: true }] })
    expect(vi.getTimerCount()).toBe(1)
    w!.unmount()
    w = undefined
    expect(vi.getTimerCount()).toBe(0)
  })

  it('scopes fold choices by tab or session', () => {
    group([{ id: 'e9', role: 'tool', toolName: 'edit', messageIndex: 1, running: true }])
    expect(w!.find('[data-stub="e9"]').attributes('data-scope')).toBe('h1|')
  })
})
