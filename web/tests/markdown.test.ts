// @vitest-environment jsdom
// jsdom: happy-dom mis-parses DOMPurify's input and drops the first element.
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import Markdown from '@/ui/Markdown.vue'
import { addCodeButtons, cachedMarkdown, markdownStats } from '@/ui/markdownView'
import { _languagesSettled } from '@/lib/highlight'
import { renderMarkdown } from '@/lib/markdown'

function dom(html: string) {
  const d = document.createElement('div')
  d.innerHTML = html
  return d
}

describe('streaming Markdown', () => {
  it('folds long blocks independently and keeps their controls through streaming and completion', async () => {
    const preview = 'const x = 1\n'.repeat(18)
    const long = '```js\n' + preview + 'const y = 2\n'
    const text = '```\n' + preview + '```\n\n' + long + '```\n\n' + long
    const w = mount(Markdown, { props: { id: 'one', text, streaming: true } })
    await nextTick()
    const toggles = () => w.findAll('button[data-code-fold]')
    expect(toggles()).toHaveLength(2)
    expect(w.findAll('pre > code + button[data-code-fold]')).toHaveLength(2)
    expect(w.find('[data-code-bar] [data-code-collapse]').exists()).toBe(false)
    const blocks = w.findAll('pre code')
    expect(blocks[0].attributes('tabindex')).toBeUndefined()
    expect(blocks[1].attributes('tabindex')).toBe('0')
    expect(blocks[1].element.textContent).toBe(preview + 'const y = 2\n')
    expect(blocks[1].findAll('.hljs-keyword')).toHaveLength(19)
    const fold = toggles()[1].element
    expect(toggles()[1].text()).toBe('Show 1 more line')
    await w.setProps({ text: text + '\nmore' })
    await vi.waitFor(() => expect(toggles()[1].text()).toBe('Show 3 more lines'))
    expect(toggles()[1].element).toBe(fold)
    await toggles()[1].trigger('click')
    expect(w.findAll('pre code')[2].element).toBe(blocks[2].element)
    expect(blocks[2].attributes('tabindex')).toBeUndefined()
    const states = () => toggles().map(b => b.attributes('aria-expanded'))
    expect(states()).toEqual(['false', 'true'])
    const collapse = w.get('[data-code-collapse]').element
    await w.setProps({ text: text + '\nmore\nlast\n```' })
    await vi.waitFor(() => expect(w.text()).toContain('last'))
    expect(w.get('[data-code-collapse]').element).toBe(collapse)
    expect(states()).toEqual(['false', 'true'])
    await w.setProps({ streaming: false, text: text + '\nmore\nlast\n```\n\nDone' })
    expect(w.get('p:last-child').text()).toBe('Done')
    expect(toggles()[1].element).toBe(fold)
    expect(w.get('[data-code-collapse]').element).toBe(collapse)
    expect(states()).toEqual(['false', 'true'])
    await toggles()[1].trigger('click')
    expect(toggles()[1].text()).toBe('Show 4 more lines')
    expect(states()).toEqual(['false', 'false'])
    await toggles()[0].trigger('click')
    expect(w.findAll('[data-code-bar] [data-code-collapse]')).toHaveLength(1)
    await w.setProps({ id: 'two' })
    expect(w.find('[data-code-collapse]').exists()).toBe(false)
    expect(states()).toEqual(['false', 'false'])
    w.unmount()
  })

  it('keeps the same fold when a nested fence grows without adding a line', async () => {
    const text = '> ~~~\n' + '> line\n'.repeat(18) + '> part'
    const w = mount(Markdown, { props: { text, streaming: true } })
    try {
      await nextTick()
      const fold = w.get('[data-code-fold]').element
      await w.setProps({ text: text + 'ial' })
      await vi.waitFor(() => expect(w.get('pre code').text()).toMatch(/partial$/))
      expect(w.get('[data-code-fold]').element).toBe(fold)
      expect(fold.textContent).toBe('Show 1 more line')
      await w.get('[data-code-fold]').trigger('click')
      expect(fold.getAttribute('aria-expanded')).toBe('true')
    } finally {
      w.unmount()
    }
  })

  it.each([false, true])('matches full rendering after random appends (previewFiles=%s)', async (previewFiles) => {
    const samples = [
      '# 标题\r\n\r\nfirst **bold**\n#not a heading\n---\n\n~~deleted~~\0🐈',
      '- [x] done\n- [ ] tight\n\n- loose\n\n  more\n  1. nested\n  2. second\n\n> a\n>\n> - b\ncontinued',
      'head\n\n| a | b |\n|---|:---:|\n| a\\|b | `x` |\n\n    indented\n\n    more',
      '```js\nconst x = 1\n```\n\n> ~~~\n> a\n> ~~~\n\n~~~html\n<img onerror=x>\n\n# inside',
      'see [ref][n] and [^foot]\n\nbody\n\n[n]: https://example.org\n  "title"\n\n[^foot]: note',
      '![a](https://img.test/x.png)\n\n`./f.png` [view](./file.html) https://example.org\n\n[local][p]\n\n[p]: ./a.png',
      '<script>alert(1)</script>\n\n<img src=x onerror=x> [bad](javascript:alert(1))\n\n![x](data:text/html,x) <svg onload=x>',
    ]
    vi.useFakeTimers()
    const w = mount(Markdown, { props: { text: '', streaming: true, previewFiles } })
    const root = w.get('.md').element
    let seed = 42
    try {
      for (const sample of samples) {
        const source = 'start\n\n' + sample + '\n\ntail'
        for (let end = 0; end < source.length;) {
          seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0
          end += 1 + seed % 12
          const text = source.slice(0, end)
          await w.setProps({ text })
          await vi.advanceTimersByTimeAsync(300)
          const full = dom(renderMarkdown(text, previewFiles))
          addCodeButtons(full)
          expect(root.innerHTML, text).toBe(full.innerHTML)
          expect(root.querySelector('script, img, svg, [onerror], [onload], [href^="javascript:"]')).toBeNull()
        }
      }
    } finally {
      w.unmount()
      vi.useRealTimers()
    }
  })

  it('invalidates the prefix for lazy highlighting, preview mode and non-append edits', async () => {
    vi.useFakeTimers()
    const text = '~~~elixir\ndefmodule App do\nend\n~~~\n\nfoo.png\n\ntail'
    const w = mount(Markdown, { props: { text, streaming: true } })
    try {
      await nextTick()
      await _languagesSettled()
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('pre .hljs-keyword').text()).toBe('defmodule')
      expect(w.find('[data-testid="file-preview-link"]').exists()).toBe(false)
      await w.setProps({ previewFiles: true })
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('[data-testid="file-preview-link"]').text()).toBe('foo.png')
      await w.setProps({ text: text.replace('foo.png', 'bar.jpg') })
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('[data-testid="file-preview-link"]').text()).toBe('bar.jpg')
      await w.setProps({ text: 'pending' })
      await w.setProps({ text: '', streaming: false })
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('.md').element.childNodes).toHaveLength(0)
    } finally {
      w.unmount()
      vi.useRealTimers()
    }
  })

  it('retains finished blocks and their controls until the stream settles', async () => {
    vi.useFakeTimers()
    const text = 'See ./foo.png\n\n```js\nconst a = 1\n```\n\ntail'
    const w = mount(Markdown, { props: { text, id: 'stream', previewFiles: true, streaming: true } })
    try {
      await nextTick()
      const link = w.get('[data-testid="file-preview-link"]').element
      const copy = w.get('[data-code-copy]').element
      await w.setProps({ text: text + ' more' })
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('p:last-child').text()).toBe('tail more')
      expect(w.get('[data-testid="file-preview-link"]').element).toBe(link)
      expect(w.get('[data-code-copy]').element).toBe(copy)
      await w.get('[data-testid="file-preview-link"]').trigger('click')
      expect(w.emitted('preview-file')).toEqual([['foo.png']])
      await w.setProps({ text: text + ' final', streaming: false })
      await vi.advanceTimersByTimeAsync(300)
      expect(w.get('p:last-child').text()).toBe('tail final')
      expect(w.findAll('[data-code-copy]')).toHaveLength(1)
    } finally {
      w.unmount()
      vi.useRealTimers()
    }
  })
})

it('evicts least recently used Markdown by size before hitting the entry limit', () => {
  // Eight 2 MiB sources with no rendered output fill the 16 MiB budget.
  const source = ' '.repeat(1024 * 1024)
  for (let i = 0; i < 8; i++) cachedMarkdown('budget-' + i, source)
  const before = markdownStats.renders
  cachedMarkdown('budget-0', source)
  cachedMarkdown('budget-8', source)
  cachedMarkdown('budget-0', source)
  expect(markdownStats.renders - before).toBe(1)
  cachedMarkdown('budget-1', source)
  expect(markdownStats.renders - before).toBe(2)
})

describe('renderMarkdown', () => {
  it('escapes raw HTML', () => {
    const html = renderMarkdown('hi <script>alert(1)</script> <img src=x onerror=alert(1)>')
    const d = dom(html)
    expect(d.querySelector('script')).toBeNull()
    expect(d.querySelector('img')).toBeNull()
    expect(d.querySelector('[onerror]')).toBeNull()
    expect(html).not.toMatch(/<script/i)
    expect(d.textContent).toContain('<script>')
  })

  it('drops javascript: and data: links', () => {
    const d = dom(renderMarkdown('[x](javascript:alert(1)) [y](data:text/html,hi) [z](JaVaScRiPt:alert(1))'))
    expect(d.querySelectorAll('a').length).toBe(0)
    expect(d.querySelector('[href]')).toBeNull()
    // A link whose text is a safe URL keeps it; the unsafe target never becomes an href.
    const raw = dom(renderMarkdown('<a href="javascript:alert(1)">x</a>'))
    expect(raw.querySelector('a')).toBeNull()
  })

  it('opens http links in a new tab without referrer', () => {
    const a = dom(renderMarkdown('[site](https://example.com/a)')).querySelector('a')!
    expect(a.getAttribute('href')).toBe('https://example.com/a')
    expect(a.getAttribute('target')).toBe('_blank')
    expect(a.getAttribute('rel')).toBe('noopener noreferrer')
  })

  it('never loads images', () => {
    const d = dom(renderMarkdown('![pic](https://tracker.example/p.png) ![x](javascript:alert(1))'))
    expect(d.querySelector('img')).toBeNull()
    expect(d.querySelector('a')?.getAttribute('href')).toBe('https://tracker.example/p.png')
  })

  it('highlights code without allowing markup inside', () => {
    const d = dom(renderMarkdown('```html\n<b onclick="x()">hi</b>\n```'))
    expect(d.querySelector('pre code')).not.toBeNull()
    expect(d.querySelector('b')).toBeNull()
    expect(d.querySelector('[onclick]')).toBeNull()
  })

  it('keeps ordinary markdown', () => {
    const d = dom(renderMarkdown('# T\n\n- a\n- **b**\n\n| x | y |\n|---|---|\n| 1 | 2 |'))
    expect(d.querySelector('h1')?.textContent).toBe('T')
    expect(d.querySelectorAll('li').length).toBe(2)
    expect(d.querySelector('strong')?.textContent).toBe('b')
    expect(d.querySelector('table')).not.toBeNull()
  })

  it('draws task list markers without form controls', () => {
    const d = dom(renderMarkdown('- [ ] todo\n- [x] done\n- plain [ ] text\n\n[ ] not a list'))
    const items = [...d.querySelectorAll('li')]
    expect(items.map((li) => li.className)).toEqual(['md-task-item', 'md-task-item', ''])
    expect(items[0].querySelector('.md-task:not(.md-task-done)')).not.toBeNull()
    expect(items[1].querySelector('.md-task.md-task-done')).not.toBeNull()
    expect(items.map((li) => li.textContent)).toEqual(['todo', 'done', 'plain [ ] text'])
    expect(d.querySelector('input')).toBeNull()
    expect(d.querySelector('p:not(li p)')?.textContent).toBe('[ ] not a list')
    // Raw markup typed as a task stays text.
    const raw = dom(renderMarkdown('- [ ] <span class="md-task">x</span>'))
    expect(raw.querySelectorAll('.md-task').length).toBe(1)
  })
})
