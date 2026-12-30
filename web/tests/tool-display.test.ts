import { afterEach, describe, expect, it, vi } from 'vitest'
import { markRaw } from 'vue'
import { mount } from '@vue/test-utils'
import InspectorFrame from '@/features/inspector/InspectorFrame.vue'
import { toolRowKey } from '@/ui/ToolFrame.vue'
import FileCard from '@/features/tools/FileCard.vue'
import { resolveToolCard } from '@/features/tools/resolve'
import { language } from '@/lib/i18n'
import { inspectBlocks } from '@/features/plugins/cards'
import DisplayBlocks from '@/features/plugins/DisplayBlocks.vue'
import DisplayCard from '@/features/plugins/DisplayCard.vue'
import ToolRow from '@/features/transcript/ToolRow.vue'
import { Methods, type DisplayBlock, type DisplayTab, type Item, type ToolDisplay } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { logText } from '@/lib/format'
import * as uiStore from '@/stores/ui'
import { closeInspector, ui } from '@/stores/ui'
import { flush, info, snapshot } from './helpers'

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

function link(task: number) {
  return { key: String(task), action: { id: 'target-' + task, label: 'Inspect' } }
}

function taskDisplay(): ToolDisplay {
  return { plugin, expanded: true, blocks: [{ kind: 'list', rows: [
    { ...link(42), spans: [{ text: 'Review' }], blocks: [{ kind: 'text', text: 'Card summary' }] },
  ] }] }
}

function named(title: string, blocks: DisplayBlock[]) {
  return { open: { container: 'inspector' as const, title, blocks } }
}

const viewRead = (item: string, task = 42) => [Methods.SessionToolView, { session: 's', bindingEpoch: 5, item, target: 'target-' + task }]

function inspector() {
  const page = ui.inspector.at(-1)!
  return mount(page.component, { props: page.props })
}

describe('resolved tool displays', () => {
  it('overrides even a named card for tool items only; missing display and approvals keep their own renderer', () => {
    const base = { id: 'i', role: 'tool', toolName: 'read' }
    expect(resolveToolCard(base).card).toBe(FileCard)
    expect(resolveToolCard({ ...base, display: { plugin } }).card).toBe(DisplayCard)
    expect(resolveToolCard({ ...base, role: 'toolResult', display: { plugin } }).card).toBe(DisplayCard)
    expect(resolveToolCard({ ...base, role: 'approval', display: { plugin } }).card).toBe(FileCard)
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
    tab.snapshot = markRaw(snapshot('s', 4, [updated], { bindingEpoch: 5 }))
    await flush()
    expect(pane.text()).not.toContain('custom view')
    expect(pane.get('[data-testid="tool-detail-output"]').text()).toBe('native output')
    await pane.findAll('button').find(b => b.text() === 'Arguments')!.trigger('click')
    expect(pane.text()).toContain('native question')
    if (name === 'worker') {
      await pane.findAll('button').find(b => b.text() === 'Details')!.trigger('click')
      expect(pane.text()).toContain('native task') // unmodified details, not an inferred display
    }
    pane.unmount()
    card.unmount()
  })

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
      { action }, { collapsed: true }, { blocks: [{ kind: 'text', text: 'Details' }] },
      { timer: { startedAt: 1000, finishedAt: 2000 } }, { meta: [{ text: '1' }] }, { hint: [{ text: 'note' }] },
    ]) {
      const blocks = [{ kind: 'list', rows: [done, { ...next, ...extra }] }] as DisplayBlock[]
      await card.setProps({ item: { ...item, display: { ...item.display!, blocks } } })
      expect(card.get('li [data-display-marker]').text(), JSON.stringify(extra)).toBe('✓')
    }
    card.unmount()
  })

  it('keeps the selected tab and its open section when another tab is inserted', async () => {
    const tabs: DisplayTab[] = [
      { key: 'summary', title: 'Summary', blocks: [{ kind: 'text', text: 'Overview' }] },
      { key: 'usage', title: 'Usage', blocks: [
        { kind: 'meter', label: 'Budget', percent: 0, resetAt: 0, tone: 'danger' },
        { kind: 'section', key: 'more', label: 'More', collapsed: true, blocks: [
          { kind: 'table', table: [['Name', 'Value'], ['<img>', '100\nsecond line']] },
        ] },
      ] },
    ]
    const blocks = (tabs: DisplayTab[]): DisplayBlock[] => [{ kind: 'tabs', key: 'report', tabs }]
    const w = mount(DisplayBlocks, { props: { blocks: blocks(tabs) } })
    const panel = () => w.get('[role=tabpanel]:not([hidden])')
    expect(panel().text()).toBe('Overview')
    await w.findAll('[role=tab]')[1].trigger('click')
    expect(panel().get('[role=meter]').attributes('aria-valuenow')).toBe('0')
    expect(panel().get('time').attributes('datetime')).toBe(new Date(0).toISOString())
    await panel().get('summary').trigger('click')
    await w.setProps({ blocks: blocks([{ key: 'intro', title: 'Intro', blocks: [] }, ...tabs]) })
    expect(w.get('[aria-selected=true]').text()).toBe('Usage')
    expect((panel().get('details').element as HTMLDetailsElement).open).toBe(true)
    expect(panel().findAll('td').map(cell => cell.text())).toEqual(['<img>', '100\nsecond line'])
    expect(panel().find('img').exists()).toBe(false)
    w.unmount()
  })

  it('rejects malformed display blocks before rendering a summary or command view', () => {
    for (const block of [
      { kind: 'list', rows: null },
      { kind: 'list', rows: [null] },
      { kind: 'list', rows: [{ checked: 'yes' }] },
      { kind: 'list', rows: [{ action: { id: '', label: 'Open' } }] },
      { kind: 'list', rows: [{ key: 'r' }, { key: 'r' }] },
      { kind: 'meter', percent: 101 },
      { kind: 'text', text: 123 },
      { kind: 'unknown' },
    ]) expect(inspectBlocks([block] as unknown as DisplayBlock[]), JSON.stringify(block)).toBe(false)
  })

  it('renders read-only checked rows with collapsible nested blocks', async () => {
    const valid: DisplayBlock[] = [{
      kind: 'list',
      rows: [
        { key: 'done', checked: true, spans: [{ text: 'Finished task' }], meta: [{ text: '1/2' }] },
        { key: 'open', checked: false, spans: [{ text: 'Pending task' }], collapsed: true, blocks: [{ kind: 'text', text: 'Nested note' }] },
      ],
    }]
    expect(inspectBlocks(valid)).toBe(true)
    const w = mount(DisplayBlocks, { props: { blocks: valid } })
    const boxes = w.findAll('[data-testid="plugin-check"]')
    expect(boxes).toHaveLength(2)
    expect(boxes[0].attributes('role')).toBe('checkbox')
    expect(boxes[0].attributes('aria-checked')).toBe('true')
    expect(boxes[0].attributes('aria-disabled')).toBe('true')
    expect(boxes[0].find('.line-through.text-dim').text()).toBe('Finished task')
    expect(boxes[0].find('[aria-hidden] span').exists()).toBe(true)
    expect(boxes[1].attributes('aria-checked')).toBe('false')
    expect(boxes[1].find('.line-through').exists()).toBe(false)
    expect(w.text()).not.toContain('Nested note')
    await w.get('button[data-activity-head]').trigger('click')
    expect(w.text()).toContain('Nested note')
    expect(w.find('li button[role="checkbox"]').exists()).toBe(false)
    w.unmount()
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

  it('demand-loads a summarized raw tool from its original history index', async () => {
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

  it('folds only declared rows in ordinary plugin cards and details, independently', async () => {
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
    tab.snapshot = markRaw(snapshot('s', 4, [next], { bindingEpoch: 5 }))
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
})
