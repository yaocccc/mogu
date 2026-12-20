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
import SubsessionPage from '@/features/subsession/SubsessionPage.vue'
import { language } from '@/lib/i18n'
import DisplayBlocks from '@/features/plugins/DisplayBlocks.vue'
import DisplayCard from '@/features/plugins/DisplayCard.vue'
import ToolRow from '@/features/transcript/ToolRow.vue'
import { Methods, WorkerTranscriptReasons, type DisplayOpen, type DisplayBlock, type Item, type ToolDisplay } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { MoguError } from '@/protocol/errors'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { logText } from '@/lib/format'
import * as uiStore from '@/stores/ui'
import { closeInspector, ui } from '@/stores/ui'
import { flush, info, snapshot } from './helpers'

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
  daemon.info = null
  ui.showThinking = true
  vi.restoreAllMocks()
  vi.useRealTimers()
})

const plugin = 'example'
function show(id: string, display: ToolDisplay | undefined, summary = false, toolName = 'arbitrary', source?: string) {
  const call = vi.spyOn(transport, 'call')
  daemon.info = info({ })
  transport.connection.state = 'open'
  const item: Item = {
    id, role: 'tool', toolName, toolId: 'call', display, source,
    hasResult: true, toolSummary: summary,
    ...(summary ? {} : { text: '<script>raw output</script>', arguments: { secret: 'original' }, details: { other: 42 } }),
  }
  const snap = markRaw(snapshot('s', 3, [item], { bindingEpoch: 5, actions: { workerTranscript: true } }))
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

function link(task: number) {
  return { key: String(task), action: { id: 'target-' + task, label: 'Inspect' } }
}

function taskDisplay(): ToolDisplay {
  return { plugin, expanded: true, blocks: [{ kind: 'list', rows: [
    { ...link(42), spans: [{ text: 'Review' }], blocks: [{ kind: 'text', text: 'Card summary' }] },
  ] }] }
}

function recording(text: string, collapseTools?: boolean, header?: DisplayBlock[]): DisplayOpen {
  return { kind: 'subsession', task: 42, collapseTools, header, intro: [{ kind: 'text', text }] }
}

function named(title: string, blocks: DisplayBlock[], transcript?: DisplayOpen) {
  return { open: { container: 'inspector' as const, title, blocks }, transcript }
}

const viewRead = (item: string, task = 42) => [Methods.SessionToolView, { session: 's', bindingEpoch: 5, item, target: 'target-' + task }]
const childRead = [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 5, toolId: 'call', task: 42, revision: 0 }]

// Exercise the native log in isolation. Card → Inspector → explicit recording
// and the complete request sequence are covered separately below.
function logPage(transcript: DisplayOpen) {
  const tab = activeTab.value!
  return mount(SubsessionPage, { props: { item: tab.snapshot!.items[0], tab, session: 's', linkKey: '42', transcript } })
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
    const raw = JSON.stringify({ ...item, toolSummary: false, arguments: { n: 42 } }).replace('"n":42', '"n":-' + number)
    call.mockResolvedValueOnce({ revision: 3, data: btoa(raw), done: true, next: raw.length })
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    await flush(10)
    await pane.findAll('button').find(b => b.text() === 'Arguments')!.trigger('click')
    const text = pane.findAll('pre').at(-1)!.text()
    expect(text).toContain('"n": -' + number)
    await pane.findAll('button').at(-1)!.trigger('click')
    expect(copy).toHaveBeenCalledWith(text)
    pane.unmount()
    card.unmount()
  })

  it('resolves a missing native ID in chunks only after explicit recording activation', async () => {
    const { card, item, call } = show('compact-task', taskDisplay())
    const full = { ...item, running: true, hasResult: false }
    const reply = chunk(full, 3)
    Object.assign(item, { running: true, hasResult: false, toolId: undefined, deferredBytes: reply.next })
    call.mockResolvedValueOnce(named('Live', [], recording('Intro'))).mockResolvedValueOnce(reply)
      .mockResolvedValueOnce({ id: 'child', revision: 1, items: [], ended: true })
    await card.get('[data-tool-view-key="42"]').trigger('click')
    const pane = mount(InspectorFrame)
    await flush(10)
    expect(call.mock.calls).toEqual([viewRead(item.id)])
    await pane.get('[data-testid="tool-transcript"]').trigger('click')
    await flush(15)
    expect(call.mock.calls).toEqual([viewRead(item.id),
      [Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 }], childRead])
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
    expect(pane.text()).not.toContain('curated')
    for (const label of ['Arguments', 'Details']) await pane.findAll('button').find(b => b.text() === label)!.trigger('click')
    const [output, args, details] = pane.findAll('pre')
    expect({ arguments: JSON.parse(args.text()), text: output.text(), details: JSON.parse(details.text()) }).toEqual({
      arguments: { secret: 'original' }, text: '<script>raw output</script>', details: { other: 42 },
    })
    expect(pane.find('script').exists()).toBe(false)
    expect(pane.find('[data-tool-view-key]').exists()).toBe(false)
    pane.unmount()
    card.unmount()
  })

  it.each(['bash', 'ask_question'])('keeps the native %s inspector when only the full item has a display', async (name) => {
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
    expect(pane.text()).not.toContain('detail only')
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('original output')
    pane.unmount()
    card.unmount()
  })

  it.each(['bash', 'ask_question', 'worker'])('returns an open display to the native %s view when a reload removes it', async (name) => {
    const { card, item, tab } = show('reload-' + name, { plugin, detail: [{ kind: 'text', text: 'custom view' }] }, false, name)
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toContain('raw output')
    const updated = {
      ...item, display: undefined, arguments: { question: 'native question' }, text: 'native output',
      details: name === 'worker' ? { kind: 'worker-ui', tasks: [{ title: 'native task', status: 'completed' }] } : undefined,
    }
    tab.snapshot = markRaw(snapshot('s', 4, [updated], { bindingEpoch: 5, actions: { workerTranscript: true } }))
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
  it('pins open grouped cards and keeps read-only nested rows inert', async () => {
    const call = vi.spyOn(transport, 'call')
    const pin = vi.fn()
    const item: Item = { id: 'many', role: 'tool', toolId: 'in-recording', toolName: 'review', hasResult: true, display: {
      plugin, title: [{ text: 'Parts' }], badge: [{ text: 'complete' }], blocks: [{
        kind: 'list', rows: [7, 9, 11, 23, 30, 55].map(task => ({
          spans: [{ text: 'Part ' + task }],
          meta: [{ text: 'returned' }],
          blocks: [{ kind: 'text', text: 'Report ' + task }],
          ...link(task),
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
    const rows = card.findAll('li')
    expect(rows).toHaveLength(6)
    expect(card.find('li button').exists()).toBe(false)
    expect(rows[2].text()).toContain('returned')
    expect(card.text()).toContain('Report 11')
    await card.get('[data-testid="tool-view"]').trigger('click')
    const frame = mount(InspectorFrame)
    expect(frame.attributes('data-depth')).toBe('1')
    expect(frame.find('[data-testid="subsession-page"]').exists()).toBe(false)
    expect(frame.find('[data-tool-view-key]').exists()).toBe(false)
    expect(call).not.toHaveBeenCalled()
    await toggle.trigger('click')
    expect(pin.mock.calls).toEqual([[true], [false]])
    frame.unmount()
    card.unmount()
  })

  it('keeps an openable leaf task on one card line with the full title on hover, and opens its named report', async () => {
    const long = 'Port the worker cards to the declarative display and keep every long title readable '.repeat(3).trim()
    const meta = [{ text: '✓ ', tone: 'success' as const }, { text: 'completed', tone: 'success' as const }, { text: '  normal' }]
    const { card, call } = show('lines', {
      plugin, expanded: true, title: [{ text: '1/2 tasks' }], blocks: [{ kind: 'list', rows: [
        { spans: [{ text: long }], meta, timer: { startedAt: 1000, finishedAt: 5000 }, ...link(3) },
        { spans: [{ text: 'With preview' }], meta: [{ text: 'running' }], ...link(4), blocks: [{ kind: 'text', text: 'Preview' }] },
        { spans: [{ text: 'Plain row' }], meta: [{ text: 'info' }] },
      ] }],
    })
    const lines = card.findAll('[data-display-row="line"]')
    expect(lines).toHaveLength(1)
    const line = lines[0]
    expect(line.element.tagName).toBe('BUTTON')
    expect(line.attributes('data-tool-view-key')).toBe('3')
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
    expect(line.get('.sr-only').text()).toBe('Inspect')
    // Rows with a visible preview and rows that cannot open keep their layout.
    const preview = card.get('[data-tool-view-key="4"]')
    expect(preview.attributes('data-display-row')).toBeUndefined()
    expect(preview.classes()).toContain('flex-wrap')
    expect(card.text()).toContain('Preview')
    expect(card.findAll('li')[2].find('button').exists()).toBe(false)
    // The whole row opens the task.
    call.mockResolvedValueOnce(named('Report', [{ kind: 'text', text: long }, { kind: 'output', text: 'Full report' }]))
    await card.findAll('li')[0].trigger('click')
    const frame = mount(InspectorFrame)
    await flush()
    expect(frame.find('[data-display-row]').exists()).toBe(false)
    expect(frame.get('.whitespace-pre-wrap').text()).toBe(long)
    expect(frame.text()).toContain('Full report')
    expect(call.mock.calls).toEqual([viewRead('lines', 3)])
    frame.unmount()
    card.unmount()
  })

  it('puts a marker first, the hint after the title and a dim dot before the timer, with the status only read out', async () => {
    const marker = [{ text: '✓', tone: 'success' as const }]
    const meta = [{ text: 'normal · 12 turns · 2.4k ctx' }]
    const hinted = { marker, markerLabel: 'completed', spans: [{ text: 'Task title' }], hint: [{ text: 'bash command=ls…' }],
      meta, timer: { startedAt: 1000, finishedAt: 18000 }, ...link(1) }
    const { card, call } = show('marked', {
      plugin, expanded: true, title: [{ text: 'tasks' }], blocks: [{ kind: 'list', rows: [
        hinted,
        { marker, markerLabel: 'completed', spans: [{ text: 'Quiet task' }], hint: [{ text: '  ' }], meta: [{ text: 'fast · 1 turns · 800 ctx' }],
          timer: { startedAt: 0, finishedAt: 2000 }, ...link(2) },
        { marker: [{ text: '●', tone: 'accent' as const }], markerLabel: 'running', spans: [{ text: 'No timer' }], hint: [{ text: 'edit cards.go' }], ...link(3) },
        { ...hinted, ...link(4), blocks: [{ kind: 'text', text: 'Preview' }] },
      ] }],
    })
    const lines = card.findAll('[data-display-row="line"]')
    expect(lines).toHaveLength(3)
    const [first, quiet, live] = lines
    // Order: marker, title, hint, meta, dot, timer, opener.
    const parts = first.findAll('[data-display-marker], [data-display-title], [data-display-hint], [data-display-meta]')
    const kinds = ['marker', 'title', 'hint', 'meta']
    expect(parts.map(p => kinds.find(k => p.attributes('data-display-' + k) !== undefined))).toEqual(kinds)
    expect(first.text()).toBe('Task titlebash command=ls…normal · 12 turns · 2.4k ctx·17sInspect')
    expect(first.element.lastElementChild!.previousElementSibling!.tagName.toLowerCase()).toBe('svg')
    // The status is a label of the marker, never visible text.
    const mark = first.get('[data-display-marker]')
    expect(mark.attributes()).toMatchObject({ role: 'img', title: 'completed', 'aria-label': 'completed' })
    expect(mark.get('svg.text-success').attributes('width')).toBe('14')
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
    expect(quiet.get('[data-display-marker] svg.text-success').attributes('width')).toBe('14')
    expect(quiet.text()).toBe('Quiet taskfast · 1 turns · 800 ctx·2sInspect')
    expect(live.text()).toBe('●No timeredit cards.goInspect')
    expect(live.find('span[aria-hidden="true"]').exists()).toBe(false)
    expect(live.get('[data-display-marker]').attributes('aria-label')).toBe('running')
    // Rows outside the compact line get the same fields.
    const wide = card.get('[data-tool-view-key="4"]')
    expect(wide.attributes('data-display-row')).toBeUndefined()
    expect(wide.text()).toBe('✓Task titlebash command=ls…normal · 12 turns · 2.4k ctx·17s')
    expect(wide.get('[data-display-marker]').attributes('aria-label')).toBe('completed')
    // The whole row still opens the task.
    call.mockResolvedValueOnce(named('Report', [{ kind: 'text', text: 'About 1' }]))
    await card.findAll('li')[0].trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const task = inspector()
    await flush()
    expect(task.text()).toContain('About 1')
    expect(call.mock.calls).toEqual([viewRead('marked', 1)])
    task.unmount()
    closeInspector()
    card.unmount()
  })

  it('opens the parent once from nested read-only checklist text', async () => {
    const parent = { ...link(42), spans: [{ text: 'Parent' }], blocks: [{ kind: 'list' as const, rows: [
      { marker: [{ text: '☐' }], spans: [{ text: 'Verify' }] },
    ] }] }
    const open = vi.fn()
    const card = mount(DisplayBlocks, { props: {
      blocks: [{ kind: 'list', rows: [parent] }], links: { targets: new Map([[parent.key, parent.action.id]]), open },
    } })
    await card.get('li li [dir=auto]').trigger('click')
    expect(open).toHaveBeenCalledTimes(1)
    expect(open).toHaveBeenCalledWith(parent, card.get('button').element)
    card.unmount()
  })

  it('names unlabeled checklist icons in the interface language', async () => {
    const rows = ['✓', '☐', '[loading]'].map(text => ({ marker: [{ text }], spans: [{ text: 'Task' }] }))
    const card = mount(DisplayBlocks, { props: { blocks: [{ kind: 'list', rows }] } })
    const labels = () => card.findAll('[role=img]').map(m => m.attributes('aria-label'))
    const previous = language.value
    try {
      language.value = 'en'
      await flush()
      expect(labels()).toEqual(['Completed', 'Pending', 'Running'])
      language.value = 'zh'
      await flush()
      expect(labels()).toEqual(['已完成', '待办', '运行中'])
    } finally {
      language.value = previous
      card.unmount()
    }
  })

  it('renders only complete groups of simple markers as inert checklists under the original tool title', async () => {
    const done = { marker: [{ text: '✓' }], markerLabel: 'Reviewed', spans: [{ text: 'Read' }] }
    const next = { marker: [{ text: '☐' }], markerLabel: 'Queued', spans: [{ text: 'Verify' }] }
    const rows = [done, { marker: [{ text: '[load' }, { text: 'ing]' }], markerLabel: 'Busy', spans: [{ text: 'Build' }] }, next]
    const { card, item, call } = show('checks', {
      plugin, expanded: true, title: [{ text: 'Original title' }], blocks: [{ kind: 'list', rows }],
    })
    expect(card.get('[data-testid=tool-summary]').text()).toBe('Original title')
    expect(card.findAll('li').map(row => row.text())).toEqual(['Read', 'Build', 'Verify'])
    const markers = card.findAll('li [role=img]')
    expect(markers.map(m => m.attributes('aria-label'))).toEqual(['Reviewed', 'Busy', 'Queued'])
    expect(markers[0].find('svg path').exists()).toBe(true)
    expect(markers[2].get('span').find('span').exists()).toBe(false)
    expect(markers[1].element.childElementCount).toBe(1)
    expect(markers[1].get('svg').attributes('aria-hidden')).toBe('true')
    expect(card.find('li button, li input, li [role=checkbox]').exists()).toBe(false)
    await card.get('li').trigger('click')
    expect(call).not.toHaveBeenCalled()

    const action = { id: 'go', label: 'Open' }
    for (const extra of [
      { marker: [{ text: '✓ ' }] }, { marker: [{ text: '●' }] }, { spans: [] }, { checked: false },
      { action }, { actions: [action] }, { collapsed: true }, { blocks: [{ kind: 'text', text: 'Details' }] },
      { timer: { startedAt: 1000, finishedAt: 2000 } }, { meta: [{ text: '1' }] }, { hint: [{ text: 'note' }] },
    ]) {
      const blocks = [{ kind: 'list', rows: [done, { ...next, ...extra }] }] as DisplayBlock[]
      await card.setProps({ item: { ...item, display: { ...item.display!, blocks } } })
      expect(card.get('li [data-display-marker]').text(), JSON.stringify(extra)).toBe('✓')
    }
    card.unmount()
  })

  it('uses the checklist marker, not the status label, to start and stop the spinner', async () => {
    const task = (markerLabel: string, text = '☐') => ({ marker: [{ text }], markerLabel, spans: [{ text: 'Build' }] })
    const list = (...rows: ReturnType<typeof task>[]): DisplayBlock[] => [{ kind: 'list', rows }]
    const card = mount(DisplayBlocks, { props: { blocks: list(task('running', '[loading]'), task('in_progress', '[loading]'), task('pending')) } })
    expect(card.findAll('[data-display-loading]').map(m => m.attributes('aria-label'))).toEqual(['running', 'in_progress'])
    expect(card.find('[aria-label="pending"] svg').exists()).toBe(false)
    await card.setProps({ blocks: list(task('running'), task('in_progress')) })
    expect(card.find('[data-display-loading]').exists()).toBe(false)
    await card.setProps({ blocks: list(task('completed', '✓')) })
    expect(card.find('[data-display-loading]').exists()).toBe(false)
    expect(card.find('[aria-label="completed"] svg path').exists()).toBe(true)
    card.unmount()
  })

  it('shows the themed spinner only for an exact [loading] marker on interactive rows and replaces it on completion', async () => {
    const loading = [{ text: '[load', tone: 'accent' as const }, { text: 'ing]' }]
    const row = (task: number, extra: object) => ({ markerLabel: 'running', spans: [{ text: 'Task ' + task }], ...link(task), ...extra })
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
    const { item, card } = show('live', display(rows))
    const marker = (task: number) => card.find(`[data-tool-view-key="${task}"] [data-display-marker]`)
    for (const task of [1, 5]) {
      const mark = marker(task)
      expect(mark.attributes()).toMatchObject({ role: 'img', title: 'running', 'aria-label': 'running', 'data-display-loading': 'true' })
      expect(mark.text()).toBe('')
      const spin = mark.get('svg')
      expect(spin.classes()).toEqual(expect.arrayContaining(['animate-spin', 'text-accent']))
      expect(spin.attributes('aria-hidden')).toBe('true')
    }
    expect(card.get('[data-tool-view-key="1"]').attributes('data-display-row')).toBe('line')
    expect(card.get('[data-tool-view-key="5"]').attributes('data-display-row')).toBeUndefined()
    expect(card.get('[data-tool-view-key="1"]').text()).toBe('Task 1edit cards.gonormalInspect')
    expect(marker(2).text()).toBe('[loading]')
    expect(marker(3).text()).toBe('○')
    expect(card.get('[data-tool-view-key="3"]').text()).toContain('[loading][loading][loading]')
    for (const task of [2, 3]) {
      expect(marker(task).find('svg').exists()).toBe(false)
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
    }
    expect(marker(4).exists()).toBe(false)
    expect(card.get('[data-tool-view-key="4"]').text()).toBe('[loading]Inspect')
    // tools.spec.mjs measures the compact marker column, but not wrapping preview rows.
    expect(marker(5).classes()).toEqual(expect.arrayContaining(['inline-flex', 'min-w-4', 'justify-center', 'shrink-0']))
    // Finishing swaps the spinner for the glyph; nothing keeps turning.
    const done = rows.map(r => ({ ...r, marker: [{ text: '✓', tone: 'success' }], markerLabel: 'completed' }))
    await card.setProps({ item: { ...item, hasResult: true, display: display(done) } })
    for (const task of [1, 5]) {
      expect(marker(task).text()).toBe(task === 1 ? '' : '✓')
      expect(marker(task).attributes('aria-label')).toBe('completed')
      expect(marker(task).attributes('data-display-loading')).toBeUndefined()
    }
    expect(marker(5).classes()).toContain('min-w-4')
    expect(marker(1).find('svg.text-success').exists()).toBe(true)
    expect(marker(5).find('svg').exists()).toBe(false)
    expect(card.find('.animate-spin').exists()).toBe(false)
    card.unmount()
  })

  it('opens the innermost task from its body once, leaving disclosure controls alone', async () => {
    const display = taskDisplay()
    display.blocks![0].rows![0].blocks!.push({
      kind: 'section', label: 'More', collapsed: true, blocks: [{
        kind: 'list', rows: [{
          ...link(9),
          blocks: [{ kind: 'text', text: 'Inner summary' }],
        }],
      }],
    })
    const { card, call } = show('nested', display)
    call.mockResolvedValueOnce(named('Inner', [{ kind: 'text', text: 'Inner introduction' }]))
      .mockResolvedValueOnce(named('Outer', [{ kind: 'output', text: 'Outcome: Nested introduction' }]))
    await card.get('summary').trigger('click')
    expect(ui.inspector).toHaveLength(0)
    expect((card.get('details').element as HTMLDetailsElement).open).toBe(true)
    await card.get('li li p').trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const inner = inspector()
    await flush()
    expect(inner.text()).toContain('Inner introduction')
    inner.unmount()
    closeInspector()
    await card.get('li p').trigger('click')
    expect(ui.inspector).toHaveLength(1)
    const outer = inspector()
    await flush()
    expect(outer.get('pre').text()).toBe('Outcome: Nested introduction')
    expect(outer.text()).not.toMatch(/Wrong task|Card summary/)
    expect(call.mock.calls).toEqual([viewRead('nested', 9), viewRead('nested')])
    outer.unmount()
    card.unmount()
  })

  it('demand-loads a summarized raw tool from its original history index without a recording read', async () => {
    const { card, item, call, tab } = show('summary', taskDisplay(), true, 'example', 'pi')
    tab.snapshot = markRaw({ ...tab.snapshot!, itemBase: 8, items: [{ id: 'other', role: 'user' }, item] })
    call.mockResolvedValueOnce(chunk({ ...item, toolSummary: false, text: 'Archived' }, 3))
    expect(call).not.toHaveBeenCalled()
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(call.mock.calls).toEqual([[Methods.SessionItemChunk, { session: 's', revision: 3, index: 9, offset: 0 }]])
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('Archived')
    pane.unmount()
    card.unmount()
  })

  it('rejects another source’s detail and never follows a tab reusing the handle', async () => {
    const { card, item, call, tab } = show('summary-stale', taskDisplay(), true, 'example', 'pi')
    call.mockResolvedValueOnce(chunk({ ...item, source: 'codex', toolSummary: false, text: 'Stale' }, 3))
    await card.get('[data-testid="tool-view"]').trigger('click')
    const pane = inspector()
    await flush(15)
    expect(pane.get('[data-testid="tool-load"]').text()).toContain('Retry')
    expect(pane.text()).not.toContain('Stale')
    pane.unmount()

    // Replace the source between the click and mount of a new inspector.
    await card.get('[data-tool-view-key]').trigger('click')
    sessions.tabs = [{ ...tab, id: 'other' }]
    sessions.activeId = 'other'
    const detached = inspector()
    await flush()
    expect(ui.inspector).toHaveLength(0)
    expect(call.mock.calls).toEqual([[Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 }]])
    detached.unmount()
    card.unmount()
  })

  it('keeps header and intro folds separate without a recording', async () => {
    const list = (text: string): DisplayBlock => ({ kind: 'list', rows: [
      { collapsed: true, spans: [{ text: 'More' }], blocks: [{ kind: 'text', text }] },
    ] })
    const transcript = recording('Missing', undefined, [list('Header details')])
    transcript.intro = [list('Intro details')]
    const { card, call } = show('missing-header', taskDisplay())
    call.mockRejectedValueOnce(new MoguError('unavailable', '', { reason: WorkerTranscriptReasons.NotRecorded }))
    const pane = logPage(transcript)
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
    const { card, call } = show('stream', taskDisplay())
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
    const pane = logPage(recording('Task text', collapseTools))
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
    const { card, call } = show('stopped', taskDisplay())
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: [
      { id: 'unfinished', role: 'tool', toolName: 'scan', running: true, arguments: '["a","b"]' },
    ], ended: false }).mockResolvedValueOnce({ id: 'log', revision: 1, unchanged: true, ended: true })
    const pane = logPage(recording('Goal', collapseTools))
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
    const { card, call } = show('folds', taskDisplay())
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
    const pane = logPage(recording('Goal', true))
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
    const { card, call } = show('plain', { plugin, expanded: true, blocks: [...blocks, { kind: 'button', ...link(3) }] })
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
    call.mockResolvedValueOnce(named('Activity', blocks))
    await card.get('[data-tool-view-key="3"]').trigger('click')
    const pane = inspector()
    await flush()
    const detail = pane.get('li')
    expect(detail.find('pre').exists()).toBe(false)
    await detail.get('button[aria-expanded="false"]').trigger('click')
    await button.trigger('click')
    expect(detail.get('pre').text()).toBe('code body')
    expect(fold.find('pre').exists()).toBe(false)
    expect(call.mock.calls).toEqual([viewRead('plain', 3)])
    pane.unmount()
    card.unmount()
  })

  it('keeps an interactive row disclosure separate from its opener when the card reorders', async () => {
    const display = (order: number[]): ToolDisplay => ({
      plugin, expanded: true, blocks: [{ kind: 'list', rows: order.map(task => ({
        spans: [{ text: 'Title ' + task }], ...link(task), collapsed: true,
        blocks: [{ kind: 'text', text: 'Body ' + task }],
      })) }],
    })
    const { card, item, call, tab } = show('actions', display([1, 2]))
    expect(card.text()).not.toContain('Body')
    const toggle = card.get('li button[aria-expanded]')
    expect(toggle.attributes('type')).toBe('button')
    await toggle.trigger('click')
    expect(card.text()).toContain('Body 1')
    expect(ui.inspector).toHaveLength(0)
    const next = { ...item, display: display([2, 1]) }
    tab.snapshot = markRaw(snapshot('s', 4, [next], { bindingEpoch: 5, actions: { workerTranscript: true } }))
    await card.setProps({ item: next })
    expect(card.text()).toContain('Body 1')
    expect(card.text()).not.toContain('Body 2')
    call.mockResolvedValueOnce(named('Second', []))
    await card.get('[data-tool-view-key="2"]').trigger('click')
    const pane = inspector()
    await flush()
    expect(ui.inspector.at(-1)?.title).toBe('Second')
    expect(card.text()).not.toContain('Body 2')
    expect(call.mock.calls).toEqual([viewRead('actions', 2)])
    pane.unmount()
    card.unmount()
  })

  it.each(['section', 'short', 'long', 'collapse', 'scroll back'])('tracks auto-follow across a disclosure and the next revision: %s', async action => {
    vi.useFakeTimers()
    const transcript = recording('Intro', action === 'section' ? undefined : true)
    transcript.intro = [
      { kind: 'section', label: 'More', collapsed: true, blocks: [{ kind: 'text', text: 'Context' }] },
    ]
    const { card, call } = show('follow', taskDisplay())
    const tool = { id: 'read', role: 'tool', toolName: 'read', hasResult: true, text: 'Output' }
    call.mockResolvedValueOnce({ id: 'log', revision: 1, items: [tool] })
      .mockResolvedValueOnce({ id: 'log', revision: 2, items: [tool, { id: 'next', role: 'assistant', text: 'Next' }], ended: true })
    const pane = logPage(transcript)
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
    const { card, call } = show('projected', taskDisplay())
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
    const pane = logPage(recording('Intro'))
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
    vi.useFakeTimers()
    const display = taskDisplay()
    const blocks: DisplayBlock[] = [{ kind: 'output', text: 'Outcome: Declared objective' }]
    const long = 'go test ./... ' + 'x'.repeat(3000) + '\nSECOND_LINE_END'
    const activities = (): DisplayBlock => ({ kind: 'list', key: 'events', rows: [
      { key: 'read', collapsed: true, hint: [{ text: 'file.go' }], spans: [{ text: '✓ ', tone: 'success' }, { text: 'read', bold: true }], blocks: [{ kind: 'text', text: '  file.go' }] },
      { key: 'bash', collapsed: true, hint: [{ text: 'go test ./... xxx' }], spans: [{ text: '✗ ', tone: 'danger' }, { text: 'bash', bold: true }], blocks: [{ kind: 'text', spans: [{ text: '  ' }, { text: long }] }] },
      { collapsed: true, spans: [{ text: '• ' }, { text: 'notice', bold: true }] },
    ] })
    blocks.push({ kind: 'field', label: 'Activity', spans: [{ text: 'completed 1' }] }, activities(),
      { kind: 'list', rows: [{ spans: [{ text: 'plain' }], blocks: [{ kind: 'text', text: 'no declaration' }] }] })
    const { card, call, tab, item } = show('activities', display)
    call.mockResolvedValueOnce(named('Activity', blocks))
    await card.get('[data-tool-view-key]').trigger('click')
    const pane = inspector()
    await flush()
    const report = () => pane.get('[data-testid="tool-view-page"]')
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

    // Move the expanded activity and change the parent without resetting folds.
    const updated = structuredClone(blocks)
    updated[2].rows!.unshift(updated[2].rows!.pop()!)
    call.mockResolvedValueOnce(named('Updated', updated))
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item }], { bindingEpoch: 5 }))
    await vi.advanceTimersByTimeAsync(500)
    expect(state()).toEqual(['none', 'false', 'true'])
    expect(report().text()).toContain('SECOND_LINE_END')
    expect(call.mock.calls).toEqual([viewRead('activities'), viewRead('activities')])
    pane.unmount()
    card.unmount()
  })

  it('keeps keyed activity folds but never transfers an anonymous fold to the next snapshot', async () => {
    vi.useFakeTimers()
    const { card, call, tab, item } = show('recent', taskDisplay())
    const report = (label: string) => named('Recent', [{ kind: 'list', key: 'recent', rows: [
      { collapsed: true, spans: [{ text: label }], blocks: [{ kind: 'text', text: label + ' details' }] },
      { key: 'known', collapsed: true, spans: [{ text: 'Stable' }], blocks: [{ kind: 'text', text: 'Kept' }] },
    ] }])
    call.mockResolvedValueOnce(report('First')).mockResolvedValueOnce(report('Second'))
    await card.get('[data-tool-view-key]').trigger('click')
    const pane = inspector()
    await flush()
    const toggles = () => pane.findAll('button[data-activity-head]')
    await toggles()[0].trigger('click')
    await toggles()[1].trigger('click')
    expect(pane.text()).toContain('First details')
    expect(pane.text()).toContain('Kept')
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item }], { bindingEpoch: 5 }))
    await vi.advanceTimersByTimeAsync(500)
    expect(pane.text()).toContain('Second')
    expect(pane.text()).not.toContain('Second details')
    expect(pane.text()).toContain('Kept')
    await toggles()[0].trigger('click')
    expect(pane.text()).toContain('Second details')
    expect(call.mock.calls).toEqual([viewRead('recent'), viewRead('recent')])
    pane.unmount()
    card.unmount()
  })

  it('keeps the report on the parent and shows the declared objective on an empty recording', async () => {
    const { card, call } = show('empty', taskDisplay())
    call.mockResolvedValueOnce(named('Report', [{ kind: 'output', text: 'Outcome: Declared objective' }], recording('Declared objective')))
      .mockResolvedValueOnce({ id: 'empty', revision: 1, ended: true, items: [] })
    await card.get('[data-tool-view-key]').trigger('click')
    const pane = mount(InspectorFrame)
    await flush(10)
    await pane.get('[data-testid="tool-transcript"]').trigger('click')
    await flush()
    expect(pane.get('[data-testid="subsession-intro"]').text()).toBe('Declared objective')
    expect(pane.get('[data-testid="subsession-page"]').text()).toContain('No messages yet')
    await pane.get('[data-testid="inspector-back"]').trigger('click')
    expect(pane.get('pre').text()).toBe('Outcome: Declared objective')
    expect(call.mock.calls).toEqual([viewRead('empty'), childRead])
    pane.unmount()
    card.unmount()
  })

  it.each([false, true])('renders the original first message read-only and stops polling at the end (incomplete: %s)', async incomplete => {
    vi.useFakeTimers()
    const metadata = (phase: string) => recording(phase + ' intro', undefined, [
      { kind: 'field', label: 'Phase:', text: phase + ' metadata' },
    ])
    const { card, call, item, tab } = show('terminal-' + incomplete, taskDisplay())
    const first = '{"mode":"executor","objective":"Original message"}'
    call.mockResolvedValueOnce(named('Task', [], metadata('Declared'))).mockResolvedValueOnce({
      id: 'child', revision: 2, items: [{ id: 'prompt', role: 'user', text: first }],
      model: 'demo/model', ended: true, status: 'stopped', omitted: 2,
      incomplete, ...(incomplete && { reason: 'missing', error: 'read failed <script>' }),
    })
    await card.get('[data-tool-view-key="42"]').trigger('click')
    const frame = mount(InspectorFrame)
    await flush(10)
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    await vi.advanceTimersByTimeAsync(2000)
    const pane = frame.get('[data-testid="subsession-page"]')
    expect(call.mock.calls).toEqual([viewRead(item.id), childRead])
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
    expect(pane.find('[data-testid="subsession-intro"]').exists()).toBe(false)
    expect(pane.text()).not.toContain('Declared intro')

    // The final tool result may arrive after the recording has stopped.
    call.mockResolvedValueOnce(named('Task', [], metadata('Final')))
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item, toolSummary: true }], { bindingEpoch: 5, actions: { workerTranscript: true } }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(call.mock.calls).toEqual([viewRead(item.id), childRead, viewRead(item.id)])
    expect(pane.get('[data-recording]').text()).toBe(formatted)
    expect(pane.text()).not.toMatch(/Declared intro|Wrong task|Card summary/)
    expect(header().text()).toContain('Final metadata')
    expect(pane.text().match(/Final metadata/g)).toHaveLength(1)
    expect(pane.text()).not.toContain('Declared metadata')
    expect(pane.find('[data-testid="subsession-intro"]').exists()).toBe(false)
    expect(pane.text()).not.toContain('Final intro')
    expect(pane.find('[data-testid="subsession-incomplete"]').exists()).toBe(incomplete)
    if (incomplete) {
      expect(pane.text()).toContain('recording file is missing')
      expect(pane.text()).toContain('read failed <script>')
      expect(pane.find('script').exists()).toBe(false)
    }
    frame.unmount()
    card.unmount()
  })

  it('keeps the intro and parent on a failed recording read; only the raw button loads chunks', async () => {
    const { card, item, call } = show('detail', taskDisplay(), true)
    call.mockResolvedValueOnce(named('Child', [{ kind: 'output', text: 'Child report' }], recording('Explanation')))
      .mockRejectedValueOnce(new MoguError('unavailable', 'unsupported', { reason: 'unsupported' }))
      .mockResolvedValueOnce(chunk({ ...item, toolSummary: false, text: 'full output' }, 3))
    expect(call).not.toHaveBeenCalled()
    await card.get('[data-tool-view-key]').trigger('click')
    const frame = mount(InspectorFrame)
    await flush(10)
    expect(call.mock.calls).toEqual([viewRead('detail')])
    await frame.get('[data-testid="tool-transcript"]').trigger('click')
    await flush()
    expect(frame.get('[data-testid="subsession-intro"]').text()).toBe('Explanation')
    expect(frame.get('[data-testid="subsession-reason"]').text()).toContain('not supported')
    await frame.get('[data-testid="inspector-back"]').trigger('click')
    expect(frame.get('pre').text()).toBe('Child report')
    await card.get('[data-testid="tool-view"]').trigger('click')
    await flush(15)
    expect(frame.get('[data-testid="tool-detail-output"]').text()).toBe('full output')
    expect(call.mock.calls).toEqual([viewRead('detail'), childRead,
      [Methods.SessionItemChunk, { session: 's', revision: 3, index: 0, offset: 0 }]])
    frame.unmount()
    card.unmount()
  })

  it('loads intro on explicit open, polls by task then pinned id, and retires when the display disappears', async () => {
    vi.useFakeTimers()
    const { card, item, call, tab } = show('child', taskDisplay(), true)
    expect(call).not.toHaveBeenCalled()
    const full = (title: string) => named('Child', [], {
      ...recording(title), intro: [{ kind: 'markdown', text: '**' + title + '**' }],
    })
    call.mockResolvedValueOnce(full('Intro'))
      .mockResolvedValueOnce({ id: 'child-id', revision: 4, items: [{ id: 'msg', role: 'assistant', text: 'hello' }], busy: true, ended: false })
      .mockResolvedValueOnce(full('Updated intro'))
      .mockResolvedValueOnce({ id: 'child-id', revision: 4, unchanged: true, busy: true, ended: false })
    await card.get('li button').trigger('click')
    const pane = mount(InspectorFrame)
    await flush(10)
    await pane.get('[data-testid="tool-transcript"]').trigger('click')
    await flush()
    expect(call.mock.calls).toEqual([viewRead('child'), childRead])
    expect(pane.get('.font-bold').text()).toBe('Intro')
    expect(pane.get('[data-recording]').text()).toBe('hello')
    const log = pane.get('[data-recording]').element
    expect(pane.find('summary').exists()).toBe(false)
    tab.snapshot = markRaw(snapshot('s', 4, [{ ...item }], { bindingEpoch: 5, actions: { workerTranscript: true } }))
    await vi.advanceTimersByTimeAsync(500)
    expect(pane.get('[data-recording]').element).toBe(log)
    expect(pane.get('[data-testid="subsession-intro"] .font-bold').text()).toBe('Updated intro')
    expect(call.mock.calls).toEqual([viewRead('child'), childRead, viewRead('child'),
      [Methods.SessionWorkerTranscript, { session: 's', bindingEpoch: 5, id: 'child-id', revision: 4 }]])
    tab.snapshot = markRaw(snapshot('s', 5, [{ ...item, display: undefined }], { bindingEpoch: 5, actions: { workerTranscript: true } }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(call).toHaveBeenCalledTimes(4)
    expect(ui.inspector).toHaveLength(0)
    expect(pane.find('[data-testid="subsession-page"]').exists()).toBe(false)
    pane.unmount()
    card.unmount()
  })
})
