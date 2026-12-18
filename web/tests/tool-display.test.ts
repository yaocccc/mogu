import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { markRaw } from 'vue'
import { mount } from '@vue/test-utils'
import { registerToolCard, resolveToolCard } from '@/ext'
import { install as nativeInspector } from '@/features/inspector'
import InspectorFrame from '@/features/inspector/InspectorFrame.vue'
import { toolRowKey } from '@/ui/ToolFrame.vue'
import { install as plugins } from '@/features/plugins'
import { install as tools } from '@/features/tools'
import { install as subsession } from '@/features/subsession'
import DisplayCard from '@/features/plugins/DisplayCard.vue'
import ToolRow from '@/features/transcript/ToolRow.vue'
import { Methods, type DisplayBlock, type Item, type ToolDisplay } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { MoguError } from '@/protocol/errors'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { logText } from '@/lib/format'
import * as uiStore from '@/stores/ui'
import { closeInspector, ui } from '@/stores/ui'
import { flush, snapshot } from './helpers'

beforeAll(() => {
  tools()
  nativeInspector()
  plugins()
  subsession()
})
afterEach(() => {
  closeInspector()
  sessions.tabs = []
  transport.connection.state = 'idle'
  daemon.skew = 0
  ui.showThinking = true
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const plugin = 'example'
function show(id: string, display: ToolDisplay | undefined, summary = false, toolName = 'arbitrary', segmentId?: string) {
  const call = vi.spyOn(transport, 'call')
  transport.connection.state = 'open'
  const item: Item = {
    id, role: 'tool', toolName, toolId: 'call', display, segmentId,
    hasResult: true, toolSummary: summary,
    ...(summary ? {} : { text: '<script>raw output</script>', arguments: { secret: 'original' }, details: { other: 42 } }),
  }
  const snap = markRaw(snapshot('s', 3, [item], { bindingEpoch: 5 }))
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: snap } as Tab]
  sessions.activeId = 't'
  const tab = activeTab.value!
  const card = mount(ToolRow, { props: { item, tab, session: 's', readonly: false, grouped: false } })
  return { card, item, call, tab }
}

function chunk(item: Item, revision: number) {
  const bytes = new TextEncoder().encode(JSON.stringify(item))
  return { revision, data: btoa(String.fromCharCode(...bytes)), done: true, next: bytes.length }
}

function taskDisplay(intro?: string): ToolDisplay {
  const open = { kind: 'subsession' as const, task: 42 }
  return {
    plugin, expanded: true,
    blocks: [{ kind: 'list', rows: [{
      spans: [{ text: 'Review' }], open, blocks: [{ kind: 'text', text: 'Card summary' }],
    }] }],
    detail: intro ? [{ kind: 'section', label: 'All tasks', blocks: [{ kind: 'list', rows: [
      { open: { ...open, task: 1 }, blocks: [{ kind: 'text', text: 'Wrong task' }] },
      {
        open: { ...open, intro: [{ kind: 'text', text: intro }] },
        blocks: [{ kind: 'section', label: 'Report', blocks: [{ kind: 'output', text: 'Outcome: ' + intro }] }],
      },
    ] }] }] : undefined,
  }
}

function inspector() {
  const page = ui.inspector.at(-1)!
  return mount(page.component, { props: page.props })
}

describe('resolved tool displays', () => {
  it('overrides even a named card for tool items only; missing display and approvals keep their own renderer', () => {
    const old = { template: '<b>legacy</b>' }
    const undo = registerToolCard('arbitrary', { card: old })
    const base = { id: 'i', role: 'tool', toolName: 'arbitrary' }
    try {
      expect(resolveToolCard(base)?.card).toBe(old)
      expect(resolveToolCard({ ...base, display: { plugin } })?.card).toBe(DisplayCard)
      expect(resolveToolCard({ ...base, role: 'toolResult', display: { plugin } })?.card).toBe(DisplayCard)
      expect(resolveToolCard({ ...base, role: 'approval', display: { plugin } })?.card).toBe(old)
    } finally { undo() }
  })

  it('renders safe rich blocks and row metadata, respects folds and stops finished timers', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(10000)
    daemon.skew = 1000
    const { card, call } = show('rich', {
      plugin, expanded: true, badge: [{ text: 'badge', tone: 'success' }],
      title: [{ text: 'Title', bold: true }], timer: { startedAt: 7000 },
      blocks: [
        { kind: 'heading', text: 'Head' },
        { kind: 'line', spans: [{ text: 'warn', tone: 'warning', italic: true }] },
        { kind: 'field', label: 'Key', spans: [{ text: 'value', code: true }] },
        { kind: 'text', text: 'plain\x1b[31m\u202e' },
        { kind: 'markdown', text: '**bold** *em* ~~gone~~ `<img>` [a](javascript:x) <script>x</script>' },
        { kind: 'code', text: '<button>unsafe</button>' },
        { kind: 'output', text: 'stdout', omitted: 9 },
        { kind: 'section', collapsed: true, label: 'More', blocks: [
          { kind: 'list', rows: [{
            spans: [{ text: 'row' }], meta: [{ text: 'info', underline: true }],
            blocks: [{ kind: 'text', text: 'nested' }], timer: { startedAt: 1000, finishedAt: 5999 },
          }] },
        ] },
        { kind: 'unknown', text: 'ignore me' } as unknown as DisplayBlock,
      ],
    }, true)
    expect(card.get('[data-display-source]').text()).toBe(plugin)
    expect(card.get('.text-success').text()).toBe('badge')
    expect(card.get('.text-warning.italic').text()).toBe('warn')
    expect(card.get('h3').text()).toBe('Head')
    expect(card.get('code').text()).toBe('value')
    expect(card.text()).toContain('plain')
    expect(card.text()).not.toMatch(/\x1b|\u202e|ignore me/)
    expect(card.find('a,script,img,pre button').exists()).toBe(false)
    expect(card.get('.line-through').text()).toBe('gone')
    expect(card.findAll('.font-bold').map(n => n.text())).toEqual(['Title', 'bold'])
    expect(card.findAll('pre').map(n => n.text())).toEqual(['<button>unsafe</button>', 'stdout'])
    expect(card.text()).toContain('9')
    expect(card.get('details').attributes('open')).toBeUndefined()
    await card.get('summary').trigger('click')
    expect((card.get('details').element as HTMLDetailsElement).open).toBe(true)
    expect(card.get('li').text()).toContain('nested')
    expect(card.get('.underline').text()).toBe('info')
    expect(card.get('[data-testid="tool-head"]').text()).toContain('4s')
    // A thin dim dot joins the dim timer to the title, hidden when the title wraps alone.
    const head = card.get('[data-testid="tool-summary"]').element.parentElement!
    expect(head.textContent).toMatch(/^Titlebadge·4s/)
    const dot = [...head.children].find(n => n.textContent === '·')!
    expect([...dot.classList]).toEqual(expect.arrayContaining(['text-dim', '@max-md:hidden']))
    expect(dot.getAttribute('aria-hidden')).toBe('true')
    expect(dot.nextElementSibling!.classList).toContain('text-dim')
    expect(card.get('li').text()).toContain('5s') // 4999 ms rounds to five seconds
    await vi.advanceTimersByTimeAsync(1000)
    expect(card.get('[data-testid="tool-head"]').text()).toContain('5s')
    expect(card.get('li').text()).toContain('5s')
    await card.get('[data-testid="tool-toggle"]').trigger('click')
    expect(card.find('details').exists()).toBe(false)
    expect(call).not.toHaveBeenCalled()
    card.unmount()
  })

  it('keeps unsafe integers as unquoted numbers in formatted logs, chunked details and copies', async () => {
    const number = '1000000000000000001'
    expect(logText(`{"n":${number},"text":"${number}"}`)).toBe(`{\n  "n": ${number},\n  "text": "${number}"\n}`)
    const copy = vi.spyOn(uiStore, 'copy').mockResolvedValue()
    const { card, item, call } = show('exact', { plugin, title: [{ text: 'Raw' }] }, true)
    const raw = JSON.stringify({ ...item, toolSummary: false, details: { n: 42 } }).replace('"n":42', '"n":-' + number)
    call.mockResolvedValueOnce({ revision: 3, data: btoa(raw), done: true, next: raw.length })
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    await flush(10)
    await pane.get('[data-display-raw]').trigger('click')
    const text = pane.get('pre').text()
    expect(text).toContain('"n": -' + number)
    await pane.findAll('button').at(-1)!.trigger('click')
    expect(copy).toHaveBeenCalledWith(text)
    pane.unmount()
    card.unmount()
  })

  it('confirms a compact running task in chunks before opening its recording', async () => {
    const { card, item, call } = show('compact-task', taskDisplay())
    const full = { ...item, running: true, hasResult: false, display: taskDisplay('Live intro') }
    const reply = chunk(full, 3)
    Object.assign(item, { running: true, hasResult: false, toolId: undefined, deferredBytes: reply.next })
    call.mockResolvedValueOnce(reply).mockResolvedValueOnce({ id: 'child', revision: 1, items: [], ended: true })
    await card.get('[data-subsession-task="42"]').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(call).toHaveBeenNthCalledWith(1, Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 })
    expect(call).toHaveBeenNthCalledWith(2, Methods.SessionWorkerTranscript, expect.objectContaining({ toolId: 'call', task: 42 }))
    pane.unmount()
    card.unmount()
  })

  it('writes timers compactly and adds no header dot without a title', () => {
    const { card } = show('compact', { plugin, timer: { startedAt: 1000, finishedAt: 776000 } }, true)
    const head = card.get('[data-display-source]').element.parentElement!
    expect(head.querySelector('.tabular-nums')!.textContent).toBe('12m55s')
    expect(head.textContent).not.toContain('·')
    card.unmount()
  })

  it('keeps the original arguments, output and details one click away, even without a card body', async () => {
    const { card } = show('raw', { plugin, detail: [{ kind: 'line', text: 'curated' }] })
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    expect(pane.text()).toContain('curated')
    expect(pane.text()).not.toContain('original')
    await pane.get('[data-display-raw]').trigger('click')
    expect(JSON.parse(pane.get('pre').text())).toEqual({
      arguments: { secret: 'original' }, text: '<script>raw output</script>', details: { other: 42 },
    })
    expect(pane.find('script').exists()).toBe(false)
    await pane.get('[data-display-raw]').trigger('click')
    expect(pane.text()).toContain('curated')
    pane.unmount()
    card.unmount()
  })

  it.each(['bash', 'ask_question'])('switches the first open %s inspector when only the full item has a display', async (name) => {
    const { card, item, call } = show('lazy-' + name, undefined, true, name)
    const full = { ...item, toolSummary: false, text: 'original output', display: {
      plugin, detail: [{ kind: 'text', text: 'detail only' }],
    } }
    const bytes = new TextEncoder().encode(JSON.stringify(full))
    call.mockResolvedValueOnce({ revision: 3, data: btoa(String.fromCharCode(...bytes)), done: true, next: bytes.length })
    expect(call).not.toHaveBeenCalled()
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(call).toHaveBeenCalledTimes(1)
    expect(pane.text()).toContain('detail only')
    await pane.get('[data-display-raw]').trigger('click')
    expect(pane.get('pre').text()).toContain('original output')
    pane.unmount()
    card.unmount()
  })

  it.each(['bash', 'ask_question', 'worker'])('returns an open display to the native %s view when a reload removes it', async (name) => {
    const { card, item, tab } = show('reload-' + name, { plugin, detail: [{ kind: 'text', text: 'custom view' }] }, false, name)
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    expect(pane.text()).toContain('custom view')
    const updated = {
      ...item, display: undefined, arguments: { question: 'native question' }, text: 'native output',
      details: name === 'worker' ? { kind: 'worker-ui', tasks: [{ title: 'native task', status: 'completed' }] } : undefined,
    }
    tab.snapshot = markRaw(snapshot('s', 4, [updated], { bindingEpoch: 5 }))
    await flush()
    expect(pane.text()).not.toContain('custom view')
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('native output')
    await pane.findAll('button').find(b => b.text() === 'Arguments')!.trigger('click')
    expect(pane.text()).toContain('native question')
    if (name === 'worker') {
      await pane.findAll('button').find(b => b.text() === 'Details')!.trigger('click')
      expect(pane.text()).toContain('native task') // unmodified details, not an inferred display
      expect(pane.find('[data-subsession-task]').exists()).toBe(false)
    }
    pane.unmount()
    card.unmount()
  })

  // These interactions replace tool-specific pages originally ported from
  // pi-goui internal/extensions/toolrender (including detail) and
  // internal/extensions/hostui/{worker_input,worker_report}.go
  // (MIT, Copyright (c) 2026 cavaldos).
  it('pins open grouped cards and pushes read-only nested rows without starting a recording', async () => {
    const call = vi.spyOn(transport, 'call')
    const pin = vi.fn()
    const item: Item = { id: 'many', role: 'tool', toolId: 'in-recording', toolName: 'review', hasResult: true, display: {
      plugin, title: [{ text: 'Parts' }], badge: [{ text: 'complete' }], blocks: [{
        kind: 'list', rows: [7, 9, 11, 23, 30, 55].map(task => ({
          spans: [{ text: 'Part ' + task }],
          meta: [{ text: 'returned' }],
          blocks: [{ kind: 'text', text: 'Report ' + task }],
          open: { kind: 'subsession', task, intro: [{ kind: 'text', text: 'About part ' + task }] },
        })),
      }],
    } }
    const card = mount(DisplayCard, {
      props: { item, readonly: true, tab: null, session: '' },
      global: { provide: { [toolRowKey]: { grouped: true, meta: '≈1.8k', pin } } },
    })
    expect(card.get('[data-testid="tool-head"]').text()).toContain('≈1.8k')
    expect(card.text()).toContain('complete')
    expect(card.find('li').exists()).toBe(false)
    const toggle = card.get('[data-testid="tool-toggle"]')
    await toggle.trigger('click')
    const rows = card.findAll('[data-subsession-task]')
    expect(rows.map(r => r.attributes('data-subsession-task'))).toEqual(['7', '9', '11', '23', '30', '55'])
    expect(rows[2].text()).toContain('returned')
    expect(card.text()).toContain('Report 11')
    await card.get('[data-testid="tool-view"]').trigger('click')
    const frame = mount(InspectorFrame)
    await frame.get('[data-subsession-task="11"]').trigger('click')
    expect(frame.attributes('data-depth')).toBe('2')
    expect(frame.get('[data-testid="subsession-reason"]').text()).toContain('Nested recordings')
    expect(frame.get('[data-testid="subsession-intro"]').text()).toContain('About part 11')
    expect(call).not.toHaveBeenCalled()
    await frame.get('[data-testid="inspector-back"]').trigger('click')
    expect(frame.attributes('data-depth')).toBe('1')
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(false)
    expect(frame.get('[data-testid="tool-detail"]').text()).toContain('Report 11')
    await toggle.trigger('click')
    expect(pin.mock.calls).toEqual([[true], [false]])
    frame.unmount()
    card.unmount()
  })

  it('keeps an openable leaf task on one card line with the full title on hover, and wraps it in details', async () => {
    const long = 'Port the worker cards to the declarative display and keep every long title readable '.repeat(3).trim()
    const open = (task: number) => ({ kind: 'subsession' as const, task, intro: [{ kind: 'text' as const, text: 'About ' + task }] })
    const meta = [{ text: '✓ ', tone: 'success' as const }, { text: 'completed', tone: 'success' as const }, { text: '  normal' }]
    const item: Item = { id: 'lines', role: 'tool', toolId: 'leaf', toolName: 'worker', hasResult: true, display: {
      plugin, expanded: true, title: [{ text: '1/2 tasks' }], blocks: [{ kind: 'list', rows: [
        { spans: [{ text: long }], meta, timer: { startedAt: 1000, finishedAt: 5000 }, open: open(3) },
        { spans: [{ text: 'With preview' }], meta: [{ text: 'running' }], open: open(4), blocks: [{ kind: 'text', text: 'Preview' }] },
        { spans: [{ text: 'Plain row' }], meta: [{ text: 'info' }] },
      ] }],
      detail: [{ kind: 'list', rows: [{ spans: [{ text: long }], meta, open: open(3), blocks: [{ kind: 'text', text: 'Full report' }] }] }],
    } }
    const card = mount(DisplayCard, { props: { item, readonly: true, tab: null, session: '' } })
    const lines = card.findAll('[data-display-row="line"]')
    expect(lines).toHaveLength(1)
    const line = lines[0]
    expect(line.element.tagName).toBe('BUTTON')
    expect(line.attributes('data-subsession-task')).toBe('3')
    const title = line.get('[data-display-title]')
    const status = line.get('[data-display-meta]')
    // Without a marker or hint the row keeps its old shape.
    expect(line.find('[data-display-marker]').exists()).toBe(false)
    expect(line.find('[data-display-hint]').exists()).toBe(false)
    expect(line.text()).not.toMatch(/·/)
    expect(title.attributes('title')).toBe(long)
    expect(title.classes()).toContain('truncate')
    expect(title.text()).toBe(long)
    expect(status.text()).toBe('✓ completed  normal')
    expect(status.classes()).toContain('truncate')
    expect(status.findAll('.text-success').map(n => n.text())).toEqual(['✓', 'completed'])
    expect(line.text()).toContain('4s')
    expect(line.get('.sr-only').text()).toBe('Open sub-session')
    expect(line.find('.whitespace-pre-wrap').exists()).toBe(false)
    // Rows with a visible preview and rows that cannot open keep their layout.
    const preview = card.get('[data-subsession-task="4"]')
    expect(preview.attributes('data-display-row')).toBeUndefined()
    expect(preview.classes()).toContain('flex-wrap')
    expect(card.text()).toContain('Preview')
    expect(card.findAll('li')[2].find('button').exists()).toBe(false)
    // The whole row opens the task.
    await card.findAll('li')[0].trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const task = inspector()
    expect(task.text()).toContain('About 3')
    task.unmount()
    closeInspector()
    // The details pane keeps the multi-line layout.
    await card.get('[data-testid="tool-view"]').trigger('click')
    const frame = mount(InspectorFrame)
    const detail = frame.get('[data-testid="tool-detail"]')
    expect(detail.find('[data-display-row]').exists()).toBe(false)
    expect(detail.get('[data-subsession-task="3"] .whitespace-pre-wrap').text()).toBe(long)
    expect(detail.text()).toContain('Full report')
    frame.unmount()
    card.unmount()
  })

  it('puts a marker first, a hint a gap after the title and a dim dot before the timer, with the status only read out', async () => {
    const open = (task: number) => ({ kind: 'subsession' as const, task, intro: [{ kind: 'text' as const, text: 'About ' + task }] })
    const marker = [{ text: '✓', tone: 'success' as const }]
    const meta = [{ text: 'normal · 12 turns · 2.4k ctx' }]
    const hinted = { marker, markerLabel: 'completed', spans: [{ text: 'Task title' }], hint: [{ text: 'bash command=ls…' }],
      meta, timer: { startedAt: 1000, finishedAt: 18000 }, open: open(1) }
    const item: Item = { id: 'marked', role: 'tool', toolId: 'marked', toolName: 'tasks', hasResult: true, display: {
      plugin, expanded: true, title: [{ text: 'tasks' }], blocks: [{ kind: 'list', rows: [
        hinted,
        { marker, markerLabel: 'completed', spans: [{ text: 'Quiet task' }], hint: [{ text: '  ' }], meta: [{ text: 'fast · 1 turns · 800 ctx' }],
          timer: { startedAt: 0, finishedAt: 2000 }, open: open(2) },
        { marker: [{ text: '●', tone: 'accent' as const }], markerLabel: 'running', spans: [{ text: 'No timer' }], hint: [{ text: 'edit cards.go' }], open: open(3) },
        { ...hinted, open: open(4), blocks: [{ kind: 'text', text: 'Preview' }] },
      ] }],
    } } as Item
    const card = mount(DisplayCard, { props: { item, readonly: true, tab: null, session: '' } })
    const lines = card.findAll('[data-display-row="line"]')
    expect(lines).toHaveLength(3)
    const [first, quiet, live] = lines
    // Order: marker, title, hint, meta, dot, timer, opener.
    const parts = first.findAll('[data-display-marker], [data-display-title], [data-display-hint], [data-display-meta]')
    const kinds = ['marker', 'title', 'hint', 'meta']
    expect(parts.map(p => kinds.find(k => p.attributes('data-display-' + k) !== undefined))).toEqual(kinds)
    expect(first.text()).toBe('✓Task titlebash command=ls…normal · 12 turns · 2.4k ctx·17sOpen sub-session')
    expect(first.element.lastElementChild!.previousElementSibling!.tagName.toLowerCase()).toBe('svg')
    // The status is a label of the marker, never visible text.
    const mark = first.get('[data-display-marker]')
    expect(mark.attributes()).toMatchObject({ role: 'img', title: 'completed', 'aria-label': 'completed' })
    expect(mark.text()).toBe('✓')
    expect(mark.find('.text-success').exists()).toBe(true)
    expect(first.text()).not.toContain('completed')
    // The title keeps its hover text; the hint truncates before it and sits on the same line.
    const title = first.get('[data-display-title]')
    expect(title.attributes('title')).toBe('Task title')
    expect(title.classes()).toContain('truncate')
    const hint = first.get('[data-display-hint]')
    expect(hint.classes()).toEqual(expect.arrayContaining(['truncate', 'shrink-[1000]', 'text-muted']))
    expect(hint.element.parentElement).toBe(title.element.parentElement)
    const spacing = [...hint.element.parentElement!.classList]
    expect(spacing.filter(c => c.startsWith('gap-'))).toEqual(['gap-x-[1ch]'])
    expect(spacing).toContain('@md:mr-[calc(3ch-0.5rem)]')
    expect(hint.classes()).toContain('@max-md:hidden')
    expect(hint.classes().some(c => c.startsWith('ml-'))).toBe(false)
    // Only a gap separates the title from the hint; the meta, dot and timer are dim.
    expect(hint.find('[aria-hidden="true"]').exists()).toBe(false)
    const dots = first.findAll('span[aria-hidden="true"]')
    expect(dots.map(d => d.text())).toEqual(['·'])
    expect(first.get('[data-display-meta]').text()).toBe('normal · 12 turns · 2.4k ctx')
    for (const part of [first.get('[data-display-meta]'), dots[0], first.get('.tabular-nums')])
      expect(part.classes()).toContain('text-dim')
    // A blank hint adds nothing; a missing timer needs no dot.
    expect(quiet.find('[data-display-hint]').exists()).toBe(false)
    expect(quiet.text()).toBe('✓Quiet taskfast · 1 turns · 800 ctx·2sOpen sub-session')
    expect(live.text()).toBe('●No timeredit cards.goOpen sub-session')
    expect(live.find('span[aria-hidden="true"]').exists()).toBe(false)
    expect(live.get('[data-display-marker]').attributes('aria-label')).toBe('running')
    // Rows outside the compact line get the same fields.
    const wide = card.get('[data-subsession-task="4"]')
    expect(wide.attributes('data-display-row')).toBeUndefined()
    expect(wide.text()).toBe('✓Task titlebash command=ls…normal · 12 turns · 2.4k ctx·17s')
    expect(wide.get('[data-display-marker]').attributes('aria-label')).toBe('completed')
    // The whole row still opens the task.
    await card.findAll('li')[0].trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const task = inspector()
    expect(task.text()).toContain('About 1')
    task.unmount()
    closeInspector()
    card.unmount()
  })

  it('shows the themed spinner only for an exact [loading] marker, in a fixed box that keeps the title still', async () => {
    const open = (task: number) => ({ kind: 'subsession' as const, task, intro: [{ kind: 'text' as const, text: 'About ' + task }] })
    const loading = [{ text: '[load', tone: 'accent' as const }, { text: 'ing]' }]
    const row = (task: number, extra: object) => ({ markerLabel: 'running', spans: [{ text: 'Task ' + task }], open: open(task), ...extra })
    const display = (rows: object[]) => ({ plugin, expanded: true, title: [{ text: 'tasks' }], blocks: [{ kind: 'list', rows }] }) as ToolDisplay
    const rows = [
      row(1, { marker: loading, hint: [{ text: 'edit cards.go' }], meta: [{ text: 'normal' }] }),
      // Not exact: other text renders as is, and the title, hint and meta never trigger it.
      row(2, { marker: [{ text: '[loading] ' }] }),
      row(3, { marker: [{ text: '○', tone: 'warning' }], spans: [{ text: '[loading]' }], hint: [{ text: '[loading]' }], meta: [{ text: '[loading]' }] }),
      // Without a marker a row renders as before.
      row(4, { marker: undefined, markerLabel: undefined, spans: [{ text: '[loading]' }] }),
      // A wrapping row shares the marker.
      row(5, { marker: loading, blocks: [{ kind: 'text', text: 'Preview' }] }),
    ]
    const item = { id: 'live', role: 'tool', toolId: 'live', toolName: 'tasks', display: display(rows) } as Item
    const card = mount(DisplayCard, { props: { item, readonly: true, tab: null, session: '' } })
    const marker = (task: number) => card.find(`[data-subsession-task="${task}"] [data-display-marker]`)
    for (const task of [1, 5]) {
      const mark = marker(task)
      expect(mark.attributes()).toMatchObject({ role: 'img', title: 'running', 'aria-label': 'running', 'data-display-loading': 'true' })
      expect(mark.text()).toBe('')
      const spin = mark.get('svg')
      expect(spin.classes()).toEqual(expect.arrayContaining(['animate-spin', 'text-accent']))
      expect(spin.attributes('aria-hidden')).toBe('true')
    }
    expect(card.get('[data-subsession-task="1"]').attributes('data-display-row')).toBe('line')
    expect(card.get('[data-subsession-task="5"]').attributes('data-display-row')).toBeUndefined()
    expect(card.get('[data-subsession-task="1"]').text()).toBe('Task 1edit cards.gonormalOpen sub-session')
    expect(marker(2).text()).toBe('[loading]')
    expect(marker(3).text()).toBe('○')
    expect(marker(3).find('.text-warning').exists()).toBe(true)
    expect(card.get('[data-subsession-task="3"]').text()).toContain('[loading][loading][loading]')
    for (const task of [2, 3]) {
      expect(marker(task).find('svg').exists()).toBe(false)
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
    }
    expect(marker(4).exists()).toBe(false)
    expect(card.get('[data-subsession-task="4"]').text()).toBe('[loading]Open sub-session')
    // Every marker reserves the same column as the tool status, so a finished glyph keeps the title in place.
    for (const task of [1, 2, 3, 5]) expect(marker(task).classes()).toEqual(expect.arrayContaining(['inline-flex', 'min-w-4', 'justify-center', 'shrink-0']))
    // Finishing swaps the spinner for the glyph in the same box; nothing keeps turning.
    const done = rows.map(r => ({ ...r, marker: [{ text: '✓', tone: 'success' }], markerLabel: 'completed' }))
    await card.setProps({ item: { ...item, hasResult: true, display: display(done) } })
    for (const task of [1, 5]) {
      expect(marker(task).text()).toBe('✓')
      expect(marker(task).attributes('aria-label')).toBe('completed')
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
      expect(marker(task).classes()).toContain('min-w-4')
    }
    expect(card.find('[data-display-marker] svg').exists()).toBe(false)
    expect(card.find('.animate-spin').exists()).toBe(false)
    card.unmount()
  })

  it('opens the innermost task from its body once, leaving disclosure controls alone and nested reads local', async () => {
    const call = vi.spyOn(transport, 'call')
    const display = taskDisplay('Nested introduction')
    display.blocks![0].rows![0].blocks!.push({
      kind: 'section', label: 'More', collapsed: true, blocks: [{
        kind: 'list', rows: [{
          open: { kind: 'subsession', task: 9, intro: [{ kind: 'text', text: 'Inner introduction' }] },
          blocks: [{ kind: 'text', text: 'Inner summary' }],
        }],
      }],
    })
    const item = { id: 'nested', role: 'tool', toolId: 'inside', display }
    const card = mount(DisplayCard, { props: { item, tab: null, session: '', readonly: true } })
    await card.get('summary').trigger('click')
    expect(ui.inspector).toHaveLength(0)
    expect((card.get('details').element as HTMLDetailsElement).open).toBe(true)
    await card.get('li li p').trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const inner = inspector()
    expect(inner.text()).toContain('Inner introduction')
    inner.unmount()
    closeInspector()
    await card.get('li p').trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const outer = inspector()
    expect(outer.text()).toContain('Nested recordings')
    expect(outer.get('pre').text()).toBe('Outcome: Nested introduction')
    expect(outer.text()).not.toMatch(/Wrong task|Card summary/)
    expect(call).not.toHaveBeenCalled()
    outer.unmount()
    card.unmount()
  })

  it('demand-loads a sealed task from its original history index without a recording read', async () => {
    const { card, item, call, tab } = show('sealed', taskDisplay(), true, 'example', 'archive')
    tab.snapshot = markRaw({ ...tab.snapshot!, itemBase: 8, items: [{ id: 'other', role: 'user' }, item] })
    call.mockResolvedValueOnce(chunk({ ...item, toolSummary: false, display: taskDisplay('Archived') }, 3))
    expect(call).not.toHaveBeenCalled()
    await card.get('li p').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(call.mock.calls).toEqual([[Methods.SessionItemChunk, { session: 's', revision: 3, index: 9, offset: 0 }]])
    expect(pane.get('[data-testid="subsession-reason"]').text()).toContain('session must be running')
    expect(pane.get('[data-testid="subsession-intro"] p').text()).toBe('Archived')
    expect(pane.get('pre').text()).toBe('Outcome: Archived')
    expect(pane.text()).not.toMatch(/Wrong task|Card summary/)
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item, segmentId: 'replacement' }], { bindingEpoch: 5 }))
    await flush()
    expect(pane.text()).not.toContain('Archived')
    expect(call).toHaveBeenCalledTimes(1)
    pane.unmount()
    card.unmount()
  })

  it('rejects another segment’s detail and never follows a tab reusing the handle', async () => {
    const { card, item, call, tab } = show('sealed-stale', taskDisplay(), true, 'example', 'archive')
    call.mockResolvedValueOnce(chunk({ ...item, segmentId: 'other', toolSummary: false, display: taskDisplay('Stale') }, 3))
    await card.get('li button').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(pane.get('[data-testid="tool-load"]').text()).toContain('Retry')
    expect(pane.text()).not.toContain('Stale')
    pane.unmount()

    // Replace the source between the click and mount of a new inspector.
    await card.get('li button').trigger('click')
    sessions.tabs = [{ ...tab, id: 'other' }]
    sessions.activeId = 'other'
    const detached = inspector()
    await flush()
    expect(detached.find('[data-testid="tool-load"]').exists()).toBe(false)
    expect(call.mock.calls).toEqual([[Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 }]])
    detached.unmount()
    card.unmount()
  })

  it('streams a flat execution log, preserves expanded entries and follows only at the bottom', async () => {
    vi.useFakeTimers()
    const { card, call } = show('stream', { ...taskDisplay('Task text'), genericDetail: true })
    const args = { path: 'src/a', body: 'a'.repeat(600) + 'TAIL' }
    const entries: Item[] = [
      { id: 'task', role: 'user', text: 'Task text' },
      { id: 'think', role: 'thinking', text: 'first thought' },
      { id: 'step', role: 'assistant', thinking: 'next thought', text: 'Starting' },
      { id: 'run', role: 'tool', toolName: '\x1b[31mcheck\u202e', arguments: args, running: true, text: '{"partial":' },
    ]
    const done = { ...entries[3], running: false, hasResult: true, error: true,
      arguments: { ...args }, text: '{"error":"<img>"}', details: { lines: [1, 2, 3, 4, 5, 6] } }
    const next = [...entries.slice(0, 3).map(i => ({ ...i })), done]
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: entries, busy: true, ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 2, items: next, busy: true, ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 3, items: [...next, { id: 'end', role: 'assistant', text: 'Finished' }], ended: true, status: 'completed' })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    const scroll = pane.element as HTMLElement
    Object.defineProperties(scroll, { scrollHeight: { value: 600 }, clientHeight: { value: 100 } })
    await flush()
    expect(scroll.scrollTop).toBeGreaterThanOrEqual(500)
    expect(pane.attributes('data-live')).toBe('true')
    expect(pane.findAll('[data-role]').map(el => el.attributes('data-role'))).toEqual(['user', 'thinking', 'assistant', 'tool'])
    expect(pane.text().match(/Task text/g)).toHaveLength(1)
    expect(pane.text()).toMatch(/first thought.*next thought.*Starting.*check.*Running/s)
    expect(pane.text()).not.toMatch(/TAIL|\x1b|\u202e|Review|Outcome/)
    expect(pane.find('summary,[data-testid="subsession-status"],[data-testid="transcript"]').exists()).toBe(false)
    const tool = pane.get('[data-testid="subsession-tool"]')
    expect(tool.attributes('data-status')).toBe('running')
    expect(tool.get('[data-log-value="output"] pre').text()).toBe('{"partial":')
    const toggle = tool.get('[data-log-value="arguments"] button')
    await toggle.trigger('click')
    expect(tool.text()).toContain('TAIL')
    ui.showThinking = false
    await flush()
    expect(pane.text()).not.toContain('thought')
    ui.showThinking = true
    scroll.scrollTop = 30
    await pane.trigger('scroll')
    await vi.advanceTimersByTimeAsync(500)
    expect(scroll.scrollTop).toBe(30)
    expect(pane.get('[data-log-value="arguments"] button').element).toBe(toggle.element)
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(tool.attributes('data-status')).toBe('error')
    expect(tool.get('[data-log-value="output"] pre').text()).toBe('{\n  "error": "<img>"\n}')
    expect(tool.find('img').exists()).toBe(false)
    await tool.get('[data-log-value="details"] button').trigger('click')
    expect(tool.get('[data-log-value="details"] pre').text()).toBe(JSON.stringify(done.details, null, 2))
    scroll.scrollTop = 500
    await pane.trigger('scroll')
    await vi.advanceTimersByTimeAsync(1500)
    expect(call).toHaveBeenCalledTimes(3)
    expect(pane.attributes('data-ended')).toBe('true')
    expect(pane.attributes('data-live')).toBe('false')
    expect(pane.text()).toMatch(/first thought.*next thought.*TAIL.*Finished/s)
    expect(pane.text()).not.toMatch(/completed|Running|read-only/i)
    expect(scroll.scrollTop).toBeGreaterThanOrEqual(500)
    pane.unmount()
    card.unmount()
  })

  it('stops a pending tool on a terminal recording even if the item itself did not change', async () => {
    vi.useFakeTimers()
    const { card, call } = show('stopped', taskDisplay('Goal'))
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: [
      { id: 'unfinished', role: 'tool', toolName: 'scan', running: true, arguments: '["a","b"]' },
    ], ended: false }).mockResolvedValueOnce({ id: 'log', revision: 1, unchanged: true, ended: true })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const tool = pane.get('[data-testid="subsession-tool"][data-tool="scan"]')
    expect(tool.attributes('data-status')).toBe('running')
    expect(tool.get('pre').text()).toBe('[\n  "a",\n  "b"\n]')
    await vi.advanceTimersByTimeAsync(1500)
    expect(tool.attributes('data-status')).toBe('interrupted')
    expect(call).toHaveBeenCalledTimes(2)
    pane.unmount()
    card.unmount()
  })

  it('shows the declared objective and formatted report when the recording is empty', async () => {
    const display = taskDisplay('Declared objective')
    display.genericDetail = true
    const blocks = display.detail![0].blocks![0].rows![1].blocks!
    blocks.push({ kind: 'field', label: 'Activity', spans: [{ text: '{"step":"check"}' }] })
    const { card, call } = show('empty', display)
    call.mockResolvedValueOnce({ id: 'empty', revision: 1, ended: true, items: [] })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    expect(pane.text()).toContain('Declared objective')
    expect(pane.text()).toContain('Outcome: Declared objective')
    expect(pane.text()).toContain('Activity{\n  "step": "check"\n}')
    expect(pane.find('details[data-testid="subsession-intro"]').exists()).toBe(false)
    pane.unmount()
    card.unmount()
  })

  it.each([false, true])('renders the original first message read-only and stops polling at the end (incomplete: %s)', async incomplete => {
    vi.useFakeTimers()
    const { card, call, item, tab } = show('terminal-' + incomplete, taskDisplay('Declared intro'))
    const first = '{"mode":"executor","objective":"Original message"}'
    call.mockResolvedValueOnce({
      id: 'child', revision: 2, items: [{ id: 'prompt', role: 'user', text: first }],
      model: 'demo/model', ended: true, status: 'stopped', omitted: 2,
      incomplete, ...(incomplete && { reason: 'missing', error: 'read failed <script>' }),
    })
    await card.get('[data-subsession-task="42"]').trigger('click')
    const pane = inspector()
    await vi.advanceTimersByTimeAsync(2000)
    expect(call).toHaveBeenCalledTimes(1)
    const formatted = JSON.stringify(JSON.parse(first), null, 2)
    expect(pane.get('[data-recording]').text()).toBe(formatted)
    expect(pane.get('[data-testid="subsession-omitted"]').text()).toContain('2 earlier items')
    expect(pane.find('[data-testid="subsession-status"]').exists()).toBe(false)
    expect(pane.text()).not.toMatch(/read-only|demo\/model/i)
    expect(pane.attributes('data-ended')).toBe('true')
    expect(pane.text()).toContain('stopped')
    expect(pane.text()).not.toContain('Live')
    expect(pane.find('[data-testid="subsession-intro"]').exists()).toBe(incomplete)
    if (incomplete) expect(pane.get('[data-testid="subsession-intro"] pre').text()).toBe('Outcome: Declared intro')
    else expect(pane.text()).not.toContain('Declared intro')

    // The final tool result may arrive after the recording has stopped.
    call.mockResolvedValueOnce(chunk({ ...item, display: taskDisplay('Final intro') }, 4))
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item, toolSummary: true, display: taskDisplay() }], { bindingEpoch: 5 }))
    await flush(15)
    expect(call).toHaveBeenLastCalledWith(Methods.SessionItemChunk, { session: 's', revision: 4, index: 0, offset: 0 })
    expect(call).toHaveBeenCalledTimes(2)
    expect(pane.get('[data-recording]').text()).toBe(formatted)
    expect(pane.text()).not.toMatch(/Declared intro|Wrong task|Card summary/)
    expect(pane.find('[data-testid="subsession-intro"]').exists()).toBe(incomplete)
    if (incomplete) expect(pane.get('[data-testid="subsession-intro"] pre').text()).toBe('Outcome: Final intro')
    else expect(pane.text()).not.toContain('Final intro')
    expect(pane.find('[data-testid="subsession-incomplete"]').exists()).toBe(incomplete)
    if (incomplete) {
      expect(pane.text()).toContain('recording file is missing')
      expect(pane.text()).toContain('read failed <script>')
      expect(pane.find('script').exists()).toBe(false)
    }
    pane.unmount()
    card.unmount()
  })

  it('loads the full detail only on demand and keeps the intro and parent page on a failed child read', async () => {
    const { card, item, call } = show('detail', { plugin, title: [{ text: 'Short' }] }, true)
    const full = { ...item, toolSummary: false, text: 'full output', display: {
      plugin, detail: [{ kind: 'section', label: 'Details', blocks: [
        { kind: 'list', rows: [{ spans: [{ text: 'Child' }], open: {
          kind: 'subsession', task: 0, intro: [{ kind: 'text', text: 'Explanation' }],
        }, blocks: [{ kind: 'output', text: 'Child report' }] }] },
      ] }],
    } }
    const bytes = new TextEncoder().encode(JSON.stringify(full))
    call.mockResolvedValueOnce({ revision: 3, data: btoa(String.fromCharCode(...bytes)), done: true, next: bytes.length })
      .mockRejectedValueOnce(new MoguError('unavailable', 'unsupported', { reason: 'unsupported' }))
    expect(call).not.toHaveBeenCalled()
    await card.get('[data-testid="tool-view"]').trigger('click')
    const detail = inspector()
    await flush(15)
    expect(call).toHaveBeenCalledTimes(1)
    expect((detail.get('details').element as HTMLDetailsElement).open).toBe(true)
    await detail.get('li button').trigger('click')
    expect(ui.inspector).toHaveLength(2)
    const child = inspector()
    await flush()
    expect(call).toHaveBeenLastCalledWith(Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 5, toolId: 'call', task: 0, revision: 0 })
    expect(child.text()).toContain('Explanation')
    expect(child.get('pre').text()).toBe('Child report')
    expect(child.get('[data-testid="subsession-reason"]').text()).toContain('not supported')
    await detail.get('[data-display-raw]').trigger('click')
    expect(detail.get('pre').text()).toContain('full output')
    child.unmount()
    detail.unmount()
    card.unmount()
  })

  it('loads intro on explicit open, polls by task then pinned id, and retires when the display disappears', async () => {
    vi.useFakeTimers()
    const row = { spans: [{ text: 'Read child' }], open: { kind: 'subsession' as const, task: 7 } }
    const display: ToolDisplay = { plugin, expanded: true, blocks: [{ kind: 'list', rows: [row] }] }
    const { card, item, call, tab } = show('child', display, true)
    expect(call).not.toHaveBeenCalled()
    const full = (title: string): Item => ({ ...item, toolSummary: false, display: { ...display, detail: [
      { kind: 'list', rows: [{ ...row, open: { ...row.open, intro: [{ kind: 'markdown', text: '**' + title + '**' }] } }] },
    ] } })
    call.mockResolvedValueOnce(chunk(full('Intro'), 3))
      .mockResolvedValueOnce({ id: 'child-id', revision: 4, items: [{ id: 'msg', role: 'assistant', text: 'hello' }], busy: true, ended: false })
      .mockResolvedValueOnce(chunk(full('Updated intro'), 4))
      .mockResolvedValueOnce({ id: 'child-id', revision: 4, unchanged: true, busy: true, ended: false })
    await card.get('li button').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(call).toHaveBeenNthCalledWith(1, Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 })
    expect(call).toHaveBeenNthCalledWith(2, Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 5, toolId: 'call', task: 7, revision: 0 })
    expect(pane.get('.font-bold').text()).toBe('Intro')
    expect(pane.get('[data-recording]').text()).toBe('hello')
    const log = pane.get('[data-recording]').element
    expect(pane.find('summary').exists()).toBe(false)
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item }], { bindingEpoch: 5 }))
    await vi.advanceTimersByTimeAsync(500)
    expect(pane.get('[data-recording]').element).toBe(log)
    expect(pane.get('[data-testid="subsession-intro"] .font-bold').text()).toBe('Updated intro')
    expect(call).toHaveBeenNthCalledWith(3, Methods.SessionItemChunk, { session: 's', revision: 4, index: 0, offset: 0 })
    expect(call).toHaveBeenNthCalledWith(4, Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 5, id: 'child-id', revision: 4 })
    tab.snapshot = markRaw(snapshot('s', 5, [{ ...item, display: undefined }], { bindingEpoch: 5 }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(call).toHaveBeenCalledTimes(4)
    expect(pane.find('[data-testid="subsession-incomplete"]').exists()).toBe(true)
    expect(pane.find('[data-testid="subsession-intro"]').exists()).toBe(false)
    pane.unmount()
    card.unmount()
  })
})
