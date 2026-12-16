import { onScopeDispose } from 'vue'

// Bind to a drawer row, not the primary button: a short tap keeps its usual
// action. Reuse the real menu trigger for keyboard access and popup placement.
export function useHoldMenu() {
  let timer: ReturnType<typeof setTimeout> | undefined
  let held: HTMLElement | null = null
  let x = 0, y = 0
  function cancel() {
    clearTimeout(timer)
    timer = undefined
  }
  onScopeDispose(cancel)

  function show(row: HTMLElement) {
    cancel()
    const button = row.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]')
    if (!button || !row.isConnected || !row.classList.contains('mg-hold-menu')) return
    held = row
    if (button.getAttribute('aria-expanded') !== 'true') button.click()
  }
  return {
    class: 'mg-hold-menu',
    onPointerdown(e: PointerEvent) {
      cancel()
      held = null
      if (!e.isPrimary || e.button !== 0) return
      const row = e.currentTarget as HTMLElement
      x = e.clientX
      y = e.clientY
      timer = setTimeout(() => show(row), 450)
    },
    onPointermove(e: PointerEvent) {
      if (timer && Math.hypot(e.clientX - x, e.clientY - y) > 10) cancel()
    },
    onPointerup: cancel,
    onPointerleave: cancel,
    onPointercancel: cancel,
    onContextmenu(e: MouseEvent) {
      e.preventDefault()
      show(e.currentTarget as HTMLElement)
    },
    onKeydown(e: KeyboardEvent) {
      if (e.key !== 'ContextMenu' && !(e.shiftKey && e.key === 'F10')) return
      e.preventDefault()
      show(e.currentTarget as HTMLElement)
    },
    // Suppress the compatibility click on release, never a keyboard activation.
    onTouchend(e: TouchEvent) {
      if (held === e.currentTarget && e.cancelable) e.preventDefault()
    },
    onClickCapture(e: MouseEvent) {
      if (held !== e.currentTarget || !e.detail) return
      held = null
      e.preventDefault()
      e.stopPropagation()
    },
  }
}
