import { ref, watch, type Ref } from 'vue'
import { registerTestReset } from './testReset'

function query(q: string): Ref<boolean> {
  const r = ref(false)
  if (typeof window === 'undefined' || !window.matchMedia) return r
  const m = window.matchMedia(q)
  r.value = m.matches
  m.addEventListener?.('change', (e) => (r.value = e?.matches ?? m.matches))
  registerTestReset(() => {
    r.value = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia(q).matches : false
  })
  return r
}

// Match Tailwind's max-md and max-lg, including the exact breakpoint.
export const narrow = query('(width < 48rem)')
export const compact = query('(width < 64rem)')

/** Soft keyboard behavior only. Never use this to choose a layout. */
export const phoneKeyboard = query('(pointer: coarse) and (max-width: 768px), (pointer: coarse) and (max-height: 768px)')
export const touchOnly = query('(hover: none)')

/** Observe the mounted element, including replacements. A nonzero fallback
 * keeps the last measured size while the element is hidden. */
export function useSize(el: Ref<HTMLElement | null>, axis: 'clientWidth' | 'clientHeight', fallback = 0) {
  const size = ref(fallback)
  watch(el, (node, _, cleanup) => {
    if (!node) return
    const update = () => { size.value = node[axis] || (fallback ? size.value : 0) }
    update()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(update)
    observer.observe(node)
    cleanup(() => observer.disconnect())
  })
  return size
}
