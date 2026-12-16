import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { PluginSpan } from '@/protocol/types'
import PluginSpans from './PluginSpans.vue'

describe('plugin inline text', () => {
  it('uses only the plain fallback for malformed, unknown, or mismatched runs', () => {
    const text = '<img> **literal**'
    for (const spans of [
      undefined, [], 'bad', [null], [{ text: 1 }], [{ text: '<img>', bold: true }],
      [{ text: text + '!', italic: true }], [{ text, tone: 'constructor', code: true }],
      [{ text, style: 'color:red', bold: true }], [{ text, strike: 'true' }],
    ]) {
      const w = mount(PluginSpans, { props: { text, spans: spans as PluginSpan[] } })
      expect(w.text()).toBe(text)
      expect(w.find('span, code, img, strong').exists()).toBe(false)
      w.unmount()
    }
  })

  it('combines inline styles from the allowlist without adding markup from text', () => {
    const text = '<a>**x**'
    const w = mount(PluginSpans, { props: { text, spans: [
      { text, tone: 'muted', italic: true, bold: true, code: true, underline: true, strike: true },
    ] } })
    const code = w.get('code.italic.font-bold.text-muted')
    expect(code.text()).toBe(text)
    expect(code.classes()).toContain('[text-decoration-line:underline_line-through]')
    expect(code.find('a,strong').exists()).toBe(false)
    w.unmount()
  })
})
