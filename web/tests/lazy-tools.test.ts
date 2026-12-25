import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { markRaw } from 'vue'
import { install as tools } from '@/features/tools'
import { install as inspector } from '@/features/inspector'
import { install as plugins } from '@/features/plugins'
import { toolParent } from '@/features/plugins/toolView'
import ToolGroup from '@/features/transcript/ToolGroup.vue'
import { Methods, type Item } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { currentTool, historyViewport } from '@/stores/sessionHistory'
import { closeInspector, ui } from '@/stores/ui'
import { flush, snapshot } from './helpers'

beforeAll(() => { tools(); plugins(); inspector() })
afterEach(() => {
  closeInspector()
  sessions.tabs = []
  transport.connection.state = 'idle'
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function show(item: Item | Item[]) {
  const list = Array.isArray(item) ? item : [item]
  const call = vi.spyOn(transport, 'call')
  transport.connection.state = 'open'
  const snap = markRaw({ ...snapshot('s', 3, list), itemBase: 41 })
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: snap } as Tab]
  sessions.activeId = 't'
  const tab = activeTab.value!
  const group = mount(ToolGroup, { props: { id: list[0].id, items: snap.items, tab, session: 's', readonly: false } })
  return { group, tab, call }
}

function chunk(item: Item) {
  const bytes = new TextEncoder().encode(JSON.stringify(item))
  return { revision: 3, data: btoa(String.fromCharCode(...bytes)), done: true, next: bytes.length }
}

describe('tools in a lazy window', () => {
  it('keeps clipped summaries distinct when details restore an id and the pinned row ages out', async () => {
    const stub = (): Item => ({ id: '', role: 'tool', toolName: 'bash', toolSummary: true, hasResult: true })
    const items = [stub(), stub()]
    const { group, call } = show(items)
    try {
      await group.setProps({ indexes: [41, 42] })
      await group.get('[data-testid="tool-group-toggle"]').trigger('click')
      const row = (index: number) => group.get(`[data-history-tool="@${index}"]`)
      const details = (id: string) => chunk({ id, role: 'tool', toolName: 'bash', hasResult: true, text: 'result ' + id })
      await row(42).get('[data-testid="tool-view"]').trigger('click')
      const secondKey = ui.inspector[0].key
      call.mockResolvedValueOnce(details('second'))
      await row(42).get('[data-testid="tool-toggle"]').trigger('click')
      await flush(12)
      expect(call).toHaveBeenCalledExactlyOnceWith(Methods.SessionItemChunk, { session: 's', revision: 3, index: 42, offset: 0 })
      expect(row(42).text()).toContain('result second')
      expect(row(41).find('[data-testid="tool-body"]').exists()).toBe(false)
      call.mockResolvedValueOnce(details('first'))
      await row(41).get('[data-testid="tool-view"]').trigger('click')
      const page = ui.inspector[0]
      expect(page.key).not.toBe(secondKey)
      const pane = mount(page.component, { props: page.props })
      await flush(12)
      expect(pane.text()).toContain('result first')
      pane.unmount()
      expect(row(42).text()).toContain('result second')
      await group.setProps({ items: [...items, stub(), stub(), stub(), stub()], indexes: [41, 42, 43, 44, 45, 46] })
      expect(group.find('[data-history-tool="@41"]').exists()).toBe(false)
      expect(row(42).text()).toContain('result second')
      expect(call).toHaveBeenCalledTimes(2)
    } finally { group.unmount() }
  })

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

  it('opens a display inspector directly and retries invalid content without widening the card', async () => {
    const base = { id: 'ask', role: 'tool', toolName: 'ask_question', hasResult: true }
    const { group, call } = show({ ...base, toolSummary: true, display: { plugin: '@host', title: [{ text: 'question hint · answer preview' }] } })
    expect(group.text()).toContain('question hint · answer preview')
    call.mockResolvedValueOnce(chunk({ ...base, id: 'wrong', text: 'another tool' }))
    await group.get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    await flush(12)
    expect(pane.text()).not.toContain('another tool')
    call.mockResolvedValueOnce(chunk({ ...base, text: 'full question', display: { plugin: '@host', detail: [{ kind: 'text', text: 'obsolete' }] } }))
    await pane.get('[data-testid="tool-load"] button').trigger('click')
    await flush(12)
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('full question')
    expect(pane.text()).not.toContain('obsolete')
    expect(call).toHaveBeenCalledTimes(2)
    pane.unmount(); group.unmount()
  })

  it.each([false, true])('uses native details for a display with reserved rows (flag in summary: %s)', async flag => {
    const base = { id: 'jobs', role: 'tool', toolName: 'jobs', hasResult: true }
    const display = { plugin: 'scheduler', title: [{ text: 'batch' }], genericDetail: flag }
    const { group, call } = show({ ...base, display, toolSummary: true })
    expect(group.get('[data-display-source]').text()).toBe('scheduler')
    expect(call).not.toHaveBeenCalled()
    call.mockResolvedValueOnce(chunk({
      ...base, text: '{"out":"<script>"}', arguments: '{"nested":[1]}', details: { result: 'ok' },
      display: { ...display, genericDetail: true, detail: [{ kind: 'list', rows: [{
        spans: [{ text: 'reserved row' }],
      }] }] },
    }))
    await group.get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    await flush(12)
    expect(call.mock.calls).toEqual([[Methods.SessionItemChunk, { session: 's', revision: 3, index: 41, offset: 0 }]])
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('{\n  "out": "<script>"\n}')
    expect(pane.find('script,[data-display-raw]').exists()).toBe(false)
    expect(pane.text()).not.toContain('reserved row')
    await pane.findAll('button').find(b => b.text() === 'Arguments')!.trigger('click')
    expect(pane.text()).toContain('"nested": [\n    1')
    expect(group.get('[data-display-source]').text()).toBe('scheduler')
    pane.unmount(); group.unmount()
  })

  it('folds projected summary rows without fetching the full item', async () => {
    const { group, call } = show({
      id: 'lint', role: 'tool', toolName: 'lint', hasResult: true, toolSummary: true,
      display: { plugin: '@host', title: [{ text: 'findings' }], blocks: [
        { kind: 'list', rows: [{ spans: [{ text: 'first finding', tone: 'muted' }] }] },
      ] },
    })
    expect(group.text()).not.toContain('first finding')
    await group.get('[data-testid="tool-toggle"]').trigger('click')
    expect(group.get('[data-testid="tool-body"]').text()).toContain('first finding')
    expect(group.get('li .text-muted').text()).toBe('first finding')
    expect(group.get('li').find('.line-through').exists()).toBe(false)
    expect(call).not.toHaveBeenCalled()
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

  it('auto-closes a live display without fetching and loads its details on demand', async () => {
    vi.useFakeTimers()
    const base = { id: 'review', role: 'tool', toolName: 'review' }
    const display = (text: string): NonNullable<Item['display']> => ({
      plugin: 'demo', expanded: true, title: [{ text: 'review progress' }],
      blocks: [{ kind: 'list', rows: [{ spans: [{ text }] }] }],
    })
    const { group, call, tab } = show({ ...base, running: true, display: display('live row') })
    expect(group.get('li').text()).toBe('live row')
    const item = { ...base, toolSummary: true, hasResult: true, display: display('finished row') }
    tab.snapshot = markRaw(snapshot('s', 3, [item]))
    await group.setProps({ items: [item] })
    expect(group.get('li').text()).toBe('finished row')
    await vi.advanceTimersByTimeAsync(3100)
    expect(group.text()).toContain('review progress')
    expect(group.find('li').exists()).toBe(false)
    await group.get('[data-testid="tool-toggle"]').trigger('click')
    expect(group.get('li').text()).toBe('finished row')
    expect(call).not.toHaveBeenCalled()
    call.mockResolvedValueOnce(chunk({ ...base, hasResult: true, text: 'full report', display: item.display }))
    await group.get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    await flush(12)
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('full report')
    expect(call).toHaveBeenCalledTimes(1)
    pane.unmount(); group.unmount()
  })
  it('keeps the original lazy preview on folded rows after the full tool loads, is inspected or remounts', async () => {
    const plan = { id: 'plan', role: 'tool', toolName: 'update_plan', hasResult: true }
    const bash = { id: 'sh', role: 'tool', toolName: 'bash', hasResult: true }
    const stubs = [
      { ...plan, toolSummary: true, toolHint: '3 steps', text: '1/3 done' },
      { ...bash, toolSummary: true, toolHint: 'make check', text: 'ok' },
    ]
    const { group, tab, call } = show(stubs)
    await group.get('[data-testid="tool-group-toggle"]').trigger('click')
    const row = (tool: string) => group.get(`[data-tool="${tool}"]`)
    const folded = (tool: string) => ({
      summary: row(tool).get('[data-testid="tool-summary"]').text(),
      title: row(tool).get('[data-testid="tool-toggle"]').attributes('title'),
    })
    expect(folded('update_plan')).toEqual({ summary: '3 steps · 1/3 done', title: '3 steps · 1/3 done' })
    expect(folded('bash')).toEqual({ summary: 'make check · ok', title: 'make check · ok' })

    const steps = [{ step: 'Inspect cards', status: 'completed' }, { step: 'Fix fold', status: 'in_progress' }, { step: 'Verify', status: 'pending' }]
    call.mockResolvedValueOnce(chunk({ ...plan, arguments: { explanation: 'why', steps }, text: 'Plan updated' }))
    await row('update_plan').get('[data-testid="tool-toggle"]').trigger('click')
    await flush(12)
    expect(row('update_plan').get('[data-testid="tool-body"]').text()).toContain('Plan updated')
    expect(row('update_plan').get('[data-testid="tool-body"]').text()).toContain('"steps": [')
    await row('update_plan').get('[data-testid="tool-toggle"]').trigger('click')
    expect(row('update_plan').find('[data-testid="tool-body"]').exists()).toBe(false)
    expect(folded('update_plan')).toEqual({ summary: '3 steps · 1/3 done', title: '3 steps · 1/3 done' })
    await row('update_plan').get('[data-testid="tool-toggle"]').trigger('click')
    expect(row('update_plan').get('[data-testid="tool-body"]').text()).toContain('Plan updated')
    await row('update_plan').get('[data-testid="tool-toggle"]').trigger('click')

    // Inspecting directly loads the full bash call; the folded row keeps its preview.
    call.mockResolvedValueOnce(chunk({ ...bash, arguments: { command: 'make check all' }, text: 'full output' }))
    await row('bash').get('[data-testid="tool-view"]').trigger('click')
    const page = ui.inspector[0]
    const pane = mount(page.component, { props: page.props })
    await flush(12)
    expect(pane.text()).toContain('make check all')
    expect(folded('bash')).toEqual({ summary: 'make check · ok', title: 'make check · ok' })
    await row('bash').get('[data-testid="tool-toggle"]').trigger('click')
    expect(row('bash').get('[data-testid="tool-body"]').text()).toContain('full output')
    await row('bash').get('[data-testid="tool-toggle"]').trigger('click')
    expect(folded('bash')).toEqual({ summary: 'make check · ok', title: 'make check · ok' })
    pane.unmount(); group.unmount()

    const again = mount(ToolGroup, { props: { id: 'plan', items: tab.snapshot!.items, tab, session: 's', readonly: false } })
    const remounted = (tool: string) => again.get(`[data-tool="${tool}"] [data-testid="tool-summary"]`).text()
    expect(remounted('update_plan')).toBe('3 steps · 1/3 done')
    expect(remounted('bash')).toBe('make check · ok')
    expect(call).toHaveBeenCalledTimes(2)
    again.unmount()
  })

  it('tracks currentTool and toolParent across updates, prepended pages, and duplicate IDs', () => {
    const initial: Item = { id: 'tool:1', role: 'tool', toolName: 'bash', text: 'v1' }
    const tab = { id: 't', session: 's', snapshot: markRaw(snapshot('s', 1, [{ id: 'u1', role: 'user', text: 'hi' }, initial])) } as Tab
    expect(currentTool(tab, initial).text).toBe('v1')
    tab.snapshot = markRaw({ ...tab.snapshot!, revision: 2, items: [tab.snapshot!.items[0], { ...initial, text: 'v2' }] })
    expect(currentTool(tab, initial).text).toBe('v2')
    tab.snapshot = markRaw({ ...tab.snapshot!, revision: 3, itemBase: 0, items: [{ id: 'u0', role: 'user', text: 'old' }, ...tab.snapshot!.items] })
    expect(currentTool(tab, initial).text).toBe('v2')
    expect(toolParent(tab, 'tool:1')?.text).toBe('v2')
    tab.snapshot = markRaw({ ...tab.snapshot!, revision: 4, items: [...tab.snapshot!.items, { id: 'tool:1', role: 'tool', toolName: 'bash', text: 'dup' }] })
    expect(toolParent(tab, 'tool:1')).toBeUndefined()
  })
})
