// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { h, nextTick, ref } from 'vue'
import { decodePreview } from '@/features/transcript/filePreview'
import TurnView from '@/features/transcript/TurnView.vue'
import { partsOf, type TurnBlock } from '@/features/transcript/blocks'
import { language } from '@/lib/i18n'
import * as client from '@/stores/connection'
import { daemon, installDaemonStore } from '@/stores/daemon'
import { newDraft, sessions } from '@/stores/sessions'
import { closeLayer, ui } from '@/stores/ui'
import { scriptedSockets, snapshot, startTestDaemon, trackRequests } from './helpers'

const html = (text: string) => ({ path: 'demo.html', mimeType: 'text/html', data: Buffer.from(text).toString('base64') })
const svg = { path: 'icon.svg', mimeType: 'image/svg+xml', data: btoa('<svg onload="alert(1)"></svg>') }

describe('file preview boundary', () => {
  it('keeps static markup and local images but no active or navigable content', () => {
    const result = decodePreview(html(`<!doctype html><head><base href="https://bad/">
      <link rel="preload" href="https://bad/css"><meta http-equiv="refresh" content="0;url=https://bad/">
      <style>@import 'https://bad/css'; p { color: red; background:url(https://bad/) }</style></head>
      <body style="padding: 8px" onload="top.location='https://bad/'"><p class="safe">预览 🌱</p>
      <a href="javascript:alert(1)" ping="https://bad/" target="_top">text</a>
      <form action="https://bad/"><input autofocus><button formaction="https://bad/">go</button></form>
      <iframe srcdoc="bad"></iframe><script>parent.postMessage('bad','*')</script>
      <object data="//bad/"></object><svg><a href="https://bad/">bad</a></svg>
      <img src="data:image/png;base64,YQ==" onerror="alert()" srcset="https://bad/ 1x">
      <img src="data:text/html;base64,YQ=="><img src="/relative">
      <div style="background: u\\72l(https://bad/)"></div><style>p { background:image-set('https://bad/') }</style>
      <div style="background: url('https://bad/a(b)')"></div><span style="color: blue">ok</span>`))
    if (!('html' in result)) throw new Error('expected HTML')
    const doc = new DOMParser().parseFromString(result.html, 'text/html')
    const policy = doc.head.firstElementChild!
    expect(policy.getAttribute('http-equiv')).toBe('Content-Security-Policy')
    for (const rule of ["default-src 'none'", "base-uri 'none'", "form-action 'none'", "style-src 'unsafe-inline'", 'img-src data:']) {
      expect(policy.getAttribute('content')).toContain(rule)
    }
    expect(doc.querySelector('base,link,form,input,button,script,iframe,object,svg,[href],[target],[srcset],[onerror],[onload]')).toBeNull()
    expect(result.html).not.toMatch(/bad\/|refresh|data:text|postMessage/i)
    expect(doc.querySelector('p.safe')?.textContent).toBe('预览 🌱')
    expect(doc.body.style.padding).toBe('8px')
    expect(doc.querySelector('span')?.style.color).toBe('blue')
    expect(doc.querySelector('style')?.textContent).toContain('color: red')
    expect([...doc.querySelectorAll('[src]')].map(el => el.getAttribute('src'))).toEqual(['data:image/png;base64,YQ=='])
  })

  it('accepts normalized cwd-relative replies outside the project', () => {
    expect(decodePreview({ ...html('ok'), path: '../x.html' }).path).toBe('../x.html')
    const path = '../../other/.cache/.icon.svg'
    expect(decodePreview({ ...svg, path }).path).toBe(path)
  })

  it('rejects MIME confusion, malformed bytes, invalid paths and oversize replies', () => {
    const file = html('<p>hi</p>')
    for (const bad of [{ mimeType: 'text/html;charset=utf-8' }, { mimeType: 'application/javascript' },
      { mimeType: 'image/jpeg' }, { path: '../a/../x.html' }, { path: '/x.html' },
      { path: '.././x.html' }, { path: '..//x.html' }, { path: 'https://host/x.html' }, { path: 'data:x.html' }, { data: 'Zm9v!' },
      { data: 'ab==' }, { data: '/w==' }, { data: 'AAAA'.repeat(350000) }]) {
      expect(() => decodePreview({ ...file, ...bad })).toThrow()
    }
    expect(() => decodePreview({ ...svg, data: 'AAAA'.repeat(350000) })).toThrow()
    expect(() => decodePreview({ path: 'p.png', mimeType: 'image/png', data: 'AAAA'.repeat(2800000) })).toThrow()
  })
})

let wrapper: VueWrapper | undefined
async function setup(turns = 1) {
  language.value = 'en'
  installDaemonStore()
  const { sock } = scriptedSockets(client.setSocketFactory)
  await startTestDaemon(client, sock, { })
  const tab = newDraft('/home/u/proj')
  const items = [{ id: 'a', role: 'assistant', text: '`demo.html` `icon.svg`' }]
  const block: TurnBlock = { kind: 'turn', key: 'a', index: 0, items, parts: partsOf(items) }
  tab.session = 's1'
  tab.phase = 'ready'
  tab.snapshot = snapshot(tab.session, 1, items)
  const readonly = ref(false)
  const w = wrapper = mount({ render: () => h('div', [
    ...Array.from({ length: turns }, (_, key) => h(TurnView, { key, block, tab, session: tab.session, readonly: readonly.value })),
    ...ui.layers.map(l => h(l.component, { ...l.props, key: l.id, onClose: () => closeLayer(l.id) })),
  ]) })
  const click = (path = 'demo.html') => w.get(`button[title="${path}"]`).trigger('click')
  return { w, click, tab, readonly, ...trackRequests(sock) }
}
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  client.disconnect()
  client.setSocketFactory(undefined)
  sessions.tabs.splice(0)
  sessions.activeId = ''
})

describe('assistant file preview', () => {
  it('retains the advertised preview capability when negotiating logical sessions', async () => {
    installDaemonStore()
    const { sock } = scriptedSockets(client.setSocketFactory)
    await startTestDaemon(client, sock, { })
    expect(daemon.info?.features).toEqual([])
  })

  it('only reads on click; scopes requests and renders HTML in an empty sandbox', async () => {
    const { w, tab, click, readonly, pending, reply } = await setup()
    expect(pending('fs.preview')).toBeUndefined()
    for (const disable of [() => { readonly.value = true }, () => { tab.phase = 'draft' }]) {
      disable()
      await nextTick()
      expect(w.find('button[title="demo.html"]').exists()).toBe(false)
      readonly.value = false
      tab.phase = 'ready'

      await nextTick()
    }
    await click()
    expect(w.find('[data-testid="file-preview-loading"]').exists()).toBe(true)
    expect(pending('fs.preview')?.params).toEqual({ path: 'demo.html', session: 's1', bindingEpoch: 0 })
    await reply('fs.preview', html('<p>hello</p>'))
    const frame = w.get('iframe')
    expect(w.get('[data-testid="file-preview-loading"]').attributes('role')).toBe('status')
    expect(frame.element.closest('[inert]')).not.toBeNull()
    expect(frame.attributes('sandbox')).toBe('')
    expect(frame.attributes('srcdoc')).toContain('<p>hello</p>')
    await frame.trigger('load')
    expect(w.find('[data-testid="file-preview-loading"]').exists()).toBe(false)
    expect(frame.element.closest('[inert]')).toBeNull()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(w.find('iframe').exists()).toBe(false)
  })

  it('ignores closed previews, retries only on click and keeps SVG in an image', async () => {
    const { w, click, fail, reply, pending } = await setup()
    await click()
    await w.get('[data-testid="file-preview-back"]').trigger('click')
    await click('icon.svg')
    await reply('fs.preview', html('<p>stale</p>'))
    expect(w.find('iframe').exists()).toBe(false)
    await fail('fs.preview', 'unavailable', 'too_large', 'private details')
    expect(w.text()).toContain('too large')
    expect(w.text()).not.toContain('private details')
    expect(pending('fs.preview')).toBeUndefined()
    await w.get('[data-testid="file-preview-retry"]').trigger('click')
    await reply('fs.preview', svg)
    expect(w.get('[data-testid="file-preview-image"]').attributes('src')).toBe(`data:image/svg+xml;base64,${svg.data}`)
    expect(w.find('svg[onload],iframe').exists()).toBe(false)
    await w.get('img').trigger('error')
    expect(w.find('img').exists()).toBe(false)
    await w.get('[data-testid="file-preview-retry"]').trigger('click')
    await fail('fs.preview', 'not_found')
    expect(w.text()).toContain('File not found.')
    language.value = 'zh'
    await nextTick()
    expect(w.text()).toContain('找不到文件。')
    language.value = 'en'
    await w.get('[data-testid="file-preview-retry"]').trigger('click')
    await fail('fs.preview', 'unavailable', 'unsupported')
    expect(w.text()).toContain('Unsupported')
  })

  it('keeps the skeleton until the current image loads, including after retry', async () => {
    const { w, click, reply, pending } = await setup()
    const loading = () => w.find('[data-testid="file-preview-loading"]').exists()
    await click('icon.svg')
    expect(loading()).toBe(true)
    await reply('fs.preview', svg)
    const first = w.get('img')
    expect(loading()).toBe(true)
    await first.trigger('error')
    expect(loading()).toBe(false)
    expect(w.find('[data-testid="file-preview-error"]').exists()).toBe(true)
    expect(pending('fs.preview')).toBeUndefined()
    await w.get('[data-testid="file-preview-retry"]').trigger('click')
    expect(loading()).toBe(true)
    await reply('fs.preview', svg)
    await first.trigger('load')
    expect(loading()).toBe(true)
    await w.get('img').trigger('load')
    expect(loading()).toBe(false)
    expect(w.get('img').element.closest('[inert]')).toBeNull()
  })

  it('keeps an open preview only for the same writable session', async () => {
    const { w, tab, click } = await setup(3)
    const buttons = () => w.findAll('button[title="demo.html"]')
    expect(buttons()).toHaveLength(3)
    await click()
    tab.snapshot = snapshot('s1', 3, [])
    await nextTick()
    expect(w.find('[role="dialog"]').exists()).toBe(true)
    tab.snapshot = snapshot('s1', 4, [], { readOnly: true })
    await nextTick()
    expect(w.find('[role="dialog"]').exists()).toBe(false)
    expect(buttons()).toHaveLength(0)
    tab.snapshot = snapshot('other', 5, [])
    await nextTick()
    expect(buttons()).toHaveLength(0)
    tab.snapshot = snapshot('s1', 6, [])
    await nextTick()
    expect(buttons()).toHaveLength(3)
  })

  it('keeps pending file reads on the same binding across model changes', async () => {
    const { w, click, tab, reply } = await setup()
    await click()
    tab.staged = { routeId: 'other', thinking: 'high' }
    tab.snapshot = snapshot('s1', 2, [], { activeRoute: 'running', activeThinking: 'low' })
    await reply('fs.preview', html('<p>current</p>'))
    expect(w.get('iframe').attributes('srcdoc')).toContain('<p>current</p>')
  })

  it('retires pending requests even across a same-tick switch away and back', async () => {
    const { w, click, tab, reply } = await setup()
    for (const invalidate of [
      () => { sessions.activeId = ''; sessions.activeId = tab.id },
      () => { tab.cwd = '/other' }, () => { client.connection.generation++ },
      () => { tab.snapshot = snapshot('s1', 2, [], { bindingEpoch: 2 }) },
    ]) {
      await click()
      invalidate()
      await reply('fs.preview', html('<p>stale</p>'))
      expect(w.find('[role="dialog"]').exists()).toBe(false)
    }
  })
})
