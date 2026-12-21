import { onBeforeUnmount, reactive, watch } from 'vue'
import type { Item } from '@/protocol/types'
import { toolKind } from '@/lib/codemode'
import { connection } from '@/stores/connection'

/**
 * Tool cards start folded. File changes and displays with expanded=true open while
 * they run and fold again AUTO_CLOSE_MS after they end; a call that had
 * already ended when it was first shown never opens by itself. A user's own
 * choice (stored by the card) always wins over this.
 *
 * The tracker lives in the tool group, which is always mounted while its
 * message is visible, and reaches the cards through provide/inject under
 * TOOL_FOLD_KEY (shared through ui/folds):
 * inject<ToolFold>('mogu:tool-fold') in a card gives
 *   auto(id)  whether the card is open by itself now
 *   scope     a prefix for the card's own choice ("<tab or session>|"),
 *             so choices are kept per session and survive tab switches.
 */
export { TOOL_FOLD_KEY, type ToolFold } from '@/ui/folds'
export const AUTO_CLOSE_MS = 3000

/** Native file changes (any case, with or without a namespace). */
export function autoTool(name: string | undefined): boolean {
  return ['edit', 'write', 'filechange'].includes(toolKind(name))
}

const followsRun = (item: Item) => item.display ? item.display.expanded : autoTool(item.toolName)

/**
 * useAutoOpen tracks which of items are open by themselves. onStart runs
 * when a call starts (so the group can drop an older fold choice and show
 * it). Timers are cleared on unmount; on a lost connection the calls that
 * already ended fold at once.
 */
export function useAutoOpen(items: () => { item: Item; id: string }[], enabled: () => boolean, onStart?: () => void) {
  const open = reactive(new Set<string>())
  const timers = new Map<string, ReturnType<typeof setTimeout>>()

  function stopTimer(id: string) {
    clearTimeout(timers.get(id))
    timers.delete(id)
  }
  function close(id: string) {
    stopTimer(id)
    open.delete(id)
  }

  // A remount after a history prepend is not a newly started call.
  let initialized = false
  function sync() {
    const list = enabled() ? items().filter(row => followsRun(row.item)) : []
    const seen = new Set<string>()
    let started = false
    for (const { id, item } of list) {
      seen.add(id)
      if (item.running) {
        stopTimer(id)
        if (!open.has(id)) {
          open.add(id)
          started = true
        }
      } else if (open.has(id) && !timers.has(id)) {
        timers.set(id, setTimeout(() => close(id), AUTO_CLOSE_MS))
      }
    }
    for (const id of [...open]) if (!seen.has(id)) close(id)
    if (started && initialized) onStart?.()
    initialized = true
  }

  watch(
    () => (enabled() ? items().map(({ id, item }) => (followsRun(item) ? id + (item.running ? '+' : '-') : '')).join(',') : ''),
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
