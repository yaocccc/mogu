// @vitest-environment jsdom
// jsdom: happy-dom mis-parses DOMPurify's input and drops the first element.
import { describe, expect, it } from 'vitest'
import { renderMarkdown } from '@/lib/markdown'

function dom(html: string) {
  const d = document.createElement('div')
  d.innerHTML = html
  return d
}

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
