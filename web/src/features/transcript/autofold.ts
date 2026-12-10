import { onBeforeUnmount, reactive, watch } from 'vue'
import type { Item } from '@/protocol/types'
import { connection } from '@/stores/connection'

/**
 * Tool cards start folded. edit, write and worker open by themselves while
 * they run and fold again AUTO_CLOSE_MS after they end; a call that had
 * already ended when it was first shown never opens by itself. A user's own
 * choice (stored by the card) always wins over this.
 *
 * The tracker lives in the tool group, which is always mounted while its
 * message is visible, and reaches the cards through provide/inject under
 * TOOL_FOLD_KEY (cards belong to other features, so no import is shared):
 * inject<ToolFold>('mogu:tool-fold') in a card gives
 *   auto(id)  whether the card is open by itself now
 *   scope     a prefix for the card's own choice ("<tab or session>|"),
 *             so choices are kept per session and survive tab switches.
 */
export const TOOL_FOLD_KEY = 'mogu:tool-fold'
export const AUTO_CLOSE_MS = 3000

export interface ToolFold {
  auto(id: string): boolean
  scope: string
}

/** autoTool: edit, write and worker (any case, with or without a namespace). */
export function autoTool(name: string | undefined): boolean {
  const n = (name ?? '').toLowerCase()
  const i = n.lastIndexOf('.')
  const k = i >= 0 ? n.slice(i + 1) : n
  return k === 'edit' || k === 'write' || k === 'worker'
}

/**
 * useAutoOpen tracks which of items are open by themselves. onStart runs
 * when a call starts (so the group can drop an older fold choice and show
 * it). Timers are cleared on unmount; on a lost connection the calls that
 * already ended fold at once.
 */
export function useAutoOpen(items: () => Item[], enabled: () => boolean, onStart?: () => void) {
  const open = reactive(new Set<string>())
  const timers = new Map<string, ReturnType<typeof setTimeout>>()

  function stopTimer(id: string) {
    const h = timers.get(id)
    if (h !== undefined) clearTimeout(h)
    timers.delete(id)
  }
  function close(id: string) {
    stopTimer(id)
    open.delete(id)
  }

  function sync() {
    const list = enabled() ? items().filter((it) => autoTool(it.toolName)) : []
    const seen = new Set<string>()
    let started = false
    for (const it of list) {
      seen.add(it.id)
      if (it.running) {
        stopTimer(it.id)
        if (!open.has(it.id)) {
          open.add(it.id)
          started = true
        }
      } else if (open.has(it.id) && !timers.has(it.id)) {
        const id = it.id
        timers.set(
          id,
          setTimeout(() => {
            timers.delete(id)
            open.delete(id)
          }, AUTO_CLOSE_MS),
        )
      }
    }
    for (const id of [...open]) if (!seen.has(id)) close(id)
    if (started) onStart?.()
  }

  watch(
    () => (enabled() ? items().map((it) => (autoTool(it.toolName) ? it.id + (it.running ? '+' : '-') : '')).join(',') : ''),
    sync,
    { immediate: true },
  )

  // A lost connection: nothing is counting down any more, fold what ended.
  watch(
    () => connection.state,
    (state) => {
      if (state === 'open') return
      for (const id of [...timers.keys()]) close(id)
    },
  )

  onBeforeUnmount(() => {
    for (const id of [...timers.keys()]) stopTimer(id)
    open.clear()
  })

  return {
    open,
    isOpen: (id: string) => open.has(id),
    any: () => open.size > 0,
  }
}
