// @vitest-environment jsdom
// jsdom: highlighted code goes through DOMPurify (see tests/markdown.test.ts).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { defineComponent, h, provide, reactive, type Component } from 'vue'
import type { Item } from '@/protocol/types'
import { resolveToolCard } from './resolve'
import { toolRowKey } from '@/ui/ToolFrame.vue'
import { language } from '@/lib/i18n'
import { closeInspector, ui } from '@/stores/ui'
import GenericToolDetail from './GenericToolDetail.vue'
import OutputView from './OutputView.vue'
import { _languagesSettled, languageVersion } from '@/lib/highlight'

beforeEach(() => {
  language.value = 'en'
})
afterEach(() => closeInspector())
enableAutoUnmount(afterEach)

function card(item: Item) {
  const spec = resolveToolCard(item)!
  return mount(spec.card as Component, { props: { item, tab: null, session: '', readonly: true }, attachTo: document.body })
}

const XSS = '<img src=x onerror=alert(1)><script>alert(1)</script>'

describe('built-in tool cards', () => {
  it('bash: folded to one line; unfolded, the command and the last lines', async () => {
    const out = Array.from({ length: 300 }, (_, i) => 'BIG_LINE_' + (i + 1)).join('\n')
    const w = card({ id: 'tool:b', role: 'tool', toolName: 'bash', arguments: { command: 'make test ' + XSS }, text: out, hasResult: true })
    expect(w.attributes('data-status')).toBe('done')
    expect(w.attributes('data-open')).toBe('false')
    expect(w.find('[data-testid="tool-toggle"]').text()).toContain('make test <img')
    expect(w.find('[data-testid="tool-body"]').exists()).toBe(false)
    expect(w.text()).not.toContain('BIG_LINE')
    expect(w.text()).toContain('300 lines')
    expect(w.element.querySelector('img, script')).toBeNull()
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    const body = w.find('[data-testid="tool-body"]').text()
    expect(body).toContain('make test <img')
    expect(body).toContain('BIG_LINE_300')
    expect(body).not.toContain('BIG_LINE_294')
    expect(body).toContain('294 more lines')
  })

  it('bash: a huge single line is cut in the preview, whole on the details page', async () => {
    // 1 MiB with no newline, ending in a character outside the BMP.
    const line = 'x'.repeat(1 << 20) + 'END😀'
    const item: Item = { id: 'tool:wide', role: 'tool', toolName: 'bash', arguments: { command: 'cat min.json' }, text: 'first\n' + line, hasResult: true }
    const w = card(item)
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    const pre = w.find('[data-testid="tool-output"] pre').text()
    expect(pre.length).toBeLessThan(9000)
    expect(pre.startsWith('first\n…')).toBe(true)
    expect(pre.endsWith('END😀')).toBe(true)
    expect(pre).not.toMatch(/[\uD800-\uDFFF]/u)
    await w.find('[data-testid="tool-view"]').trigger('click')
    const page = mount(ui.inspector[0].component, { props: ui.inspector[0].props })
    expect(page.find('[data-testid="tool-detail-output"]').text()).toBe('first\n' + line)
  })

  it('bash: running and failed calls', () => {
    expect(card({ id: 'tool:r', role: 'tool', toolName: 'bash', arguments: { command: 'sleep 9' }, running: true }).attributes('data-status')).toBe('running')
    const failed = card({ id: 'tool:f', role: 'tool', toolName: 'bash', arguments: { command: 'false' }, text: 'boom', hasResult: true, error: true, details: { exitCode: 2 } })
    expect(failed.attributes('data-status')).toBe('error')
    expect(failed.text()).toContain('exit 2')
    // Folded, a failure is still plain to see.
    expect(failed.attributes('data-open')).toBe('false')
    expect(failed.find('[data-testid="tool-failed"]').text()).toBe('Failed')
    expect(failed.classes().join(' ')).toContain('border-danger')
    const interrupted = card({ id: 'tool:i', role: 'tool', toolName: 'bash', arguments: { command: 'x' } })
    expect(interrupted.attributes('data-status')).toBe('interrupted')
  })

  it('read: path and range; unfolded, the first lines highlighted', async () => {
    const w = card({
      id: 'tool:read',
      role: 'tool',
      toolName: 'read',
      arguments: { path: 'src/main.go', offset: 10, limit: 2 },
      text: 'func main() {}\nvar x = 1\n\n[Showing lines 10-11 of 99. Use offset=12 to continue.]',
      hasResult: true,
    })
    expect(w.text()).toContain('src/main.go')
    expect(w.text()).toContain('L10–11')
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    const code = w.find('[data-testid="code-view"]')
    expect(code.find('pre').text()).toBe('10\n11')
    expect(code.element.querySelector('.hljs-keyword')?.textContent).toBe('func')
  })

  it('read: a long file shows its first 8 lines and how many follow', async () => {
    const text = Array.from({ length: 30 }, (_, i) => 'line ' + (i + 1)).join('\n')
    const w = card({ id: 'tool:read2', role: 'tool', toolName: 'read', arguments: { path: 'a.txt' }, text, hasResult: true })
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    const body = w.find('[data-testid="tool-body"]').text()
    expect(body).toContain('line 8')
    expect(body).not.toContain('line 9')
    expect(w.find('[data-testid="more-lines"]').text()).toContain('22 more lines')
  })

  it('edit: recorded diff, else a labelled preview', async () => {
    const rec = card({ id: 'tool:e1', role: 'tool', toolName: 'edit', arguments: { path: 'a.ts' }, details: { diff: ' 1 keep\n-2 old\n+2 new\n+3 more' }, hasResult: true })
    expect(rec.text()).toContain('+2 −1')
    await rec.find('[data-testid="tool-toggle"]').trigger('click')
    const rows = rec.findAll('[data-testid="diff-view"] [data-kind]')
    expect(rows.map((r) => r.attributes('data-kind'))).toEqual([' ', '-', '+', '+'])
    expect(rec.find('[data-testid="diff-preview-note"]').exists()).toBe(false)

    const prev = card({ id: 'tool:e2', role: 'tool', toolName: 'edit', arguments: { path: 'b.ts', oldText: 'a\nb', newText: 'a\nc' }, hasResult: true })
    await prev.find('[data-testid="tool-toggle"]').trigger('click')
    expect(prev.find('[data-testid="diff-preview-note"]').text()).toContain('not a recorded diff')
    expect(prev.findAll('[data-kind="-"]').map((r) => r.text())).toEqual(['-b'])

    // A long change: only its first 8 rows.
    const diff = Array.from({ length: 20 }, (_, i) => '+' + (i + 1) + ' added ' + i).join('\n')
    const long = card({ id: 'tool:e4', role: 'tool', toolName: 'edit', arguments: { path: 'l.ts' }, details: { diff }, hasResult: true })
    await long.find('[data-testid="tool-toggle"]').trigger('click')
    expect(long.findAll('[data-testid="diff-view"] [data-kind]')).toHaveLength(8)
    expect(long.find('[data-testid="more-lines"]').text()).toContain('12 more lines')
  })

  it('edit: a large generated change still shows counts and the first eight rows', async () => {
    // Large enough to exceed the argument limit even in a Vitest worker.
    const added = 600_000
    const args = { path: 'generated.txt', oldText: 'old\nend', newText: 'x\n'.repeat(added) }
    const w = card({ id: 'tool:large-edit', role: 'tool', toolName: 'edit', arguments: args, hasResult: true })
    expect(w.text()).toContain('+' + added + ' −2')
    await w.get('[data-testid="tool-toggle"]').trigger('click')
    expect(w.findAll('[data-kind]').map(r => r.text())).toEqual(['-old', '-end', '+x', '+x', '+x', '+x', '+x', '+x'])
    expect(w.get('[data-testid="more-lines"]').text()).toContain((added + 2 - 8) + ' more lines')
  })

  it('edit: a failed call shows the error, not a change', async () => {
    const w = card({ id: 'tool:e3', role: 'tool', toolName: 'edit', arguments: { path: 'c.ts', oldText: 'a', newText: 'b' }, text: 'Could not find the text', hasResult: true, error: true })
    expect(w.find('[data-testid="tool-failed"]').exists()).toBe(true)
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    expect(w.find('[data-testid="tool-body"]').text()).toContain('Could not find the text')
    expect(w.find('[data-testid="diff-view"]').exists()).toBe(false)
  })

  it('write: the new content', async () => {
    const w = card({ id: 'tool:w', role: 'tool', toolName: 'write', arguments: { path: 'n.py', content: 'def f():\n  pass\n' }, hasResult: true })
    expect(w.text()).toContain('+2')
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    expect(w.element.querySelector('.hljs-keyword')?.textContent).toBe('def')
  })

  it('codemode: unfolded, its latest calls and the end of its output', async () => {
    const w = card({
      id: 'tool:c',
      role: 'tool',
      toolName: 'codemode',
      arguments: { code: '// plan\nconst r = await tools.read({path:"x"})' },
      details: { calls: [{ name: 'read', args: '{"path":"x"}', status: 'ok', durationMs: 1500 }] },
      text: 'Script completed\nWall time 2.0 seconds\nOutput:\nRESULT',
      hasResult: true,
    })
    expect(w.find('[data-testid="tool-toggle"]').text()).toContain('const r = await')
    expect(w.text()).toContain('1 calls · 2.0s')
    expect(w.find('[data-testid="call-list"]').exists()).toBe(false)
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    expect(w.find('[data-testid="call-list"]').text()).toContain('read')
    expect(w.find('[data-testid="tool-output"]').text()).toBe('RESULT')
    expect(w.find('[data-testid="code-view"]').exists()).toBe(false)
  })

  it('codemode in a group shows the script wall time, not nested call metadata or tokens', () => {
    const item: Item = {
      id: 'script-row', role: 'tool', toolName: 'codemode', hasResult: true,
      arguments: { code: 'return await tools.read({})' },
      details: { calls: [{ name: 'read', durationMs: 400 }] },
      text: 'Script completed\nWall time 2.0 seconds\nOutput:\nRESULT',
    }
    const w = mount(resolveToolCard(item)!.card as Component, {
      props: { item, tab: null, session: '', readonly: true },
      global: { provide: { [toolRowKey]: { grouped: true, meta: '≈1k', pin: () => {} } } },
    })
    expect(w.get('[data-testid="tool-head"]').text()).toContain('2.0s')
    expect(w.text()).not.toMatch(/calls|≈1k/)
  })

  it('codemode: preserves names, arguments (including cut previews), status and errors for all calls', async () => {
    const full = JSON.stringify({ tasks: [{ mode: 'review', title: 'Check A', objective: 'o' }, { mode: 'executor', title: 'Fix B', objective: 'p' }] })
    const cut = '{"tasks":[{"mode":"executor","title":"Long one","objective":"' + 'x'.repeat(150) + '…'
    const w = card({
      id: 'tool:cw',
      role: 'tool',
      toolName: 'codemode',
      arguments: { code: 'await tools.worker(...)' },
      details: {
        calls: [
          { name: 'worker', args: full, status: 'ok', durationMs: 61000 },
          { name: 'worker', args: cut, status: 'running' },
          { name: 'worker', args: '{"batchId":"b-1"}', status: 'error', error: 'boom' },
        ],
      },
      text: 'Script completed\nWall time 61.0 seconds\nOutput:\nok',
      hasResult: true,
    })
    expect(w.text()).toContain('3 calls')
    expect(w.text()).not.toContain('3 worker')
    await w.get('[data-testid="tool-toggle"]').trigger('click')
    const rows = w.findAll('[data-testid="call-list"] li')
    expect(rows.map((r) => r.attributes('data-status'))).toEqual(['done', 'running', 'error'])
    expect(rows.map((r) => r.get('[title]').attributes('title'))).toEqual([full, cut, '{"batchId":"b-1"}'])
    expect(rows[0].text()).toContain('worker' + full)
    expect(rows[1].text()).toContain(cut.slice(0, 100))
    expect(rows[2].text()).toContain('{"batchId":"b-1"}')
    expect(rows[2].text()).toContain('boom')
    await w.get('[data-testid="tool-view"]').trigger('click')
    const page = mount(ui.inspector[0].component, { props: ui.inspector[0].props })
    expect(page.findAll('[data-testid="call-list"] li')).toHaveLength(3)
    expect(page.text()).toContain('await tools.worker(...)')
    expect(page.text()).not.toContain('wait for batch')
  })

  it('generic: arguments and output as text', async () => {
    const w = card({ id: 'tool:g', role: 'tool', toolName: 'web_thing', arguments: { query: 'cats ' + XSS }, text: XSS, hasResult: true })
    expect(w.find('[data-testid="tool-toggle"]').text()).toContain('cats <img')
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    expect(w.findAll('[data-testid="tool-output"]').at(-1)!.text()).toContain('<script>')
    expect(w.element.querySelector('img, script')).toBeNull()
  })

  it('View ↗ opens the details page', async () => {
    const item: Item = { id: 'tool:v', role: 'tool', toolName: 'bash', arguments: { command: 'ls' }, text: 'a\nb', hasResult: true }
    const w = card(item)
    await w.find('[data-testid="tool-view"]').trigger('click')
    expect(ui.inspector).toHaveLength(1)
    expect(ui.inspector[0].key).toBe('tool:tool:v')
    expect(ui.inspector[0].title).toBe('bash · ls')
    const page = mount(ui.inspector[0].component, { props: ui.inspector[0].props })
    expect(page.find('[data-testid="tool-detail-output"]').text()).toBe('a\nb')
    expect(page.text()).toContain('Command')
  })

  it('View ↗ in a read-only view opens on top, and in a session replaces the pages', async () => {
    const item: Item = { id: 'tool:n', role: 'tool', toolName: 'bash', arguments: { command: 'ls' }, text: 'a', hasResult: true }
    ui.inspector.push({ key: 'parent:1', title: 'Task', component: GenericToolDetail })
    await card(item).find('[data-testid="tool-view"]').trigger('click')
    expect(ui.inspector.map((p) => p.key)).toEqual(['parent:1', 'tool:tool:n'])
    const spec = resolveToolCard(item)!
    const live = mount(spec.card as Component, { props: { item, tab: { id: 'tab1' } as never, session: 'h1', readonly: false }, attachTo: document.body })
    await live.find('[data-testid="tool-view"]').trigger('click')
    expect(ui.inspector.map((p) => p.key)).toEqual(['tool:tool:n'])
  })

  it('shows the full edit preview and relabels it on a language change', async () => {
    const page = mount(GenericToolDetail, {
      props: { item: { id: 't', role: 'tool', toolName: 'edit', arguments: { path: 'x', oldText: 'a', newText: 'b' }, hasResult: true }, tab: null, session: '', readonly: true },
    })
    expect(page.text()).toContain('preview, not a recorded diff')
    language.value = 'zh'
    await page.vm.$nextTick()
    expect(page.text()).toContain('修改')
    expect(page.findAll('[data-kind]').map((r) => r.attributes('data-kind'))).toEqual(['-', '+'])
  })

  it('renders each fileChange result, preserving whole sources, moves, old patches and real output', async () => {
    const item: Item = {
      id: 'tool:patch', role: 'tool', toolName: 'fileChange', hasResult: true, text: 'Completed · 5 files',
      details: { status: 'completed', summary: true },
      arguments: [
        { path: 'new.md', kind: { type: 'add' }, diff: '+ real content\n12 words\n' },
        { path: 'old.go', kind: { type: 'update', move_path: 'new.go' }, diff: '@@ -5 +5 @@\n-old\n+new\n\nMoved to: new.go' },
        { path: 'gone', kind: { type: 'delete' }, diff: '- content\n\x1b]52;c;unsafe\x07safe\n' },
        { path: 'legacy', diff: '-123 old\n+123 new' },
        { path: XSS, diff: Array(15).fill('+tail').join('\n') },
      ],
    }
    const w = card(item)
    expect(w.text()).toContain('new.md · +4')
    await w.get('[data-testid="tool-toggle"]').trigger('click')
    expect(w.findAll('[data-testid="file-change"]')).toHaveLength(4)
    expect(w.text()).toContain('Changes applied')
    expect(w.text()).toContain('old.go → new.go')
    expect(w.text()).toContain('123 new')
    expect(w.text()).toContain('+ real content')
    expect(w.text()).toContain('- content')
    expect(w.text()).not.toMatch(/unsafe|Moved to:|Completed · 5 files|tail/)
    expect(w.findAll('[data-kind]').map(r => r.attributes('data-kind'))).toEqual(['+', '+', '@', '-', '+', '-', '-', '-', '+'])
    const page = mount(GenericToolDetail, { props: { item, tab: null, session: '', readonly: true } })
    expect(page.findAll('[data-testid="file-change"]')).toHaveLength(5)
    expect(page.findAll('[data-kind]')).toHaveLength(24)
    expect(page.find('[data-testid="tool-detail-output"]').exists()).toBe(false)
    expect(page.element.querySelector('img, script')).toBeNull()
    const declined = { ...item, id: 'tool:rejected', error: true, text: 'explicit error', details: { status: 'declined' } }
    const failed = card(declined)
    await failed.get('[data-testid="tool-toggle"]').trigger('click')
    expect(failed.text()).toContain('Declined')
    expect(failed.text()).toContain('explicit error')
    expect(failed.find('[data-testid="diff-view"]').exists()).toBe(false)
    language.value = 'zh'
    await page.setProps({ item: declined })
    expect(page.text()).toContain('已拒绝')
    expect(page.text()).not.toContain('已应用')
    expect(page.get('[data-testid="tool-detail-output"]').text()).toContain('explicit error')
    expect(page.findAll('[data-kind]')).toHaveLength(24)
  })

  it('shows a deferred live file patch as a preview', async () => {
    const w = card({ id: 'tool:deferred', role: 'tool', toolName: 'fileChange', running: true, arguments: [], details: { deferred: true } })
    await w.get('[data-testid="tool-toggle"]').trigger('click')
    expect(w.text()).toContain('In progress')
    expect(w.text()).toContain('Large patch')
  })

  it('loads rarer languages on demand', async () => {
    const before = languageVersion.value
    const w = card({ id: 'tool:ex', role: 'tool', toolName: 'read', arguments: { path: 'lib/app.ex' }, text: 'defmodule App do\nend', hasResult: true })
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    await _languagesSettled()
    await w.vm.$nextTick()
    expect(languageVersion.value).toBeGreaterThan(before)
    expect(w.element.querySelector('.hljs-keyword')?.textContent).toBe('defmodule')
  })

  it('opens by itself while the group says so; a user choice wins and is kept per tab', async () => {
    const auto = reactive(new Set<string>(['tool:x']))
    const item: Item = { id: 'tool:x', role: 'tool', toolName: 'edit', arguments: { path: 'a', oldText: 'a', newText: 'b' }, running: true }
    const spec = resolveToolCard(item)!
    const host = (fold: (id: string) => boolean, scope: string) => defineComponent({
      setup() {
        provide('mogu:tool-fold', { auto: fold, scope })
        return () => h(spec.card as Component, { item, tab: null, session: 'h', readonly: false })
      },
    })
    const Host = host((id) => auto.has(id), 'tabA|')
    const w = mount(Host)
    expect(w.find('[data-testid="tool-card"]').attributes('data-open')).toBe('true')
    // Folded by hand while it runs: stays folded.
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    expect(w.find('[data-testid="tool-card"]').attributes('data-open')).toBe('false')
    auto.delete('tool:x')
    auto.add('tool:x')
    await w.vm.$nextTick()
    expect(w.find('[data-testid="tool-card"]').attributes('data-open')).toBe('false')
    // Another tab with the same item id has its own choice.
    expect(mount(host(() => true, 'tabB|')).find('[data-testid="tool-card"]').attributes('data-open')).toBe('true')
    // The same tab shows the kept choice; opened by hand, the group's timer cannot fold it.
    const w2 = mount(Host)
    expect(w2.find('[data-testid="tool-card"]').attributes('data-open')).toBe('false')
    await w2.find('[data-testid="tool-toggle"]').trigger('click')
    auto.clear()
    await w2.vm.$nextTick()
    expect(w2.find('[data-testid="tool-card"]').attributes('data-open')).toBe('true')
  })

  it('sanitizes ANSI/BiDi in OutputView and defers GenericToolDetail JSON formatting while still copying collapsed', async () => {
    const dirty = '\x1b[31mred\x1b[0m\u202ebidi'
    const output = mount(OutputView, { props: { text: dirty } })
    const item: Item = { id: 'tool:lazy', role: 'tool', toolName: 'custom', arguments: { query: 'hello', nested: [1, 2, 3] }, details: { count: 42 }, text: dirty, hasResult: true }
    const prevSecure = Object.getOwnPropertyDescriptor(window, 'isSecureContext')
    const prevClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true })
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const stringifySpy = vi.spyOn(JSON, 'stringify')
    const page = mount(GenericToolDetail, { props: { item, tab: null, session: '', readonly: true } })
    const btn = (label: string) => page.findAll('button').filter(b => b.text().includes(label))
    try {
      expect(output.text()).toBe('redbidi')
      expect(page.get('[data-testid="tool-detail-output"]').text()).toBe('redbidi')
      expect(stringifySpy).not.toHaveBeenCalled()
      expect(page.text()).toContain('Arguments')
      expect(page.text()).toContain('Details')
      await btn('Copy').at(-1)!.trigger('click')
      expect(writeText).toHaveBeenCalledWith(JSON.stringify(item.arguments, null, 2))
      stringifySpy.mockClear()
      await btn('Arguments')[0].trigger('click')
      await btn('Details')[0].trigger('click')
      expect(stringifySpy).toHaveBeenCalledTimes(2)
      expect(page.text()).toContain('"query": "hello"')
      expect(page.text()).toContain('"count": 42')
    } finally {
      stringifySpy.mockRestore()
      if (prevSecure) Object.defineProperty(window, 'isSecureContext', prevSecure)
      if (prevClipboard) Object.defineProperty(navigator, 'clipboard', prevClipboard)
    }
  })
})
