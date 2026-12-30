import { onBeforeUnmount, onMounted } from 'vue'
import { androidApp } from './android'

/** The on-screen keyboard can move and resize the visual viewport without
 * changing the layout viewport (or even 100dvh). Leave pinch zoom to the UA. */
export function useVisualViewport() {
  // The APK resizes the WebView itself for IME and system bars. Keep 100dvh:
  // visualViewport can still report the pre-keyboard height and scroll offset.
  if (androidApp) return
  const viewport = window.visualViewport
  if (!viewport || !window.matchMedia('(pointer: coarse)').matches) return
  const style = document.documentElement.style
  const update = () => {
    if (viewport.scale !== 1 || !viewport.height) return
    style.setProperty('--mg-viewport-height', viewport.height + 'px')
    style.setProperty('--mg-viewport-top', Math.max(0, viewport.offsetTop) + 'px')
  }
  onMounted(() => {
    update()
    viewport.addEventListener('resize', update)
    viewport.addEventListener('scroll', update)
  })
  onBeforeUnmount(() => {
    viewport.removeEventListener('resize', update)
    viewport.removeEventListener('scroll', update)
    style.removeProperty('--mg-viewport-height')
    style.removeProperty('--mg-viewport-top')
  })
}
