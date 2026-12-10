import { computed, ref, watch } from 'vue'
import { daemonNow } from '@/stores/daemon'
import { sessions, tabMeta } from '@/stores/sessions'
import { deadline } from './pending'

/**
 * The daemon's clock for dialog countdowns. It only ticks while some open
 * session has a dialog with a time limit, so an idle page never wakes up.
 */
export const now = ref(daemonNow())

const timed = computed(() => sessions.tabs.some((tab) => (tabMeta(tab)?.dialogs ?? []).some((d) => deadline(d) > 0)))

let timer: ReturnType<typeof setInterval> | undefined
let installed = false

export function installClock(): void {
  if (installed) return
  installed = true
  watch(
    timed,
    (on) => {
      now.value = daemonNow()
      if (on && !timer) timer = setInterval(() => (now.value = daemonNow()), 250)
      if (!on && timer) {
        clearInterval(timer)
        timer = undefined
      }
    },
    { immediate: true },
  )
}
