import { computed, ref, watch } from 'vue'
import { once } from '@/lib/once'
import { daemonNow } from '@/stores/daemon'
import { sessions, tabMeta } from '@/stores/sessions'
import { deadline } from './pending'

/**
 * The daemon's clock for dialog countdowns. It only ticks while some open
 * session has a dialog with a time limit, so an idle page never wakes up.
 */
export const now = ref(daemonNow())

const timed = computed(() => sessions.tabs.some((tab) => (tabMeta(tab)?.dialogs ?? []).some((d) => deadline(d) > 0)))

export const installClock = once(() => {
  watch(timed, (on, _, cleanup) => {
    now.value = daemonNow()
    if (!on) return
    const timer = setInterval(() => { now.value = daemonNow() }, 250)
    cleanup(() => clearInterval(timer))
  }, { immediate: true })
})
