import { onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { narrow } from '@/lib/media'
import { ui } from '@/stores/ui'

// Leave editing, drag handles and sideways scrolling (e.g. fenced code) alone.
function ownsGesture(target: Element) {
  if (target.closest('input, textarea, select, [contenteditable], [role="slider"], [role="menu"], [role="dialog"]')) return true
  for (let el: Element | null = target; el; el = el.parentElement) {
    const style = getComputedStyle(el)
    if (style.touchAction === 'none' || (el.scrollWidth > el.clientWidth && /auto|scroll/.test(style.overflowX))) return true
  }
  return false
}

// Pixels before a direction is chosen, a slow pull that settles the drawer,
// and a quick flick (distance and px/ms over the last 100 ms) that does too.
const DEAD = 5
const PULL = 48
const FLICK = 24
const FLICK_SPEED = 0.3

/** Keep the committed state until release, so cancelling just snaps back. */
export function useDrawerSwipe(drawer: Ref<HTMLElement | null>) {
  const progress = ref<number | null>(null)
  let gesture: AbortController | undefined

  function cancel() {
    gesture?.abort()
    gesture = undefined
    progress.value = null
  }
  onBeforeUnmount(cancel)
  watch([narrow, () => ui.sidebarSide, () => ui.drawerOpen, () => ui.layers.length, () => ui.inspector.length], cancel)

  function start(e: TouchEvent) {
    if (gesture) cancel()
    if (!narrow.value || !drawer.value || e.touches.length !== 1 || ui.layers.length || ui.inspector.length) return
    const open = ui.drawerOpen
    const right = ui.sidebarSide === 'right'
    const { clientX: x, clientY: y } = e.touches[0]
    // Leave both edges to system navigation; start anywhere in the content instead.
    if (x < 24 || x > window.innerWidth - 24) return
    if ((window.visualViewport?.scale ?? 1) !== 1 || window.getSelection()?.isCollapsed === false) return
    if (!(e.target instanceof Element) || ownsGesture(e.target)) return

    const width = drawer.value.offsetWidth
    // Distance toward the opening direction, and recent samples for the release speed.
    const along = (cx: number) => (cx - x) * (right ? -1 : 1)
    const sign = open ? -1 : 1
    const position = (dx: number) => Math.max(0, Math.min(1, Number(open) + dx / width))
    const samples = [{ dx: 0, t: e.timeStamp }]
    gesture = new AbortController()
    const { signal } = gesture

    // Chromium delays touchmove until the finger travels past its tap slop.
    // Preview earlier pointer positions without claiming the tap or sampling
    // twice. Only touchmove commits to dragging and blocks native scrolling.
    let dragging = false
    function preview(move: PointerEvent) {
      if (move.pointerType !== 'touch' || !move.isPrimary || move.timeStamp - e.timeStamp > 400) return
      const dx = along(move.clientX)
      if (sign * dx >= Math.max(DEAD, Math.abs(move.clientY - y))) progress.value = position(dx)
    }
    window.addEventListener('pointermove', preview, { capture: true, passive: true, signal })
    window.addEventListener('touchmove', move => {
      if (move.touches.length !== 1 || !move.cancelable) return cancel()
      const dx = along(move.touches[0].clientX)
      const dy = Math.abs(move.touches[0].clientY - y)
      if (!dragging) {
        if (Math.max(Math.abs(dx), dy) < DEAD) return
        if (progress.value === null && move.timeStamp - e.timeStamp > 400) return cancel()
        if (sign * dx < dy) {
          // Ignore a few pixels of initial wobble, not a clear vertical pan.
          if (Math.max(Math.abs(dx), dy) >= 10) cancel()
          return
        }
        dragging = true
        window.removeEventListener('pointermove', preview, true)
      }
      move.preventDefault()
      samples.push({ dx, t: move.timeStamp })
      while (samples.length > 2 && samples[1].t <= move.timeStamp - 100) samples.shift()
      progress.value = position(dx)
    }, { capture: true, passive: false, signal })
    window.addEventListener('touchend', end => {
      if (dragging && !end.touches.length) {
        if (end.cancelable) end.preventDefault()
        const touch = end.changedTouches[0]
        const dx = touch ? along(touch.clientX) : samples[samples.length - 1].dx
        const base = samples.find(s => s.t >= end.timeStamp - 100) ?? samples[samples.length - 1]
        const speed = end.timeStamp > base.t ? sign * (dx - base.dx) / (end.timeStamp - base.t) : 0
        const moved = sign * dx
        // A flick back toward the start cancels even a long pull.
        const settle = speed > -FLICK_SPEED && (moved >= PULL || (moved >= FLICK && speed >= FLICK_SPEED))
        ui.drawerOpen = settle !== open
      }
      cancel()
    }, { capture: true, passive: false, signal })
    window.addEventListener('touchcancel', cancel, { capture: true, signal })
    window.addEventListener('resize', cancel, { signal })
    window.addEventListener('blur', cancel, { signal })
  }
  return { progress, start }
}
