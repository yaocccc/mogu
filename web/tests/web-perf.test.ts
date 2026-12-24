// @vitest-environment jsdom
// From web/: MOGU_BENCH=1 npm test -- web-perf --reporter=verbose
import { mount } from '@vue/test-utils'
import { computed, defineComponent, h, markRaw, nextTick, toRaw } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { findCommand, regionComponents, registerCommand, registerRegion, registerToolCard, resolveToolCard } from '@/ext'
import { language } from '@/lib/i18n'
import { renderMarkdown } from '@/lib/markdown'
import { imageURL } from '@/lib/images'
import { applyPatch } from '@/protocol/apply'
import RouteStatus from '@/features/composer/RouteStatus.vue'
import SessionSummary from '@/features/plugins/SessionSummary.vue'
import { toolParent } from '@/features/plugins/toolView'
import Sidebar from '@/features/sidebar/Sidebar.vue'
import { tabTarget } from '@/features/sidebar/actions'
import GenericToolDetail from '@/features/tools/GenericToolDetail.vue'
import { diffCounts, lineDiff } from '@/features/tools/diff'
import OutputView from '@/features/tools/OutputView.vue'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import TurnView from '@/features/transcript/TurnView.vue'
import SystemView from '@/features/transcript/SystemView.vue'
import ThinkingBlock from '@/features/transcript/ThinkingBlock.vue'
import OtherView from '@/features/transcript/OtherView.vue'
import ThemePicker from '@/features/settings/ThemePicker.vue'
import { buildBlocks, type TurnBlock } from '@/features/transcript/blocks'
import { recordRun } from '@/features/transcript/stats'
import type { Item, Working } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { nextRoute, sessionRoutes } from '@/stores/routes'
import { currentTool } from '@/stores/sessionHistory'
import { openSession, sessionAction, sessions, tabMeta, type Tab } from '@/stores/sessions'
import { setTheme, ui } from '@/stores/ui'
import { workspace } from '@/stores/workspace'
import { flush, info, snapshot } from './helpers'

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

  it('decouples tabMeta reactivity from streaming text deltas while still updating on meta patches', () => {
    sessions.tabs = []
    sessions.activeId = ''
    const tab = openSession({ session: 's-meta', logicalId: 'l-meta', cwd: '/p' })!
    tab.snapshot = markRaw(snapshot('s-meta', 1, [{ id: 'u1', role: 'user', text: 'hi' }, { id: 'a1', role: 'assistant', text: 'hel' }]))
    let metaEvals = 0
    const metaBusy = computed(() => {
      metaEvals++
      return !!tabMeta(tab)?.busy
    })
    expect(metaBusy.value).toBe(false)
    expect(metaEvals).toBe(1)
    try {
      // Streaming text delta keeps snap.meta reference unchanged -> tabMeta must NOT re-evaluate.
      const patched = applyPatch(tab.snapshot!, { session: 's-meta', revision: 2, deltas: [{ index: 1, id: 'a1', text: 'lo' }] })
      expect(patched.ok).toBe(true)
      if (!patched.ok) throw new Error(patched.reason)
      tab.snapshot = markRaw(patched.snapshot)
      expect(metaBusy.value).toBe(false)
      expect(metaEvals).toBe(1)

      // Meta patch updates snap.meta -> tabMeta MUST re-evaluate.
      const metaPatched = applyPatch(tab.snapshot!, {
        session: 's-meta',
        revision: 3,
        meta: { ...tab.snapshot!.meta, busy: true },
      })
      expect(metaPatched.ok).toBe(true)
      if (!metaPatched.ok) throw new Error(metaPatched.reason)
      tab.snapshot = markRaw(metaPatched.snapshot)
      expect(metaBusy.value).toBe(true)
      expect(metaEvals).toBe(2)
    } finally {
      sessions.tabs = []
      sessions.activeId = ''
    }
  })

  it('caches imageURL per image object without re-scanning base64', () => {
    const img = { mimeType: 'image/png', data: 'iVBORw0KGgo=' }
    const replaceSpy = vi.spyOn(String.prototype, 'replace')
    try {
      const first = imageURL(img)
      const callsAfterFirst = replaceSpy.mock.calls.length
      const second = imageURL(img)
      expect(second).toBe(first)
      expect(replaceSpy.mock.calls.length).toBe(callsAfterFirst)
    } finally {
      replaceSpy.mockRestore()
    }
  })

  it('scopes SystemView fold state per session', async () => {
    const block = { kind: 'system' as const, key: 'system:@0', index: 0, item: { id: 'sys0', role: 'system', text: 'Context compacted\nDetails' } }
    const a = mount(SystemView, { props: { block, scope: 'sess-a\0' } })
    const b = mount(SystemView, { props: { block, scope: 'sess-b\0' } })
    try {
      await a.get('[data-testid="summary-toggle"]').trigger('click')
      expect(a.find('[data-testid="summary-text"]').exists()).toBe(true)
      expect(b.find('[data-testid="summary-text"]').exists()).toBe(false)
    } finally {
      a.unmount()
      b.unmount()
    }
  })

  it('does not hijack arrow keys inside ThemePicker OS selects', async () => {
    setTheme('system')
    const w = mount(ThemePicker)
    try {
      const sel = w.get('[data-testid="system-light"]')
      await sel.trigger('keydown', { key: 'ArrowDown' })
      expect(ui.theme).toBe('system')
      expect(w.find('[data-testid="system-light"]').exists()).toBe(true)
    } finally {
      w.unmount()
    }
  })

  it('sanitizes ANSI and BiDi controls in ThinkingBlock, OtherView, and OutputView', async () => {
    const dirty = '\x1b[31mred\x1b[0m\u202ebidi'
    const thinking = mount(ThinkingBlock, { props: { part: { kind: 'thinking', key: 'th', index: 0, text: dirty, running: false }, scope: 'san:' } })
    const other = mount(OtherView, { props: { block: { kind: 'other', key: 'o', index: 0, item: { id: 'o1', role: '\x1b[32mcustom', text: dirty } } } })
    const output = mount(OutputView, { props: { text: dirty } })
    try {
      await thinking.get('[data-testid="thinking-toggle"]').trigger('click')
      expect(thinking.get('[data-testid="thinking-text"]').text()).toBe('redbidi')
      expect(other.text()).toContain('custom')
      expect(other.text()).toContain('redbidi')
      expect(other.text()).not.toMatch(/[\x1b\u202e]/)
      expect(output.text()).toBe('redbidi')
    } finally {
      thinking.unmount()
      other.unmount()
      output.unmount()
    }
  })

  it('does not re-trigger nextRoute, Sidebar, RouteStatus, or SessionSummary on streaming text deltas', async () => {
    sessions.tabs = []
    sessions.active = []
    sessions.activeId = ''
    const prevState = connection.state
    const prevInfo = daemon.info
    const prevCwd = workspace.cwd
    connection.state = 'idle'
    workspace.cwd = '/p'
    daemon.info = info({ pluginWidgets: [{ kind: 'summary', id: 'demo.todo', title: 'Tasks' }] })

    const tab = openSession({ session: 's-stream', logicalId: 'l-stream', cwd: '/p' })!
    await flush()
    connection.state = 'open'
    tab.phase = 'ready'
    tab.actionVersions = { commands: 1 }
    tab.snapshot = markRaw(snapshot(
      's-stream',
      1,
      [{ id: 'u1', role: 'user', text: 'hi' }, { id: 'a1', role: 'assistant', text: 'hel' }],
      { logicalId: 'l-stream', file: '/p/s.jsonl', source: 'b1', activeRoute: 'r1', busy: true, actions: { commands: true } },
    ))

    const raw = toRaw(tab)
    const snapDesc = Object.getOwnPropertyDescriptor(raw, 'snapshot')!
    let snapshotGets = 0
    Object.defineProperty(raw, 'snapshot', {
      configurable: true,
      enumerable: true,
      get() {
        snapshotGets++
        return snapDesc.get!.call(this)
      },
      set(v) {
        snapDesc.set!.call(this, v)
      },
    })

    let routeEvals = 0
    let targetEvals = 0
    let actionEvals = 0
    const next = computed(() => {
      routeEvals++
      return { next: nextRoute(tab), routes: sessionRoutes(tab, [{ routeId: 'r1', backendId: 'b1', backendName: 'B1', provider: 'p1', model: 'm1', name: 'M1', images: false, available: true }]) }
    })
    const target = computed(() => {
      targetEvals++
      return tabTarget(tab, 'Title')
    })
    const action = computed(() => {
      actionEvals++
      return sessionAction(tab, 'commands')
    })

    let sidebarUpdates = 0
    let routeStatusUpdates = 0
    let summaryUpdates = 0
    const sidebar = mount(Sidebar, {
      attrs: { onVnodeUpdated: () => { sidebarUpdates++ } },
      global: { stubs: { ProjectPicker: true, PluginPanel: true, PluginFooter: true, Region: true } },
    })
    const routeStatus = mount(RouteStatus, {
      props: { tab },
      attrs: { onVnodeUpdated: () => { routeStatusUpdates++ } },
    })
    const summary = mount(SessionSummary, {
      attrs: { onVnodeUpdated: () => { summaryUpdates++ } },
    })

    try {
      // Initial evaluation and mount of Sidebar, RouteStatus, SessionSummary, nextRoute,
      // sessionRoutes, tabTarget, and sessionAction must read tabMeta(tab), never tab.snapshot.
      expect(next.value.next.routeId).toBe('r1')
      expect(target.value?.file).toBe('/p/s.jsonl')
      expect(action.value?.key).toBeTruthy()
      expect(snapshotGets).toBe(0)
      expect(routeEvals).toBe(1)
      expect(targetEvals).toBe(1)
      expect(actionEvals).toBe(1)

      // Stream 5 text deltas keeping snap.meta identical: none of the hot computeds or
      // mounted components may re-evaluate or re-render.
      snapshotGets = 0
      sidebarUpdates = 0
      routeStatusUpdates = 0
      summaryUpdates = 0
      let curSnap = snapDesc.get!.call(raw)!
      for (let rev = 2; rev <= 6; rev++) {
        const patched = applyPatch(curSnap, { session: 's-stream', revision: rev, deltas: [{ index: 1, id: 'a1', text: '!' }] })
        expect(patched.ok).toBe(true)
        if (!patched.ok) throw new Error(patched.reason)
        curSnap = markRaw(patched.snapshot)
        tab.snapshot = curSnap
        await nextTick()
      }
      const mountedGets = snapshotGets

      expect(next.value.next.routeId).toBe('r1')
      expect(target.value?.file).toBe('/p/s.jsonl')
      expect(action.value?.key).toBeTruthy()
      expect(routeEvals).toBe(1)
      expect(targetEvals).toBe(1)
      expect(actionEvals).toBe(1)
      expect(sidebarUpdates).toBe(0)
      expect(routeStatusUpdates).toBe(0)
      expect(summaryUpdates).toBe(0)

      // A genuine meta patch MUST still invalidate and update all reactive consumers.
      const metaPatch = applyPatch(curSnap, {
        session: 's-stream',
        revision: 7,
        meta: { ...curSnap.meta, activeRoute: 'r2', file: '/p/s2.jsonl', name: 'Renamed', busy: false },
      })
      expect(metaPatch.ok).toBe(true)
      if (!metaPatch.ok) throw new Error(metaPatch.reason)
      curSnap = markRaw(metaPatch.snapshot)
      tab.snapshot = curSnap
      await nextTick()

      expect(next.value.next.routeId).toBe('r2')
      expect(target.value?.file).toBe('/p/s2.jsonl')
      expect(routeEvals).toBe(2)
      expect(targetEvals).toBe(2)
      expect(sidebarUpdates).toBeGreaterThan(0)
      expect(sidebar.text()).toContain('Renamed')

      // Unmount components and stream 5 more deltas: snapshot getter count must match baseline
      // (confirming Sidebar, RouteStatus, and SessionSummary added 0 snapshot reads per delta).
      sidebar.unmount()
      routeStatus.unmount()
      summary.unmount()
      snapshotGets = 0
      for (let rev = 8; rev <= 12; rev++) {
        const patched = applyPatch(curSnap, { session: 's-stream', revision: rev, deltas: [{ index: 1, id: 'a1', text: '!' }] })
        expect(patched.ok).toBe(true)
        if (!patched.ok) throw new Error(patched.reason)
        curSnap = markRaw(patched.snapshot)
        tab.snapshot = curSnap
        await nextTick()
      }
      expect(mountedGets).toBe(snapshotGets)
    } finally {
      sidebar.unmount()
      routeStatus.unmount()
      summary.unmount()
      Object.defineProperty(raw, 'snapshot', snapDesc)
      connection.state = prevState
      daemon.info = prevInfo
      workspace.cwd = prevCwd
      sessions.tabs = []
      sessions.active = []
      sessions.activeId = ''
    }
  })

  it('caches ext registries so repeated lookups do not re-sort', () => {
    const CardA = defineComponent({ name: 'CardA', render: () => null })
    const CardB = defineComponent({ name: 'CardB', render: () => null })
    const unreg = [
      registerCommand({ name: 'perf-a', description: () => 'a', run: () => {}, order: 2 }),
      registerCommand({ name: 'perf-b', description: () => 'b', run: () => {}, order: 1 }),
      registerToolCard('*', { card: CardA, order: 1 }),
      registerToolCard('perfTool', { card: CardB, order: 2 }),
      registerRegion('perf.region', CardA, { order: 2 }),
      registerRegion('perf.region', CardB, { order: 1 }),
    ]
    try {
      // Prime cached computeds once.
      expect(findCommand('perf-a')?.name).toBe('perf-a')
      expect(resolveToolCard({ id: '1', role: 'tool', toolName: 'perfTool' })?.card).toBe(CardB)
      expect(regionComponents('perf.region')).toEqual([CardB, CardA])

      const sortSpy = vi.spyOn(Array.prototype, 'sort')
      try {
        for (let i = 0; i < 20; i++) {
          expect(findCommand('perf-b')?.name).toBe('perf-b')
          expect(findCommand('missing')).toBeUndefined()
          expect(resolveToolCard({ id: '1', role: 'tool', toolName: 'perfTool' })?.card).toBe(CardB)
          expect(resolveToolCard({ id: '2', role: 'tool', toolName: 'other' })?.card).toBe(CardA)
          expect(regionComponents('perf.region')).toEqual([CardB, CardA])
        }
        expect(sortSpy).not.toHaveBeenCalled()
      } finally {
        sortSpy.mockRestore()
      }
    } finally {
      for (const u of unreg) u()
    }
  })

  it('defers GenericToolDetail JSON formatting until Arguments or Details are expanded and still copies when collapsed', async () => {
    const item: Item = {
      id: 'tool:lazy',
      role: 'tool',
      toolName: 'custom',
      arguments: { query: 'hello', nested: [1, 2, 3] },
      details: { count: 42 },
      text: 'ok',
      hasResult: true,
    }
    const prevLang = language.value
    const prevSecure = Object.getOwnPropertyDescriptor(window, 'isSecureContext')
    const prevClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    language.value = 'en'
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true })
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const stringifySpy = vi.spyOn(JSON, 'stringify')
    const page = mount(GenericToolDetail, { props: { item, tab: null, session: '', readonly: true } })
    try {
      expect(stringifySpy).not.toHaveBeenCalled()
      expect(page.text()).toContain('Arguments')
      expect(page.text()).toContain('Details')

      // Copy works even while Arguments is collapsed.
      const copyButtons = page.findAll('button').filter(b => b.text().includes('Copy'))
      await copyButtons.at(-1)!.trigger('click')
      expect(writeText).toHaveBeenCalledWith(JSON.stringify(item.arguments, null, 2))

      // Expanding Arguments and Details renders their formatted JSON lazily.
      stringifySpy.mockClear()
      await page.findAll('button').find(b => b.text().includes('Arguments'))!.trigger('click')
      await page.findAll('button').find(b => b.text().includes('Details'))!.trigger('click')
      expect(stringifySpy).toHaveBeenCalledTimes(2)
      expect(page.text()).toContain('"query": "hello"')
      expect(page.text()).toContain('"count": 42')
    } finally {
      stringifySpy.mockRestore()
      page.unmount()
      language.value = prevLang
      if (prevSecure) Object.defineProperty(window, 'isSecureContext', prevSecure)
      if (prevClipboard) Object.defineProperty(navigator, 'clipboard', prevClipboard)
    }
  })

  it('computes collision-free NUL-free sessionAction keys without JSON.stringify and tracks currentTool/toolParent safely', () => {
    const prevState = connection.state
    connection.state = 'open'
    const tab = {
      id: 't:1',
      session: 's:a',
      logicalId: 'l\0id',
      file: '',
      cwd: '/p',
      phase: 'ready',
      actionVersions: { commands: 3 },
      snapshot: markRaw(snapshot('s:a', 1, [
        { id: 'u1', role: 'user', text: 'hi' },
        { id: 'tool:1', role: 'tool', toolName: 'bash', text: 'v1' },
      ], { logicalId: 'l\0id', source: 'b%1', actions: { commands: true } })),
      draft: '',
      pending: '',
      sending: false,
      unread: false,
      staged: {},
    } as Tab
    const stringifySpy = vi.spyOn(JSON, 'stringify')
    try {
      const a = sessionAction(tab, 'commands')
      expect(a).toBeTruthy()
      expect(a!.key).not.toContain('\0')
      expect(stringifySpy).not.toHaveBeenCalled()

      // Different separator split must produce a different key.
      const other = { ...tab, id: 't', session: '1:s:a', snapshot: markRaw(snapshot('1:s:a', 1, [], { logicalId: 'l\0id', source: 'b%1', actions: { commands: true } })) } as Tab
      expect(sessionAction(other, 'commands')?.key).not.toBe(a!.key)

      // currentTool tracks streaming delta, older-page itemBase prepend, and index shifts.
      const initial = tab.snapshot!.items[1]
      expect(currentTool(tab, initial).text).toBe('v1')
      tab.snapshot = markRaw({ ...tab.snapshot!, revision: 2, items: [tab.snapshot!.items[0], { ...initial, text: 'v2' }] })
      expect(currentTool(tab, initial).text).toBe('v2')
      tab.snapshot = markRaw({ ...tab.snapshot!, revision: 3, itemBase: 0, items: [{ id: 'u0', role: 'user', text: 'old' }, ...tab.snapshot!.items] })
      expect(currentTool(tab, initial).text).toBe('v2')

      // toolParent returns unique match and rejects duplicate IDs.
      expect(toolParent(tab, 'tool:1')?.text).toBe('v2')
      tab.snapshot = markRaw({ ...tab.snapshot!, revision: 4, items: [...tab.snapshot!.items, { id: 'tool:1', role: 'tool', toolName: 'bash', text: 'dup' }] })
      expect(toolParent(tab, 'tool:1')).toBeUndefined()
    } finally {
      stringifySpy.mockRestore()
      connection.state = prevState
    }
  })
})
