// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it } from 'vitest'
import { renderMarkdown, sanitizeHTML } from '@/lib/markdown'
import Markdown from '@/ui/Markdown.vue'
import { cachedMarkdown } from '@/ui/markdownView'

const selector = 'button[data-testid="file-preview-link"]'

function render(text: string) {
  const root = document.createElement('div')
  root.innerHTML = renderMarkdown(text, true)
  return root
}

describe('opt-in local file references', () => {
  it('renders labels and decoded, normalized paths, never local hrefs or images', () => {
    const root = render('[**结果**](dir/a%20b.PNG) ![图](./图.jpg) [页面](file:///tmp/%E9%A1%B5%20x.HTML) ![](/tmp/a.svg)')
    expect([...root.querySelectorAll<HTMLButtonElement>(selector)].map(b => [b.textContent, b.title])).toEqual([
      ['结果', 'dir/a b.PNG'], ['图', '图.jpg'], ['页面', '/tmp/页 x.HTML'], ['/tmp/a.svg', '/tmp/a.svg'],
    ])
    expect(root.querySelector('a, [href], [src], img')).toBeNull()
  })

  it('finds bare paths in prose and whole code spans, retaining punctuation and code style', () => {
    const text = '请打开./out/test.JpEg查看，图片在/tmp/示例.gif。查看foo.webp，或 (dir/foo.HTM). 报告在/tmp/图表.html。'
    const root = render(text + ' `./dir/a b.html`')
    expect([...root.querySelectorAll<HTMLButtonElement>(selector)].map(b => b.title)).toEqual([
      'out/test.JpEg', '/tmp/示例.gif', 'foo.webp', 'dir/foo.HTM', '/tmp/图表.html', 'dir/a b.html',
    ])
    expect(root.textContent?.trim()).toBe(text + ' ./dir/a b.html')
    expect(root.querySelector('button code')?.textContent).toBe('./dir/a b.html')
  })

  it('keeps leading parentheses in bare filenames distinct from prose wrappers', async () => {
    const text = '(final).png (dir/foo.HTM). `(final).png` (a.png or b.png) (a(1).png or (b).png)'
    const paths = ['(final).png', 'dir/foo.HTM', '(final).png', 'a.png', 'b.png', 'a(1).png', '(b).png']
    const wrapper = mount(Markdown, { props: { text, previewFiles: true } })
    expect(wrapper.text()).toBe(text.replaceAll('`', ''))
    for (const button of wrapper.findAll(selector)) await button.trigger('click')
    expect(wrapper.emitted('preview-file')).toEqual(paths.map(path => [path]))
    wrapper.unmount()
  })

  it('preserves Chinese paths and literal ampersands through button activation', async () => {
    const text = '截图2026.png，图片/结果.png。图A.png、素材_1.JPG！ R&D/chart.png ' +
      '`截图 & space.HTML` [report](截图%20%26%20space.HTML) ![img](x%26y.png) ![<svg onload=x>](a%26b.png)'
    const paths = ['截图2026.png', '图片/结果.png', '图A.png', '素材_1.JPG', 'R&D/chart.png', '截图 & space.HTML', '截图 & space.HTML', 'x&y.png', 'a&b.png']
    const wrapper = mount(Markdown, { props: { text, previewFiles: true } })
    const buttons = wrapper.findAll(selector)
    expect(buttons.map(b => b.attributes('title'))).toEqual(paths)
    expect(wrapper.find('[href], [src], img, svg, [onload]').exists()).toBe(false)
    for (const button of buttons) await button.trigger('click')
    expect(wrapper.emitted('preview-file')).toEqual(paths.map(path => [path]))
    wrapper.unmount()
  })

  it('leaves URLs, link labels, external images and fenced code alone', () => {
    const text = '[`foo.html`](https://example.org/a.png "site") http://example.org/a.png [b.jpg](mailto:x@y.com) ' +
      '![alt.png](https://example.org/b.gif)\n\n```html\n<img src="demo.jpg"> next.html\n```'
    const root = render(text)
    const normal = document.createElement('div')
    normal.innerHTML = renderMarkdown(text)
    expect(root.isEqualNode(normal)).toBe(true)
    expect(root.querySelectorAll('a[target="_blank"][rel="noopener noreferrer"]')).toHaveLength(4)
    expect(root.querySelector('img, button')).toBeNull()
    expect(root.querySelector('pre code')?.textContent).toContain('next.html')
  })

  it('keeps parent segments and hidden paths, decoding only Markdown destinations once', () => {
    const root = render('../foo.png `ok/../file.jpg` [page](/.secret/view.html) .hidden.png ![](./.d/a.svg) ' +
      '[other](tmp/%2e%2e/x.png) ![](%2ehidden.png) [file](file:///tmp/../x.png) `../../other/.cache/.plot.png` ' +
      '请打开../图.png，图片在../../out.png。`.cache.dev/plot.png`')
    expect([...root.querySelectorAll<HTMLButtonElement>(selector)].map(b => b.title)).toEqual([
      '../foo.png', 'ok/../file.jpg', '/.secret/view.html', '.hidden.png', '.d/a.svg',
      'tmp/../x.png', '.hidden.png', '/tmp/../x.png', '../../other/.cache/.plot.png',
      '../图.png', '../../out.png', '.cache.dev/plot.png',
    ])
    expect(root.querySelector('[href], [src], img')).toBeNull()
    expect(render('tmp/%2e%2e/x.png `%2ehidden.png`').querySelector(selector)).toBeNull()
  })

  it('rejects unsafe destinations and does not extract path fragments from them', () => {
    const invalid = [
      './/host/test.png', '..//host/a.png', '../custom:/foo.png',
      '//host/foo.png', 'ftp://host/foo.png', 'file://host/tmp/x.png', 'file:/tmp/x.png', 'file:////host/x.png',
      'javascript:foo.png', 'data:text/html,foo.png', 'custom:/x.jpg', 'example.com/a.png', 'C:\\a.png',
      'a.txt', 'foo.png.exe', 'a.png?q=b.png', 'a.html#foo.png', '%2f%2fevil/a.png',
      'a%00.html', '%252e%252e/foo.png', '%FF.png',
      'internal/daemon/handle.go', 'v1.2.3', '100.0%', 'config.json', 'index.sqlite',
    ]
    for (const path of invalid) {
      const root = render(`${path} \`${path}\` [label](${path}) ![alt](${path})`)
      expect(root.querySelector('button, img, [href], [src]'), path).toBeNull()
    }
  })

  it('cannot forge a button or inject markup through text, alt or a destination', () => {
    const root = render('<button data-testid="file-preview-link" title="x.png">fake</button> ' +
      '![<svg onload=alert(1)>](foo.png) [<script>x</script>](a.html) [bad](a%22%20onclick%3Dx.html)')
    expect(root.querySelector('img, svg, script, [onclick], [onload], [href]')).toBeNull()
    expect([...root.querySelectorAll('button')].map(b => b.textContent)).toEqual(['<svg onload=alert(1)>', '<script>x</script>'])
    expect(sanitizeHTML('<button type="button">x</button>')).toBe('x')
  })

  it('caches each mode independently under the same message id', () => {
    const text = '[label](foo.png)'
    for (let i = 0; i < 2; i++) {
      expect(cachedMarkdown('cache-test', text, 0, true)).toContain('<button')
      expect(cachedMarkdown('cache-test', text)).toBe(renderMarkdown(text))
    }
    expect(renderMarkdown(text)).not.toContain('button')
  })

  it('emits only on native button activation, including nested targets, independently of Copy', async () => {
    const wrapper = mount(Markdown, { props: { id: 'toggle', text: '`./foo.html` [img](file:///tmp/a%20b.jpg)\n\n```\nbar.png\n```' } })
    expect(wrapper.find(selector).exists()).toBe(false)
    await wrapper.setProps({ previewFiles: true })
    await nextTick()
    const buttons = wrapper.findAll(selector)
    expect(buttons).toHaveLength(2)
    expect(buttons[0].attributes('type')).toBe('button')
    expect(wrapper.find('[data-code-copy]').exists()).toBe(true)
    await wrapper.get('pre code').trigger('click')
    expect(wrapper.emitted('preview-file')).toBeUndefined()
    await buttons[0].get('code').trigger('click')
    await buttons[1].trigger('click', { detail: 0 })
    expect(wrapper.emitted('preview-file')).toEqual([['foo.html'], ['/tmp/a b.jpg']])
    await wrapper.setProps({ previewFiles: false })
    expect(wrapper.find(selector).exists()).toBe(false)
    wrapper.unmount()
  })
})
