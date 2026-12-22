// @vitest-environment jsdom
// From web/: MOGU_BENCH=1 npm test -- web-perf --reporter=verbose
import { mount } from '@vue/test-utils'
import { defineComponent, h, markRaw, nextTick } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { renderMarkdown } from '@/lib/markdown'
import { diffCounts, lineDiff } from '@/features/tools/diff'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import TurnView from '@/features/transcript/TurnView.vue'
import { buildBlocks, type TurnBlock } from '@/features/transcript/blocks'
import { recordRun } from '@/features/transcript/stats'
import type { Item, Working } from '@/protocol/types'
import { sessions, type Tab } from '@/stores/sessions'
import { snapshot } from './helpers'

function medianUs(fn: () => void, iters = 20, runs = 9): number {
  for (let i = 0; i < 3; i++) fn()
  const samples: number[] = []
  for (let i = 0; i < runs; i++) {
    const start = performance.now()
    for (let n = 0; n < iters; n++) fn()
    samples.push(((performance.now() - start) * 1000) / iters)
  }
  samples.sort((a, b) => a - b)
  return samples[samples.length >> 1]
}

describe('web performance benchmarks & regressions', () => {
  it('renders preview-mode Markdown prose without scanning every sentence word', () => {
    const paragraph =
      'Updated internal/daemon/handle.go, internal/tui/sidebar.go, and web/src/protocol/apply.ts to fix v1.2.3 race conditions. ' +
      'Verified 100.0% pass rate across 677 unit tests in 4.25s with zero regressions in config.json or index.sqlite.\n\n'
    const prose = paragraph.repeat(40)
    const html = renderMarkdown(prose, true)
    expect(html).toContain('internal/daemon/handle.go')
    expect(html).not.toContain('file-preview-link')
    // Previewable paths still linkify identically when present.
    expect(renderMarkdown('Result saved to out/chart.png and ./report.html.', true)).toContain('file-preview-link')
    if (process.env.MOGU_BENCH) {
      console.log('renderMarkdown(prose, previewFiles=true):', medianUs(() => { renderMarkdown(prose, true) }, 10, 9).toFixed(1), 'µs')
    }
  })

  it('computes 500x500 lineDiff accurately and matches tie-breaking on duplicates', () => {
    const oldLines = Array.from({ length: 500 }, (_, i) => `const value_${i} = compute(${i}, "alpha");`)
    const newLines = oldLines.slice()
    for (let i = 5; i < 495; i += 25) newLines[i] = `const value_${i} = computeNext(${i}, "beta");`
    const oldText = oldLines.join('\n')
    const newText = newLines.join('\n')
    const rows = lineDiff(oldText, newText)
    expect(diffCounts(rows)).toEqual({ added: 20, removed: 20 })
    // Duplicate lines and removals-before-additions tie-break.
    expect(lineDiff('a\nb\na\nc', 'a\nx\na\nb\nc').map(r => r.kind + r.text)).toEqual([
      ' a', '-b', '+x', ' a', '+b', ' c',
    ])
    if (process.env.MOGU_BENCH) {
      console.log('lineDiff(500x500):', medianUs(() => { lineDiff(oldText, newText) }, 5, 9).toFixed(1), 'µs')
    }
  })

  it('toggling pending echo only re-renders the final turn row and runStats skips user rows', async () => {
    const turns = 120
    const items: Item[] = []
    for (let i = 0; i < turns; i++) {
      items.push({ id: `u${i}`, role: 'user', text: `question ${i}` })
      items.push({ id: `a${i}`, role: 'assistant', text: `answer ${i}` })
    }
    const rawItems = markRaw(items)
    const tab = {
      id: 't-memo',
      session: 's-memo',
      file: '',
      cwd: '/p',
      phase: 'ready',
      snapshot: markRaw(snapshot('s-memo', 1, rawItems)),
      draft: '',
      pending: '',
      sending: false,
      unread: false,
      staged: {},
    } as Tab
    sessions.tabs = [tab]
    sessions.activeId = tab.id
    const reactiveTab = sessions.tabs[0]

    let turnRenders = 0
    let userRenders = 0
    const TurnStub = defineComponent({
      props: ['block', 'beforeBoundary', 'runStats'],
      setup(props) {
        return () => {
          turnRenders++
          return h('div', { 'data-turn': props.block.key, 'data-before-boundary': String(!!props.beforeBoundary) })
        }
      },
    })
    const UserStub = defineComponent({
      props: ['block'],
      setup(props) {
        return () => {
          userRenders++
          return h('div', { 'data-user': props.block.key })
        }
      },
    })

    const view = mount(TranscriptView, {
      props: { items: rawItems, session: 's-memo' },
      global: {
        stubs: {
          TurnView: TurnStub,
          UserMessage: UserStub,
          HistoryControl: true,
          QueuedMessages: true,
          Region: true,
          ImageStrip: true,
        },
      },
    })
    try {
      expect(turnRenders).toBe(turns)
      expect(userRenders).toBe(turns)
      turnRenders = 0
      userRenders = 0

      // Toggle pending on (user sends a prompt): ONLY the final TurnView re-renders.
      reactiveTab.pending = 'new prompt'
      await nextTick()
      expect(userRenders).toBe(0)
      expect(turnRenders).toBe(1)
      const turnEls = view.findAll('[data-turn]')
      expect(turnEls.at(-1)?.attributes('data-before-boundary')).toBe('true')
      expect(turnEls.at(-2)?.attributes('data-before-boundary')).toBe('true')

      // Toggle pending off (prompt echoed): again ONLY the final TurnView re-renders.
      turnRenders = 0
      userRenders = 0
      reactiveTab.pending = ''
      await nextTick()
      expect(userRenders).toBe(0)
      expect(turnRenders).toBe(1)
      expect(turnEls.at(-1)?.attributes('data-before-boundary')).toBe('false')

      // Recording first run stats for this session must not re-render user rows.
      turnRenders = 0
      userRenders = 0
      const done: Working = {
        active: false, present: true,
        started: '2026-01-01T00:00:00Z', ended: '2026-01-01T00:00:04Z',
        turn: 1, input: 100, output: 50,
      }
      recordRun('s-memo', done, rawItems)
      await nextTick()
      expect(userRenders).toBe(0)
    } finally {
      view.unmount()
      sessions.tabs = []
      sessions.activeId = ''
    }
  })

  it('TurnView passes the exact absolute item index of its last text reply to MessageActions', () => {
    const items: Item[] = [
      { id: 't0', role: 'thinking', text: 'plan' },
      { id: 'r1', role: 'assistant', text: 'first' },
      { id: 'c1', role: 'tool', toolName: 'read', hasResult: true },
      { id: 'r2', role: 'assistant', text: 'second' },
      { id: 'c2', role: 'tool', toolName: 'bash', hasResult: true },
    ]
    const block = buildBlocks(items, undefined, { thinking: true, itemBase: 40 }).blocks[0] as TurnBlock
    const ActionsStub = defineComponent({
      props: ['item', 'index'],
      setup(props) {
        return () => h('div', { 'data-testid': 'actions-stub', 'data-id': props.item.id, 'data-index': String(props.index) })
      },
    })
    const wrapper = mount(TurnView, {
      props: { block, tab: null, session: 's', readonly: true },
      global: { stubs: { TurnPart: true, MessageActions: ActionsStub } },
    })
    try {
      const stub = wrapper.get('[data-testid="actions-stub"]')
      expect(stub.attributes('data-id')).toBe('r2')
      expect(stub.attributes('data-index')).toBe('43')
    } finally {
      wrapper.unmount()
    }
  })

  it('useHistory skips forced scroller layout measurement when no older pages or stubs exist', async () => {
    let rafCb: FrameRequestCallback | undefined
    const raf = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      rafCb = cb
      return 1
    })
    const caf = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    const items: Item[] = [{ id: 'u1', role: 'user', text: 'hi' }, { id: 'a1', role: 'assistant', text: 'hello' }]
    const tab = {
      id: 't-hist',
      session: 's-hist',
      file: '',
      cwd: '/p',
      phase: 'ready',
      snapshot: markRaw(snapshot('s-hist', 1, items)),
      draft: '',
      pending: '',
      sending: false,
      unread: false,
      staged: {},
    } as Tab
    sessions.tabs = [tab]
    sessions.activeId = tab.id
    const view = mount(TranscriptView, {
      props: { items, session: 's-hist' },
      global: { stubs: { TurnView: true, UserMessage: true, HistoryControl: true, QueuedMessages: true, Region: true } },
    })
    try {
      const scroller = view.get('[data-testid="transcript"]').element as HTMLElement
      const rectSpy = vi.spyOn(scroller, 'getBoundingClientRect')
      const nextItems = markRaw([...items.slice(0, 1), { id: 'a1', role: 'assistant', text: 'hello world' }])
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
})
