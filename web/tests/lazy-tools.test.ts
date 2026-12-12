import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { markRaw } from 'vue'
import { install as tools } from '@/features/tools'
import { install as inspector } from '@/features/inspector'
import { install as worker } from '@/features/worker'
import ToolGroup from '@/features/transcript/ToolGroup.vue'
import { Methods, type Item } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { historyViewport } from '@/stores/sessionHistory'
import { closeInspector, ui } from '@/stores/ui'
import { flush, snapshot } from './helpers'

beforeAll(() => { tools(); worker(); inspector() })
afterEach(() => {
  closeInspector()
  sessions.tabs = []
  transport.connection.state = 'idle'
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function show(item: Item) {
  const call = vi.spyOn(transport, 'call')
  transport.connection.state = 'open'
  const snap = markRaw({ ...snapshot('s', 3, [item]), itemBase: 41 })
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: snap } as Tab]
  sessions.activeId = 't'
  const tab = activeTab.value!
  const group = mount(ToolGroup, { props: { id: item.id, items: snap.items, tab, session: 's', readonly: false } })
  return { group, tab, call }
}

function chunk(item: Item) {
  const bytes = new TextEncoder().encode(JSON.stringify(item))
  return { revision: 3, data: btoa(String.fromCharCode(...bytes)), done: true, next: bytes.length }
}

describe('tools in a lazy window', () => {
  it('shows a folded hint and plain-text preview without prefetching, then shares an explicit read with the inspector', async () => {
    vi.useFakeTimers()
    const base = { id: 'bash', role: 'tool', toolName: 'bash', hasResult: true }
    const { group, tab, call } = show({ ...base, toolSummary: true, toolHint: 'make check', text: '<img src=x>\npreview' })
    historyViewport(tab, [41], false)
    await vi.advanceTimersByTimeAsync(1000)
    expect(group.get('[data-testid="tool-card"]').attributes('data-status')).toBe('done')
    expect(group.text()).toContain('make check · <img src=x> preview')
    expect(group.find('img').exists()).toBe(false)
    expect(call).not.toHaveBeenCalled()
    const result = chunk({ ...base, arguments: { command: 'make check all' }, text: 'full output' })
    let respond!: (value: typeof result) => void
    call.mockReturnValueOnce(new Promise<typeof result>(r => { respond = r }))
    const toggle = group.get('[data-testid="tool-toggle"]')
    await toggle.trigger('click')
    expect(group.find('[data-testid="tool-load"]').exists()).toBe(true)
    await group.get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    expect(call).toHaveBeenCalledWith(Methods.SessionItemChunk, { session: 's', revision: 3, index: 41, offset: 0 })
    respond(result)
    await flush(12)
    expect(group.text()).toContain('full output')
    expect(pane.text()).toContain('make check all')
    await toggle.trigger('click')
    await toggle.trigger('click')
    expect(group.text()).toContain('full output')
    expect(call).toHaveBeenCalledTimes(1)
    expect(tab.snapshot?.items[0].toolSummary).toBe(true)
    pane.unmount(); group.unmount()
  })

  it('opens a specialized inspector directly and retries invalid content without widening the card', async () => {
    const base = { id: 'ask', role: 'tool', toolName: 'ask_question', hasResult: true }
    const { group, call } = show({ ...base, toolSummary: true, toolHint: 'question hint', text: 'answer preview' })
    expect(group.text()).toContain('question hint · answer preview')
    call.mockResolvedValueOnce(chunk({ ...base, id: 'wrong', text: 'another tool' }))
    await group.get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    await flush(12)
    expect(pane.text()).not.toContain('another tool')
    call.mockResolvedValueOnce(chunk({ ...base, arguments: { question: 'full question' } }))
    await pane.get('[data-testid="tool-load"] button').trigger('click')
    await flush(12)
    expect(pane.text()).toContain('full question')
    expect(call).toHaveBeenCalledTimes(2)
    pane.unmount(); group.unmount()
  })

  it('keeps a plan foldable even before it has steps', async () => {
    const base = { id: 'plan', role: 'tool', toolName: 'update_plan', hasResult: true }
    const { group, call } = show({ ...base, toolSummary: true, toolHint: 'steps', text: 'updated' })
    expect(call).not.toHaveBeenCalled()
    call.mockResolvedValueOnce(chunk({ ...base, arguments: { steps: [{ goal: 'first step', status: 'completed' }] } }))
    await group.get('[data-testid="tool-toggle"]').trigger('click')
    await flush(12)
    expect(group.get('[data-testid="tool-body"]').text()).toContain('first step')
    expect(call).toHaveBeenCalledTimes(1)
    group.unmount()
  })

  it('restarts on an unrelated revision only while the same card stays open', async () => {
    vi.useFakeTimers()
    const base = { id: 'race', role: 'tool', toolName: 'bash', hasResult: true }
    const { group, call, tab } = show({ ...base, toolSummary: true, toolHint: 'command' })
    const toggle = group.get('[data-testid="tool-toggle"]')
    const answer = chunk({ ...base, text: 'retried output' })
    for (const revision of [4, 5]) {
      let respond!: (value: typeof answer) => void
      call.mockReturnValueOnce(new Promise<typeof answer>(r => { respond = r }))
      await toggle.trigger('click')
      tab.snapshot = markRaw({ ...tab.snapshot!, revision })
      respond({ ...answer, revision: revision - 1 })
      await flush(12)
      if (revision === 4) await toggle.trigger('click')
      else call.mockResolvedValueOnce({ ...answer, revision })
      await vi.advanceTimersByTimeAsync(500)
      expect(call).toHaveBeenCalledTimes(revision === 4 ? 1 : 3)
    }
    expect(call).toHaveBeenLastCalledWith(Methods.SessionItemChunk, { session: 's', revision: 5, index: 41, offset: 0 })
    expect(group.text()).toContain('retried output')
    group.unmount()
  })

  it('keeps a live worker visible without fetching on its auto-close timer, then loads tasks on demand', async () => {
    vi.useFakeTimers()
    const base = { id: 'worker', role: 'tool', toolName: 'worker' }
    const { group, call, tab } = show({ ...base, running: true, arguments: { task: { title: 'live task' } } })
    expect(group.text()).toContain('live task')
    const item = { ...base, toolSummary: true, hasResult: true, toolHint: 'batch', text: 'finished' }
    tab.snapshot = markRaw(snapshot('s', 3, [item]))
    await group.setProps({ items: [item] })
    await vi.advanceTimersByTimeAsync(3100)
    expect(group.text()).toContain('batch · finished')
    expect(call).not.toHaveBeenCalled()
    call.mockResolvedValueOnce(chunk({ ...base, hasResult: true, details: { kind: 'worker-ui', tasks: [{ title: 'recorded task', status: 'completed' }] } }))
    await group.get('[data-testid="worker-toggle"]').trigger('click')
    await flush(12)
    expect(group.get('[data-testid="worker-task"]').text()).toContain('recorded task')
    expect(call).toHaveBeenCalledTimes(1)
    group.unmount()
  })
})
