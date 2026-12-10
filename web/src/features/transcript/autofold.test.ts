import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, inject, nextTick } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import { registerToolCard, type ToolCardProps, type Unregister } from '@/ext'
import { language } from '@/lib/i18n'
import { connection } from '@/stores/connection'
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
  undo.push(registerToolCard('*', { card: Probe }))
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

describe('tool cards open by themselves', () => {
  it('knows edit, write and worker only', () => {
    expect(['edit', 'write', 'worker', 'functions.Edit', 'Worker'].map(autoTool)).toEqual([true, true, true, true, true])
    expect(['read', 'bash', 'codemode', '', undefined].map(autoTool)).toEqual([false, false, false, false, false])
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
      { id: 'w1', role: 'tool', toolName: 'worker', messageIndex: 1, hasResult: true },
      { id: 'b1', role: 'tool', toolName: 'bash', messageIndex: 1, running: true },
    ])
    // A finished group starts folded: open it to see the cards.
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it('opens the group while a worker runs, then folds it again', async () => {
    const items: Item[] = [
      { id: 'r1', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'w2', role: 'tool', toolName: 'worker', messageIndex: 1, running: true },
    ]
    group(items)
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(true)
    expect(auto('w2')).toBe('true')
    expect(auto('r1')).toBe('false')
    await w!.setProps({ items: [items[0], { ...items[1], running: false, hasResult: true }] })
    vi.advanceTimersByTime(AUTO_CLOSE_MS + 1)
    await nextTick()
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(false)
  })

  it('still opens a merged group while an edit in it runs', async () => {
    // With thinking hidden, calls of several messages form one group.
    const items: Item[] = [
      { id: 'm1', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'm2', role: 'tool', toolName: 'bash', messageIndex: 2, hasResult: true },
      { id: 'm3', role: 'tool', toolName: 'edit', messageIndex: 3, running: true },
    ]
    group(items)
    expect(w!.find('[data-testid="tool-group-body"]').exists()).toBe(true)
    expect(auto('m3')).toBe('true')
    await w!.setProps({ items: [items[0], items[1], { ...items[2], running: false, hasResult: true }] })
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
