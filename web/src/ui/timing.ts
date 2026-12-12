import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'

/** Refresh only while the view needs time. Vue stops the timer on unmount. */
export function useClock(interval: number, read = Date.now, active = () => true) {
  const now = ref(read())
  watch(active, (enabled, _, cleanup) => {
    if (!enabled) return
    now.value = read()
    const timer = setInterval(() => { now.value = read() }, interval)
    cleanup(() => clearInterval(timer))
  }, { immediate: true })
  return now
}

/** A hint opens on hover. A tap pins it until dismissed or another item takes over. */
export function useHover<T>(closed: T, delay: number) {
  const shown = shallowRef<T>(closed)
  let pinned = false
  let timer: ReturnType<typeof setTimeout> | undefined
  onBeforeUnmount(() => clearTimeout(timer))
  function enter(value: T) {
    clearTimeout(timer)
    if (shown.value !== value) pinned = false
    timer = setTimeout(() => { shown.value = value }, delay)
  }
  function leave() {
    clearTimeout(timer)
    if (!pinned) shown.value = closed
  }
  function tap(value: T) {
    clearTimeout(timer)
    pinned = !(pinned && shown.value === value)
    shown.value = pinned ? value : closed
  }
  function setOpen(value: T, open: boolean) {
    if (open) shown.value = value
    else if (shown.value === value) {
      shown.value = closed
      pinned = false
    }
  }
  return { shown, enter, leave, tap, setOpen }
}
