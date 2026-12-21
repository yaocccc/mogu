import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'

describe('transcript keyboard scrolling', () => {
  it.each([
    ['<textarea></textarea>', 'ArrowUp'],
    ['<input>', 'Home'],
    ['<select></select>', 'PageUp'],
    ['<div contenteditable="true"><span></span></div>', ' '],
    ['<div role="dialog"><button></button></div>', 'PageUp'],
    ['<div data-testid="inline-dialogs"><section role="group" data-testid="extension-dialog"><button></button></section></div>', 'ArrowUp'],
    ['<button></button>', ' '],
    ['<span></span>', 'a'],
  ])('keeps following after a key inside %s', async (html, key) => {
    const view = mount(TranscriptView, { props: { readonly: true, items: [] } })
    try {
      const box = view.get('[data-testid="transcript"]')
      const el = box.element as HTMLElement
      Object.defineProperties(el, { clientHeight: { value: 500 }, scrollHeight: { value: 1000 } })
      const region = document.createElement('div')
      region.innerHTML = html
      el.append(region)
      const target = Array.from(region.querySelectorAll('*')).at(-1)!
      target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }))
      // A resize can generate a scroll event with a gap before the next frame.
      el.scrollTop = 414
      await box.trigger('scroll')
      expect(view.find('[data-testid="latest"]').exists()).toBe(false)
      // An outer dialog can itself host a scrollable transcript.
      view.element.setAttribute('role', 'dialog')
      await box.trigger('keydown', { key: 'PageUp' })
      expect(view.find('[data-testid="latest"]').exists()).toBe(true)
    } finally {
      view.unmount()
    }
  })
})
