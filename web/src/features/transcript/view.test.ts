// @vitest-environment jsdom
// jsdom: Markdown goes through DOMPurify (see tests/markdown.test.ts).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import { registerToolCard, type ToolCardProps, type Unregister } from '@/ext'
import { language } from '@/lib/i18n'
import { _languagesSettled } from '@/lib/highlight'
import * as uiStore from '@/stores/ui'
import TranscriptView from './TranscriptView.vue'
import TurnView from './TurnView.vue'
import SystemView from './SystemView.vue'
import ThinkingBlock from './ThinkingBlock.vue'
import OtherView from './OtherView.vue'
import { buildBlocks, type TurnBlock } from './blocks'
import { markdownStats } from '@/ui/markdownView'

const { ui } = uiStore

// A stand-in tool card: the real ones belong to the tools feature.
const Stub = defineComponent({
  props: ['item', 'tab', 'session', 'readonly'],
  setup(p: ToolCardProps) {
    return () => h('div', { 'data-stub': p.item.id, 'data-tool-name': p.item.toolName }, p.item.text ?? '')
  },
})

let undo: Unregister[] = []
let wrapper: VueWrapper | undefined
beforeEach(() => {
  language.value = 'en'
  undo.push(registerToolCard('*', { card: Stub }))
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  undo.forEach((u) => u())
  undo = []
  ui.layers.splice(0)
})

function view(items: Item[], readonly = true) {
  wrapper = mount(TranscriptView, { props: { items, readonly, session: '' }, attachTo: document.body })
  return wrapper
}

const XSS = '<script>alert(1)</script> <img src=x onerror=alert(1)> [x](javascript:alert(1)) <a href="javascript:alert(2)">y</a>'

describe('TranscriptView', () => {
  it('does not let a tail update override the restored reading position on session switch', async () => {
    const items: Item[] = [{ id: 'a', role: 'user', text: 'First session' }]
    const w = view(items)
    const box = w.get('[data-testid="transcript"]')
    const el = box.element as HTMLElement
    Object.defineProperties(el, { clientHeight: { value: 500 }, scrollHeight: { value: 1000 } })
    await box.trigger('wheel', { deltaY: -200 })
    el.scrollTop = 300
    await box.trigger('scroll')
    expect(w.find('[data-testid="latest"]').exists()).toBe(true)

    await w.setProps({ session: 'other', items: [{ id: 'b', role: 'user', text: 'Other session' }] })
    await nextTick() // restore after rendering the new rows
    await nextTick() // render the resulting Latest state
    expect(w.find('[data-testid="latest"]').exists()).toBe(false)
    await w.setProps({ session: '', items })
    await nextTick()
    await nextTick()
    expect(el.scrollTop).toBe(300)
    expect(w.find('[data-testid="latest"]').exists()).toBe(true)
  })

  it('keeps following after an early resize without a reader gesture', async () => {
    const w = view([])
    const box = w.get('[data-testid="transcript"]')
    const el = box.element as HTMLElement
    Object.defineProperties(el, { clientHeight: { value: 500 }, scrollHeight: { value: 1000 } })
    const now = vi.spyOn(performance, 'now').mockReturnValue(420)
    try {
      // A resize can leave a one-frame gap before ResizeObserver fires.
      el.scrollTop = 414
      await box.trigger('scroll')
      expect(w.find('[data-testid="latest"]').exists()).toBe(false)
      await box.trigger('pointerdown')
      await box.trigger('scroll')
      expect(w.find('[data-testid="latest"]').exists()).toBe(true)
      await w.get('[data-testid="latest"]').trigger('click')
      el.scrollTop = 414
      await box.trigger('scroll')
      expect(w.find('[data-testid="latest"]').exists()).toBe(false)
    } finally {
      now.mockRestore()
    }
  })

  it.each(['above', 'below'])('keeps the reading line when a fold %s it clamps the scroll offset before resize', async (side) => {
    const w = view([{ id: 'reading', role: 'user', text: 'Reading line' }])
    const box = w.get('[data-testid="transcript"]')
    const el = box.element as HTMLElement
    const content = el.firstElementChild as HTMLElement
    const row = w.get('.mg-row').element
    let height = 1200, line = 640, offset = 615 // 85px from the end
    Object.defineProperty(content, 'offsetHeight', { get: () => height })
    Object.defineProperties(el, {
      clientHeight: { value: 500 },
      scrollHeight: { get: () => height + (parseFloat(content.style.marginBottom) || 0) },
      scrollTop: {
        get: () => Math.min(offset, el.scrollHeight - el.clientHeight),
        set: (top: number) => { offset = Math.min(top, el.scrollHeight - el.clientHeight) },
      },
    })
    vi.spyOn(row, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, line - el.scrollTop, 100, 40))
    await box.trigger('wheel', { deltaY: -85 })
    await box.trigger('scroll')
    expect(row.getBoundingClientRect().top).toBe(25)

    height -= 234
    if (side === 'above') line -= 234
    offset = el.scrollTop // native clamp, not a gesture towards the end
    await box.trigger('scroll')
    await box.trigger('scroll') // queued event for the correction
    expect(row.getBoundingClientRect().top).toBe(25)
    expect(w.find('[data-testid="latest"]').exists()).toBe(true)
    if (side === 'above') {
      expect(el.scrollHeight - el.scrollTop - el.clientHeight).toBe(85)
      el.scrollTop = el.scrollHeight
      await box.trigger('scroll')
    } else {
      await w.get('[data-testid="latest"]').trigger('click')
    }
    expect(w.find('[data-testid="latest"]').exists()).toBe(false)
    expect(el.scrollTop).toBe(height - el.clientHeight)
  })

  it('shows your text as written and model text as sanitized Markdown', () => {
    const w = view([
      { id: 'u1/0', role: 'user', text: 'run **this** ' + XSS },
      { id: 'a1/0', role: 'assistant', text: '# Title\n\n' + XSS + '\n\n```js\nconst a = 1\n```', messageIndex: 2 },
    ])
    const el = w.element as HTMLElement
    const userEl = el.querySelector('[data-role="user"]')!
    expect(userEl.textContent).toContain('run **this** <script>')
    expect(userEl.querySelector('strong')).toBeNull()
    const md = el.querySelector('[data-testid="markdown"]')!
    expect(md.querySelector('h1')?.textContent).toBe('Title')
    expect(el.querySelector('script')).toBeNull()
    expect(el.querySelector('img')).toBeNull()
    expect(el.querySelector('[onerror]')).toBeNull()
    for (const a of Array.from(el.querySelectorAll('a'))) expect(a.getAttribute('href') ?? '').not.toMatch(/^javascript:/i)
    expect(md.querySelector('pre .hljs-keyword')?.textContent).toBe('const')
  })

  it('adds a Copy button to code blocks', async () => {
    const w = view([{ id: 'a/0', role: 'assistant', text: '```\nline one\n```' }])
    await nextTick()
    await nextTick()
    const pre = w.get('pre')
    expect(pre.get('[data-testid="code-copy"]').element.textContent).toBe('Copy')
    expect(pre.get('code').element.textContent).toBe('line one\n')
  })

  it('copies only the source, including indentation, blank lines and the final newline', async () => {
    const copy = vi.spyOn(uiStore, 'copy').mockResolvedValue(undefined)
    const source = 'def greet(name):\n    msg = "Hi " + name\n\n    return msg\n'
    const w = view([{ id: 'copy/0', role: 'assistant', text: '~~~python\n' + source + '~~~' }])
    await nextTick()
    const pre = w.get('pre')
    expect(pre.get('[data-code-bar] span').text()).toBe('python')
    const button = pre.get('button[data-testid="code-copy"]')
    expect(button.text()).toBe('Copy')
    await button.trigger('click')
    expect(copy).toHaveBeenCalledExactlyOnceWith(source)
  })

  it('copies the complete folded code and localizes the toggle without losing expansion', async () => {
    const copy = vi.spyOn(uiStore, 'copy').mockResolvedValue(undefined)
    const source = 'line\n'.repeat(18) + '    hidden\n'
    const w = view([{ id: 'long', role: 'assistant', text: '```\n' + source + '```' }])
    await nextTick()
    const fold = () => w.get('button[data-code-fold]')
    expect(fold().text()).toBe('Show 1 more line')
    expect(w.get('[data-code-bar]').text()).toBe('Copy')
    await w.get('[data-code-copy]').trigger('click')
    expect(copy).toHaveBeenCalledExactlyOnceWith(source)
    await fold().trigger('click')
    language.value = 'zh'
    await nextTick()
    expect(fold().text()).toBe('收起')
    expect(w.findAll('[data-code-fold]')).toHaveLength(1)
    const collapse = w.get('[data-code-bar] [data-code-collapse]')
    expect(collapse.text()).toBe('收起')
    await collapse.trigger('click')
    expect(w.find('[data-code-collapse]').exists()).toBe(false)
    expect(fold().text()).toBe('展开剩余 1行')
    await fold().trigger('click')
    await w.setProps({ session: 'another' })
    expect(fold().attributes('aria-expanded')).toBe('false')
  })

  it('keeps following while wheel and keyboard input scroll the code preview', async () => {
    const w = view([{ id: 'scroll', role: 'assistant', text: '```js\n' + 'const n = 1\n'.repeat(40) + '```' }])
    await nextTick()
    const code = w.get('pre code')
    code.element.scrollTop = 90
    await code.get('.hljs-keyword').trigger('wheel', { deltaY: -40 })
    await code.trigger('keydown', { key: 'ArrowUp' })
    expect(w.find('[data-testid="latest"]').exists()).toBe(false)
    code.element.scrollTop = 0
    await code.trigger('wheel', { deltaY: -40 })
    expect(w.find('[data-testid="latest"]').exists()).toBe(true)
  })

  it('renders finished Markdown once', async () => {
    const items: Item[] = [{ id: 'once/0', role: 'assistant', text: 'cached *text*' }]
    const w = view(items)
    const before = markdownStats.renders
    await w.setProps({ items: [...items, { id: 'u/0', role: 'user', text: 'next' }] })
    await w.setProps({ items: [...items, { id: 'u/0', role: 'user', text: 'next' }, { id: 'u2/0', role: 'user', text: 'more' }] })
    expect(markdownStats.renders).toBe(before)
  })

  it('keeps plain history cached while a new code language loads', async () => {
    const plain = { id: 'plain', role: 'assistant', text: 'existing **reply**' }
    const w = view([plain, { id: 'rare', role: 'assistant', text: '~~~elixir\ndefmodule App do\nend\n~~~' }])
    const before = markdownStats.renders
    await _languagesSettled()
    await nextTick()
    expect(w.get('pre .hljs-keyword').text()).toBe('defmodule')
    await w.setProps({ items: [] })
    await w.setProps({ items: [plain] })
    expect(markdownStats.renders - before).toBe(1)
  })

  it('groups a run of tool calls and folds them', async () => {
    const w = view([
      { id: 'u/0', role: 'user', text: 'go' },
      { id: 'tool:1', role: 'tool', toolName: 'read', messageIndex: 3, hasResult: true, estimatedTokens: 1200 },
      { id: 'tool:2', role: 'tool', toolName: 'bash', messageIndex: 4, hasResult: true, error: true },
      { id: 'tool:3', role: 'tool', toolName: 'read', messageIndex: 5, hasResult: true },
      { id: 'a/0', role: 'assistant', text: 'between', messageIndex: 6 },
      { id: 'tool:4', role: 'tool', toolName: 'read', messageIndex: 7, running: true },
    ])
    const groups = w.findAll('[data-testid="tool-group"]')
    expect(groups.map((g) => g.attributes('data-count'))).toEqual(['3', '1'])
    const header = groups[0].find('[data-testid="tool-group-toggle"]')
    expect(header.text()).toContain('3 calls')
    expect(header.text()).toContain('2 read · 1 bash')
    expect(header.text()).toContain('1 failed')
    expect(header.text()).toContain('≈1.2k')
    // Finished groups start folded; a single call shows its card.
    expect(groups[0].find('[data-stub]').exists()).toBe(false)
    expect(groups[1].find('[data-stub="tool:4"]').exists()).toBe(true)
    await header.trigger('click')
    expect(w.findAll('[data-testid="tool-group"]')[0].findAll('[data-stub]').map((s) => s.attributes('data-stub'))).toEqual(['tool:1', 'tool:2', 'tool:3'])
  })

  it('keeps a running group folded unless it runs an auto-expanded call', () => {
    const w = view([
      { id: 'tool:a', role: 'tool', toolName: 'read', messageIndex: 2, running: true },
      { id: 'tool:b', role: 'tool', toolName: 'bash', messageIndex: 2, hasResult: true },
    ])
    expect(w.findAll('[data-stub]')).toHaveLength(0)
  })

  it('hides thinking and merges the calls it separated when thinking is hidden in Settings', async () => {
    const items: Item[] = [
      { id: 'u/0', role: 'user', text: 'go' },
      { id: 'a/1', role: 'assistant', thinking: 'THINK_ONE', messageIndex: 1 },
      { id: 'tool:1', role: 'tool', toolName: 'read', messageIndex: 1, hasResult: true },
      { id: 'a/2', role: 'assistant', thinking: 'THINK_TWO', messageIndex: 2 },
      { id: 'tool:2', role: 'tool', toolName: 'bash', messageIndex: 2, hasResult: true },
      { id: 'a/3', role: 'assistant', thinking: 'THINK_STREAM', messageIndex: 3, running: true },
    ]
    try {
      const w = view(items)
      expect(w.findAll('[data-role="thinking"]')).toHaveLength(3)
      expect(w.findAll('[data-testid="tool-group"]').map((g) => g.attributes('data-count'))).toEqual(['1', '1'])
      ui.showThinking = false
      await nextTick()
      expect(w.findAll('[data-role="thinking"]')).toHaveLength(0)
      expect(w.text()).not.toContain('THINK_')
      expect(w.text()).not.toContain('Thinking')
      const groups = w.findAll('[data-testid="tool-group"]')
      expect(groups.map((g) => g.attributes('data-count'))).toEqual(['2'])
      expect(groups[0].text()).toContain('2 calls')
      // A turn with nothing visible left takes no room.
      const only = view([{ id: 'u/1', role: 'user', text: 'hi' }, { id: 'a/9', role: 'assistant', thinking: 'only thinking', running: true }])
      expect(only.find('[data-role="assistant"]').exists()).toBe(false)
      ui.showThinking = true
      await nextTick()
      expect(only.find('[data-role="thinking"]').exists()).toBe(true)
    } finally {
      ui.showThinking = true
    }
  })

  it('updates the latest matching stats without replacing the turn', async () => {
    const block = buildBlocks([
      { id: 'tool', role: 'tool', toolName: 'read' },
      { id: 'answer', role: 'assistant', text: 'done' },
    ]).blocks[0] as TurnBlock
    const runStats = reactive(new Map([['tool', '2s']]))
    wrapper = mount(TurnView, { props: { block, tab: null, session: 's', readonly: false, runStats } })
    expect(wrapper.get('[data-testid="turn-stats"]').text()).toBe('2s')
    runStats.set('answer', '3s')
    await nextTick()
    expect(wrapper.get('[data-testid="turn-stats"]').text()).toBe('3s')
  })

  it('folds thinking and shows its latest nonblank line while it streams', async () => {
    const thinking = 'first idea\r\nsecond idea\n  \n'
    const w = view([{ id: 'th/0', role: 'assistant', thinking, running: true }])
    expect(w.find('[data-testid="thinking-text"]').exists()).toBe(false)
    expect(w.find('[data-testid="thinking-toggle"]').text()).toContain('second idea')
    expect(w.find('[data-testid="thinking-toggle"]').text()).not.toContain('first idea')
    await w.find('[data-testid="thinking-toggle"]').trigger('click')
    expect(w.get('[data-testid="thinking-text"]').element.textContent).toBe(thinking)
  })

  it('shows images from data and opens them large', async () => {
    const w = view([
      {
        id: 'img/0',
        role: 'user',
        text: 'see',
        images: [
          { data: 'iVBORw0KGgo=', mimeType: 'image/png' },
          { data: 'AAAA', mimeType: 'image/svg+xml' },
        ],
      },
    ])
    const imgs = w.findAll('[data-testid="image-thumb"] img')
    expect(imgs).toHaveLength(1)
    expect(imgs[0].attributes('src')).toBe('data:image/png;base64,iVBORw0KGgo=')
    expect(w.text()).toContain('1 image(s) not shown')
    await w.find('[data-testid="image-thumb"]').trigger('click')
    expect(ui.layers).toHaveLength(1)
    expect(ui.layers[0].props.src).toBe('data:image/png;base64,iVBORw0KGgo=')
  })

  it('summarizes compaction and unfolds the summary', async () => {
    const w = view([
      {
        id: 'c',
        role: 'system',
        text: 'Context compacted — earlier messages retained\n## Goal\nFix the login bug\nmore',
        compaction: { beforeTokens: 12000, afterTokens: 3000 },
      },
    ])
    const toggle = w.find('[data-testid="summary-toggle"]')
    expect(toggle.text()).toContain('Context compacted')
    expect(toggle.text()).toContain('12k → 3k')
    expect(toggle.text()).toContain('Fix the login bug')
    await toggle.trigger('click')
    expect(w.find('[data-testid="summary-text"] h2')?.text()).toBe('Goal')
  })

  it('marks errors and unknown roles', () => {
    const w = view([
      { id: 'e/error', role: 'assistant', text: 'rate limited', error: true },
      { id: 'x', role: 'custom', text: '<b>plain</b>' },
    ])
    expect(w.find('[data-role="error"]').text()).toContain('Response ended with an error')
    expect(w.find('[data-role="error"]').text()).toContain('rate limited')
    expect(w.find('[data-role="custom"]').text()).toContain('<b>plain</b>')
    expect(w.find('[data-role="custom"] b').exists()).toBe(false)
  })

  it('follows the language', async () => {
    const w = view([
      { id: 'tool:a', role: 'tool', toolName: 'read', messageIndex: 2, hasResult: true },
      { id: 'tool:b', role: 'tool', toolName: 'read', messageIndex: 2, hasResult: true },
    ])
    language.value = 'zh'
    await nextTick()
    expect(w.find('[data-testid="tool-group-toggle"]').text()).toContain('2 次调用')
  })

  it('passes the exact absolute item index of its last text reply to MessageActions', () => {
    const block = buildBlocks([
      { id: 't0', role: 'thinking', text: 'plan' },
      { id: 'r1', role: 'assistant', text: 'first' },
      { id: 'c1', role: 'tool', toolName: 'read', hasResult: true },
      { id: 'r2', role: 'assistant', text: 'second' },
      { id: 'c2', role: 'tool', toolName: 'bash', hasResult: true },
    ], undefined, { thinking: true, itemBase: 40 }).blocks[0] as TurnBlock
    const ActionsStub = defineComponent({
      props: ['item', 'index'],
      setup: props => () => h('div', { 'data-testid': 'actions-stub', 'data-id': props.item.id, 'data-index': String(props.index) }),
    })
    wrapper = mount(TurnView, {
      props: { block, tab: null, session: 's', readonly: true },
      global: { stubs: { TurnPart: true, MessageActions: ActionsStub } },
    })
    const stub = wrapper.get('[data-testid="actions-stub"]')
    expect([stub.attributes('data-id'), stub.attributes('data-index')]).toEqual(['r2', '43'])
  })

  it('scopes SystemView folds per session and sanitizes ANSI/BiDi in ThinkingBlock and OtherView', async () => {
    const dirty = '\x1b[31mred\x1b[0m\u202ebidi'
    const sysBlock = { kind: 'system' as const, key: 'system:@0', index: 0, item: { id: 'sys0', role: 'system', text: 'Context compacted\nDetails' } }
    const sysA = mount(SystemView, { props: { block: sysBlock, scope: 'sess-a\0' } })
    const sysB = mount(SystemView, { props: { block: sysBlock, scope: 'sess-b\0' } })
    const thinking = mount(ThinkingBlock, { props: { part: { kind: 'thinking', key: 'th', index: 0, text: dirty, running: false }, scope: 'san:' } })
    const other = mount(OtherView, { props: { block: { kind: 'other', key: 'o', index: 0, item: { id: 'o1', role: '\x1b[32mcustom', text: dirty } } } })
    try {
      await sysA.get('[data-testid="summary-toggle"]').trigger('click')
      expect(sysA.find('[data-testid="summary-text"]').exists()).toBe(true)
      expect(sysB.find('[data-testid="summary-text"]').exists()).toBe(false)
      await thinking.get('[data-testid="thinking-toggle"]').trigger('click')
      expect(thinking.get('[data-testid="thinking-text"]').text()).toBe('redbidi')
      expect(other.text()).toContain('custom')
      expect(other.text()).toContain('redbidi')
      expect(other.text()).not.toMatch(/[\x1b\u202e]/)
    } finally {
      for (const w of [sysA, sysB, thinking, other]) w.unmount()
    }
  })
})
