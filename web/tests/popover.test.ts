import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import Popover from '@/ui/Popover.vue'

function rect(left: number, top: number, width: number, height: number): DOMRect {
  return { left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) } as DOMRect
}

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

async function show(trigger: DOMRect, props: Record<string, unknown> = {}) {
  vi.spyOn(window, 'innerWidth', 'get').mockReturnValue(390)
  vi.spyOn(window, 'innerHeight', 'get').mockReturnValue(844)
  vi.spyOn(document.documentElement, 'clientWidth', 'get').mockReturnValue(390)
  // The panel measures 300×200; the trigger wrapper is where the test says.
  vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(300)
  vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(200)
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(trigger)
  const open = ref(true)
  const w = mount(
    defineComponent(() => () =>
      h(Popover, { open: open.value, 'onUpdate:open': (v: boolean) => (open.value = v), ...props }, {
        trigger: () => h('button', { id: 'trigger' }, 'T'),
        default: () => h('div', { id: 'content' }, 'Panel'),
      }),
    ),
    { attachTo: document.body },
  )
  await nextTick()
  await nextTick()
  const panel = document.querySelector<HTMLElement>('#content')!.parentElement!
  return { w, panel, open }
}

describe('Popover', () => {
  it('is teleported to the body and kept inside the window', async () => {
    const { w, panel } = await show(rect(330, 400, 40, 20))
    expect(panel.parentElement).toBe(document.body)
    expect(panel.className).toContain('fixed')
    expect(panel.style.left).toBe('82px') // 390 − 300 − 8, not past the right edge
    expect(panel.style.top).toBe('426px') // below the trigger (bottom 420 + gap 6)
    expect(panel.dataset.side).toBe('bottom')
    w.unmount()
  })

  it('flips above when there is no room below, and ends at the right edge with align=end', async () => {
    const { w, panel } = await show(rect(300, 780, 60, 24), { align: 'end' })
    expect(panel.dataset.side).toBe('top')
    expect(panel.style.top).toBe('574px') // 780 − 6 − 200
    expect(panel.style.left).toBe('60px') // right edge 360 − 300
    w.unmount()
  })

  it('closes on an outside press and on Esc unless the content handles Esc', async () => {
    const a = await show(rect(10, 10, 40, 20))
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    expect(a.open.value).toBe(false)
    a.w.unmount()
    const b = await show(rect(10, 10, 40, 20), { escape: false })
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(b.open.value).toBe(true)
    document.querySelector<HTMLElement>('#content')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    expect(b.open.value).toBe(true) // a press inside keeps it
    b.w.unmount()
  })
})
