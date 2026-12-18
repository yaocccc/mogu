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
import { Methods, WorkerTranscriptReasons, type DisplayBlock, type Item, type ToolDisplay } from '@/protocol/types'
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

function taskDisplay(intro?: string, collapseTools?: boolean, header?: DisplayBlock[]): ToolDisplay {
  const open = { kind: 'subsession' as const, task: 42, collapseTools }
  return {
    plugin, expanded: true,
    blocks: [{ kind: 'list', rows: [{
      spans: [{ text: 'Review' }], open, blocks: [{ kind: 'text', text: 'Card summary' }],
    }] }],
    detail: intro ? [{ kind: 'section', label: 'All tasks', blocks: [{ kind: 'list', rows: [
      { open: { ...open, task: 1, header: [{ kind: 'text', text: 'Wrong task header' }] }, blocks: [{ kind: 'text', text: 'Wrong task' }] },
      {
        open: { ...open, header, intro: [{ kind: 'text', text: intro }] },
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
            spans: [{ text: 'row' }], marker: [{ text: '○', tone: 'warning' }],
            meta: [{ text: '✓ ', tone: 'success' }, { text: 'completed', tone: 'success' }, { text: ' info', underline: true }],
            blocks: [{ kind: 'text', text: 'nested' }], timer: { startedAt: 1000, finishedAt: 5999 },
          }] },
        ] },
        { kind: 'unknown', text: 'ignore me' } as unknown as DisplayBlock,
      ],
    }, true)
    expect(card.get('[data-display-source]').text()).toBe(plugin)
    // Check span styling through the card, including the header and the nested row.
    expect(card.get('[data-testid="tool-head"] .text-success').text()).toBe('badge')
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
    expect(card.get('[data-display-marker] .text-warning').text()).toBe('○')
    const meta = card.get('[data-display-meta]')
    expect(meta.findAll('.text-success').map(n => n.text())).toEqual(['✓', 'completed'])
    expect(meta.get('.underline').text()).toBe('info')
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
    expect(title.text()).toBe(long)
    expect(status.text()).toBe('✓ completed  normal')
    expect(status.classes()).toContain('truncate')
    expect(status.attributes('title')).toBe('✓ completed  normal')
    expect(line.text()).toContain('4s')
    expect(line.get('.sr-only').text()).toBe('Open sub-session')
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

  it('puts a marker first, the hint after the title and a dim dot before the timer, with the status only read out', async () => {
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
    expect(mark.get('.text-success').text()).toBe('✓')
    expect(first.text()).not.toContain('completed')
    // Both labels keep their full hover text. tools.spec.mjs measures the gaps and narrow layout.
    const title = first.get('[data-display-title]')
    expect(title.attributes('title')).toBe('Task title')
    const hint = first.get('[data-display-hint]')
    expect(hint.attributes('title')).toBe('bash command=ls…')
    expect(hint.classes()).toEqual(expect.arrayContaining(['truncate', 'shrink-[1000]', 'text-muted']))
    expect(hint.element.parentElement).toBe(title.element.parentElement)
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

  it('shows the themed spinner only for an exact [loading] marker and replaces it on completion', async () => {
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
    expect(card.get('[data-subsession-task="3"]').text()).toContain('[loading][loading][loading]')
    for (const task of [2, 3]) {
      expect(marker(task).find('svg').exists()).toBe(false)
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
    }
    expect(marker(4).exists()).toBe(false)
    expect(card.get('[data-subsession-task="4"]').text()).toBe('[loading]Open sub-session')
    // tools.spec.mjs measures the compact marker column, but not wrapping preview rows.
    expect(marker(5).classes()).toEqual(expect.arrayContaining(['inline-flex', 'min-w-4', 'justify-center', 'shrink-0']))
    // Finishing swaps the spinner for the glyph; nothing keeps turning.
    const done = rows.map(r => ({ ...r, marker: [{ text: '✓', tone: 'success' }], markerLabel: 'completed' }))
    await card.setProps({ item: { ...item, hasResult: true, display: display(done) } })
    for (const task of [1, 5]) {
      expect(marker(task).text()).toBe('✓')
      expect(marker(task).attributes('aria-label')).toBe('completed')
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
    }
    expect(marker(5).classes()).toContain('min-w-4')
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

  it('keeps header and intro folds separate without a recording', async () => {
    const list = (text: string): DisplayBlock => ({ kind: 'list', rows: [
      { collapsed: true, spans: [{ text: 'More' }], blocks: [{ kind: 'text', text }] },
    ] })
    const display = taskDisplay('Missing', undefined, [list('Header details')])
    display.detail![0].blocks![0].rows![1].open!.intro = [list('Intro details')]
    const { card, call } = show('missing-header', display)
    call.mockRejectedValueOnce(new MoguError('unavailable', '', { reason: WorkerTranscriptReasons.NotRecorded }))
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const header = pane.get('[data-testid="subsession-header"]')
    const intro = pane.get('[data-testid="subsession-intro"]')
    expect(pane.text().match(/More/g)).toHaveLength(2)
    await header.get('button').trigger('click')
    expect(header.text()).toContain('Header details')
    expect(intro.get('button').attributes('aria-expanded')).toBe('false')
    expect(pane.text()).not.toContain('Intro details')
    pane.unmount()
    card.unmount()
  })

  it.each([undefined, true])('streams a flat log, preserves expansion and follows only at the bottom (collapseTools: %s)', async collapseTools => {
    vi.useFakeTimers()
    const { card, call } = show('stream', { ...taskDisplay('Task text', collapseTools), genericDetail: true })
    const args = { path: 'src/a', body: 'a'.repeat(600) + 'TAIL' }
    const entries: Item[] = [
      { id: 'task', role: 'user', text: 'Task text' },
      { id: 'think', role: 'thinking', text: 'first thought' },
      { id: 'step', role: 'assistant', thinking: 'next thought', text: 'Starting' },
      { id: 'run', role: 'tool', toolName: '\x1b[31mcheck\u202e', toolHint: 'src/a', arguments: args, running: true, text: '{"partial":' },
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
    const selector = collapseTools ? 'button[aria-expanded]' : '[data-log-value="arguments"] button'
    const toggle = tool.get(selector)
    expect(toggle.attributes('aria-expanded')).toBe('false')
    if (collapseTools) {
      expect(toggle.text()).toMatch(/^○\s*check.*src\/a$/)
      expect(tool.find('[data-log-value]').exists()).toBe(false)
    } else {
      expect(toggle.text()).toBe('Show all')
      expect(tool.get('[data-log-value="output"] pre').text()).toBe('{"partial":')
    }
    await toggle.trigger('click')
    expect(tool.get('[data-log-value="output"] pre').text()).toBe('{"partial":')
    expect(tool.get('[data-log-value="arguments"] pre').text()).toBe(JSON.stringify(args, null, 2))
    expect(tool.text()).toContain('TAIL')
    ui.showThinking = false
    await flush()
    expect(pane.text()).not.toContain('thought')
    ui.showThinking = true
    scroll.scrollTop = 30
    await pane.trigger('scroll')
    await vi.advanceTimersByTimeAsync(500)
    expect(scroll.scrollTop).toBe(30)
    expect(pane.get('[data-testid="subsession-tool"]').get(selector).element).toBe(toggle.element)
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(tool.attributes('data-status')).toBe('error')
    expect(tool.get('[data-log-value="output"] pre').text()).toBe('{\n  "error": "<img>"\n}')
    expect(tool.find('img').exists()).toBe(false)
    if (collapseTools) {
      expect(toggle.text()).toMatch(/^✗\s*check/)
      expect(tool.find('[data-log-value] button').exists()).toBe(false)
    } else await tool.get('[data-log-value="details"] button').trigger('click')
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

  it.each([false, true])('stops a pending tool even if the item did not change (collapseTools: %s)', async collapseTools => {
    vi.useFakeTimers()
    const { card, call } = show('stopped', taskDisplay('Goal', collapseTools))
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: [
      { id: 'unfinished', role: 'tool', toolName: 'scan', running: true, arguments: '["a","b"]' },
    ], ended: false }).mockResolvedValueOnce({ id: 'log', revision: 1, unchanged: true, ended: true })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const tool = pane.get('[data-testid="subsession-tool"][data-tool="scan"]')
    expect(tool.attributes('data-status')).toBe('running')
    if (collapseTools) {
      expect(tool.get('button').text()).toContain('Waiting for output…')
      await tool.get('button').trigger('click')
    } else expect(tool.find('button').exists()).toBe(false)
    expect(tool.get('pre').text()).toBe('[\n  "a",\n  "b"\n]')
    await vi.advanceTimersByTimeAsync(1500)
    expect(tool.attributes('data-status')).toBe('interrupted')
    if (collapseTools) {
      expect(tool.get('button').attributes('aria-expanded')).toBe('true')
      expect(tool.get('button').text()).not.toContain('Waiting for output…')
    }
    expect(tool.get('pre').text()).toBe('[\n  "a",\n  "b"\n]')
    expect(call).toHaveBeenCalledTimes(2)
    pane.unmount()
    card.unmount()
  })

  it('folds every tool to one line that opens on its own, across polls and without reads', async () => {
    vi.useFakeTimers()
    const { card, call } = show('folds', taskDisplay('Goal', true))
    const long = 'L'.repeat(5000) + 'END'
    const details = { nested: { list: [1, 2, 3], text: 'D'.repeat(800) + 'DETAIL_END' } }
    const items = (): Item[] => [
      { id: '', role: 'tool', toolName: 'ask_question', running: true, arguments: { questions: [{ question: 'Which?' }] } },
      { id: '', role: 'tool', toolName: 'read', hasResult: true, toolHint: 'file.go', arguments: { path: 'file.go' }, text: long },
      { id: 'bash', role: 'tool', toolName: 'bash', hasResult: true, error: true, toolHint: 'go test ./...', arguments: { command: 'go test ./...' }, text: 'FAIL', details },
      { id: 'quiet', role: 'tool', toolName: 'noop', hasResult: true },
    ]
    call.mockResolvedValueOnce({ id: 'log', revision: 1, omitted: 3, items: items(), busy: true, ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 2, omitted: 3, items: items(), busy: true, ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 3, omitted: 4, items: items().slice(1), ended: true })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const tools = () => pane.findAll('[data-testid="subsession-tool"]')
    const state = () => tools().map(t => t.find('button').exists() ? t.get('button').attributes('aria-expanded') : 'none')
    expect(tools().map(t => t.attributes('data-tool'))).toEqual(['ask_question', 'read', 'bash', 'noop'])
    expect(tools().map(t => t.text())).toEqual([
      expect.stringMatching(/^○\s*ask_question.*Waiting for output…$/),
      expect.stringMatching(/^✓\s*read.*file\.go$/),
      expect.stringMatching(/^✗\s*bash.*go test \.\/\.\.\.$/),
      expect.stringMatching(/^✓\s*noop/),
    ])
    expect(state()).toEqual(['false', 'false', 'false', 'none'])
    // Nothing to open: no button and no arrow.
    expect(tools()[3].find('svg').exists()).toBe(false)
    expect(pane.find('[data-log-value]').exists()).toBe(false)
    expect(pane.text()).not.toMatch(/END|FAIL|Which/)

    const reads = call.mock.calls.length
    await tools()[1].get('button').trigger('click')
    expect(state()).toEqual(['false', 'true', 'false', 'none'])
    // The whole output at once, no inner clipping or second toggle.
    expect(tools()[1].get('[data-log-value="output"] pre').text()).toBe(long)
    expect(tools()[1].find('[data-log-value] button').exists()).toBe(false)
    await tools()[2].get('button').trigger('click')
    expect(state()).toEqual(['false', 'true', 'true', 'none'])
    expect(tools()[2].get('[data-log-value="details"] pre').text()).toBe(JSON.stringify(details, null, 2))
    expect(tools()[2].get('[data-log-value="arguments"] pre').text()).toBe('{\n  "command": "go test ./..."\n}')
    await tools()[1].get('button').trigger('click')
    expect(state()).toEqual(['false', 'false', 'true', 'none'])
    await tools()[1].get('button').trigger('click')
    expect(call.mock.calls.length).toBe(reads)

    // A poll brings fresh objects; the choices stay with their entries.
    await vi.advanceTimersByTimeAsync(500)
    await flush()
    expect(call.mock.calls.length).toBe(reads + 1)
    expect(state()).toEqual(['false', 'true', 'true', 'none'])
    expect(pane.text()).toContain('DETAIL_END')
    await vi.advanceTimersByTimeAsync(500)
    expect(state()).toEqual(['true', 'true', 'none'])
    expect(tools()[0].get('[data-log-value="output"] pre').text()).toBe(long)
    pane.unmount()
    card.unmount()
  })

  it('folds only declared rows in ordinary plugin cards and details, independently and without a recording', async () => {
    const same = {
      spans: [{ text: 'Build', bold: true }], hint: [{ text: 'short', italic: true }],
      marker: [{ text: '+' }], meta: [{ text: '12ms' }],
      blocks: [{ kind: 'field' as const, label: 'Target', text: 'hidden field' }, { kind: 'code' as const, text: 'code body' }],
    }
    const blocks: DisplayBlock[] = [{ kind: 'list', rows: [
      { ...same, collapsed: true }, same, { ...same, collapsed: true, blocks: [] },
    ] }]
    const { card, call } = show('plain', { plugin, expanded: true, blocks, detail: blocks })
    const [fold, plain, empty] = card.findAll('li')
    expect(plain.get('pre').text()).toBe('code body')
    expect(plain.find('button').exists()).toBe(false)
    expect(empty.find('button,svg').exists()).toBe(false)
    expect(empty.text()).toContain('short')
    expect(fold.text()).not.toMatch(/hidden field|code body/)
    const button = fold.get('button[aria-expanded="false"]')
    expect(button.get('[data-display-marker]').text()).toBe('+')
    expect(button.get('.font-bold').text()).toBe('Build')
    expect(button.get('.italic').text()).toBe('short')
    expect(button.get('[data-display-meta]').text()).toBe('12ms')
    await button.trigger('click')
    expect(fold.text()).toContain('hidden field')
    expect(fold.get('pre').text()).toBe('code body')
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    const detail = pane.get('li')
    expect(detail.find('pre').exists()).toBe(false)
    await detail.get('button[aria-expanded="false"]').trigger('click')
    await button.trigger('click')
    expect(detail.get('pre').text()).toBe('code body')
    expect(fold.find('pre').exists()).toBe(false)
    expect(call).not.toHaveBeenCalled()
    pane.unmount()
    card.unmount()
  })

  it('keeps an interactive row disclosure separate from its opener when the card reorders', async () => {
    const display = (order: number[]): ToolDisplay => ({
      plugin, expanded: true, blocks: [{ kind: 'list', rows: order.map(task => ({
        spans: [{ text: 'Title ' + task }], open: { kind: 'subsession', task }, collapsed: true,
        blocks: [{ kind: 'text', text: 'Body ' + task }],
      })) }],
    })
    const { card, item, call } = show('actions', display([1, 2]))
    expect(card.text()).not.toContain('Body')
    const toggle = card.get('li button[aria-expanded]')
    expect(toggle.attributes('type')).toBe('button')
    await toggle.trigger('click')
    expect(card.text()).toContain('Body 1')
    expect(ui.inspector).toHaveLength(0)
    await card.setProps({ item: { ...item, display: display([2, 1]) } })
    expect(card.text()).toContain('Body 1')
    expect(card.text()).not.toContain('Body 2')
    await card.get('[data-subsession-task="2"]').trigger('click')
    expect(ui.inspector.at(-1)?.props).toMatchObject({ task: 2 })
    expect(card.text()).not.toContain('Body 2')
    expect(call).not.toHaveBeenCalled()
    card.unmount()
  })

  it.each(['section', 'short', 'long', 'collapse', 'scroll back'])('tracks auto-follow across a disclosure and the next revision: %s', async action => {
    vi.useFakeTimers()
    const display = taskDisplay('Intro', action === 'section' ? undefined : true)
    display.detail![0].blocks![0].rows![1].open!.intro = [
      { kind: 'section', label: 'More', collapsed: true, blocks: [{ kind: 'text', text: 'Context' }] },
    ]
    const { card, call } = show('follow', display)
    const tool = { id: 'read', role: 'tool', toolName: 'read', hasResult: true, text: 'Output' }
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: [tool] })
      .mockResolvedValueOnce({ id: 'log', revision: 2, items: [tool, { id: 'next', role: 'assistant', text: 'Next' }], ended: true })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const scroll = pane.element as HTMLElement
    // Opening a legacy section must not change following, even if it adds height.
    Object.defineProperties(scroll, {
      clientHeight: { value: 100 },
      scrollHeight: { get() {
        const expanded = scroll.querySelector('details[open], [data-activity-body]')
        const next = scroll.querySelector('[data-role="assistant"]')
        return 100 + (expanded && action !== 'short' ? 500 : 0) + (next ? 200 : 0)
      } },
    })
    scroll.scrollTop = 0
    const toggle = pane.get(action === 'section' ? 'summary' : 'button[data-activity-head]')
    await toggle.trigger('click')
    expect(scroll.scrollHeight).toBe(action === 'short' ? 100 : 600)
    if (action === 'collapse') await toggle.trigger('click')
    if (action === 'scroll back') {
      scroll.scrollTop = 500
      await pane.trigger('scroll')
    }
    await vi.advanceTimersByTimeAsync(500)
    expect(pane.text()).toContain('Next')
    if (action === 'long') expect(scroll.scrollTop).toBe(0)
    else expect(scroll.scrollTop).toBeGreaterThanOrEqual(scroll.scrollHeight - scroll.clientHeight)
    pane.unmount()
    card.unmount()
  })

  it('renders message views and independent originals, refreshing only the projection without following after expand', async () => {
    vi.useFakeTimers()
    const { card, call } = show('projected', taskDisplay('Intro'))
    const raw = '{"line":"' + 'a'.repeat(3000) + 'RAW_END"}'
    const entries = (label: string): Item[] => [
      ...['user', 'assistant'].map(role => ({
        id: role, role, text: raw, thinking: role === 'assistant' ? 'kept thought' : undefined, error: role === 'assistant',
        display: { plugin, detail: [
          { kind: 'heading' as const, text: role + ' ' + label },
          { kind: 'list' as const, rows: [{ collapsed: true, spans: [{ text: 'Extra' }], blocks: [{ kind: 'text' as const, text: 'body ' + label }] }] },
        ] },
      })),
      { id: 'plain', role: 'assistant', text: '{"untouched":1}', display: { plugin, detail: [] } },
    ]
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: entries('one'), ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 2, items: entries('two'), ended: false })
      .mockResolvedValueOnce({ id: 'log', revision: 3, items: entries('three'), ended: true })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    const scroll = pane.element as HTMLElement
    Object.defineProperties(scroll, {
      scrollHeight: { get: () => scroll.querySelector('[data-activity-body]') ? 1600 : 600 }, clientHeight: { value: 100 },
    })
    await flush()
    const [request, response, plain] = pane.findAll('[data-role]')
    expect(request.get('h3').text()).toBe('user one')
    expect(response.get('h3').text()).toBe('assistant one')
    expect(response.get('[data-testid="thinking-text"]').text()).toBe('kept thought')
    expect(response.find('.text-danger').exists()).toBe(true)
    expect(pane.text()).not.toMatch(/RAW_END|body one/)
    expect(plain.text()).toBe('{\n  "untouched": 1\n}')
    const original = request.findAll('button').find(b => b.text() === 'Original')!
    const before = scroll.scrollTop
    await original.trigger('click')
    expect(scroll.scrollHeight).toBe(1600)
    expect(request.get('pre').element.textContent).toBe(raw)
    expect(response.text()).not.toContain('RAW_END')
    await vi.advanceTimersByTimeAsync(500)
    expect(scroll.scrollTop).toBe(before)
    expect(request.get('h3').text()).toBe('user two')
    expect(request.get('pre').element.textContent).toBe(raw)
    await response.get('li button').trigger('click')
    await vi.advanceTimersByTimeAsync(500)
    expect(response.text()).toContain('body three')
    expect(request.text()).not.toContain('body three')
    expect(response.text()).not.toContain('RAW_END')
    pane.unmount()
    card.unmount()
  })

  it('folds only declared report activities, leaving plain report lists visible', async () => {
    const display = taskDisplay('Declared objective')
    const blocks = display.detail![0].blocks![0].rows![1].blocks!
    const long = 'go test ./... ' + 'x'.repeat(3000) + '\nSECOND_LINE_END'
    const activities = (): DisplayBlock => ({ kind: 'list', rows: [
      { collapsed: true, hint: [{ text: 'file.go' }], spans: [{ text: '✓ ', tone: 'success' }, { text: 'read', bold: true }], blocks: [{ kind: 'text', text: '  file.go' }] },
      { collapsed: true, hint: [{ text: 'go test ./... xxx' }], spans: [{ text: '✗ ', tone: 'danger' }, { text: 'bash', bold: true }], blocks: [{ kind: 'text', spans: [{ text: '  ' }, { text: long }] }] },
      { collapsed: true, spans: [{ text: '• ' }, { text: 'notice', bold: true }] },
    ] })
    blocks.push({ kind: 'field', label: 'Activity', spans: [{ text: 'completed 1' }] }, activities(),
      { kind: 'list', rows: [{ spans: [{ text: 'plain' }], blocks: [{ kind: 'text', text: 'no declaration' }] }] })
    const { card, call, tab, item } = show('activities', display)
    call.mockResolvedValueOnce({ id: 'empty', revision: 1, ended: true, items: [] })
    await card.get('[data-subsession-task]').trigger('click')
    const pane = inspector()
    await flush()
    const report = () => pane.get('[data-testid="subsession-intro"]')
    // The rest of the report is unchanged.
    expect(report().text()).toContain('Outcome: Declared objective')
    expect(report().text()).toContain('Activitycompleted 1')
    expect(report().findAll('ul')[1].get('p').text()).toBe('no declaration')
    const rows = () => report().get('ul').findAll('li')
    const state = () => rows().map(r => r.find('button').exists() ? r.get('button').attributes('aria-expanded') : 'none')
    expect(rows().map(r => r.text())).toEqual([
      expect.stringMatching(/^✓ read\s*file\.go$/),
      expect.stringMatching(/^✗ bash\s*go test \.\/\.\.\. x+/),
      '• notice',
    ])
    expect(state()).toEqual(['false', 'false', 'none'])
    expect(rows()[2].find('svg').exists()).toBe(false)
    expect(report().text()).not.toContain('SECOND_LINE_END')
    await rows()[1].get('button').trigger('click')
    expect(state()).toEqual(['false', 'true', 'none'])
    expect(rows()[1].text()).toContain('x'.repeat(3000) + '\nSECOND_LINE_END')
    await rows()[0].get('button').trigger('click')
    expect(state()).toEqual(['true', 'true', 'none'])
    await rows()[0].get('button').trigger('click')
    expect(state()).toEqual(['false', 'true', 'none'])
    expect(call).toHaveBeenCalledTimes(1)

    // A refreshed display keeps the open row.
    const next = structuredClone(display)
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item, display: next }], { bindingEpoch: 5 }))
    await flush()
    expect(state()).toEqual(['false', 'true', 'none'])
    expect(report().text()).toContain('SECOND_LINE_END')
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
    const display = (phase: string) => taskDisplay(phase + ' intro', undefined, [
      { kind: 'field', label: 'Phase:', text: phase + ' metadata' },
    ])
    const { card, call, item, tab } = show('terminal-' + incomplete, display('Declared'))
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
    const header = () => pane.get('[data-testid="subsession-header"]')
    expect(header().text()).toContain('Phase:')
    expect(pane.text().match(/Declared metadata/g)).toHaveLength(1)
    expect(pane.text()).not.toContain('Wrong task header')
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
    call.mockResolvedValueOnce(chunk({ ...item, display: display('Final') }, 4))
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item, toolSummary: true, display: taskDisplay() }], { bindingEpoch: 5 }))
    await flush(15)
    expect(call).toHaveBeenLastCalledWith(Methods.SessionItemChunk, { session: 's', revision: 4, index: 0, offset: 0 })
    expect(call).toHaveBeenCalledTimes(2)
    expect(pane.get('[data-recording]').text()).toBe(formatted)
    expect(pane.text()).not.toMatch(/Declared intro|Wrong task|Card summary/)
    expect(header().text()).toContain('Final metadata')
    expect(pane.text().match(/Final metadata/g)).toHaveLength(1)
    expect(pane.text()).not.toContain('Declared metadata')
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
