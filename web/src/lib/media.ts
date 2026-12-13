import { ref, watch, type Ref } from 'vue'

function query(q: string): Ref<boolean> {
  const r = ref(false)
  if (typeof window === 'undefined' || !window.matchMedia) return r
  const m = window.matchMedia(q)
  r.value = m.matches
  m.addEventListener?.('change', (e) => (r.value = e?.matches ?? m.matches))
  return r
}

/** Phone widths: the sidebar becomes a drawer. */
export const narrow = query('(max-width: 768px)')
/** Tablet widths: the details pane covers the main area. */
export const compact = query('(max-width: 1024px)')
/** A touch phone in either orientation (short edge at most 768px): the
 * on-screen keyboard's return key adds a line and only Send sends. */
export const touchPhone = query('(pointer: coarse) and (max-width: 768px), (pointer: coarse) and (max-height: 768px)')
export const reducedMotion = query('(prefers-reduced-motion: reduce)')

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
