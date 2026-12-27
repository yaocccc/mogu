import { computed, watchPostEffect, type Ref } from 'vue'
import { compact } from '@/lib/media'
import { isOpen } from '@/stores/connection'
import { inbox, initialLive, liveByLogicalId } from '@/stores/daemon'
import { chatId } from '@/stores/daemons'
import { activeTab, onInbox, type Tab } from '@/stores/sessions'
import { ui } from '@/stores/ui'
import { markRead } from './tasks'

const observed = new WeakMap<Tab, {
  visit: symbol; version: string; session: string; revision: number; tail?: string
}>()

function visible(node: Element | null | undefined, viewport?: DOMRect, headerBottom = 0) {
  const rect = node?.getBoundingClientRect()
  return rect && Math.max(rect.top, viewport?.top ?? 0, headerBottom) < Math.min(rect.bottom, viewport?.bottom ?? window.innerHeight) &&
    Math.max(rect.left, viewport?.left ?? 0) < Math.min(rect.right, viewport?.right ?? window.innerWidth)
}

// Only the mounted full transcript knows whether the reader has reached
// Latest. Neither a sessions.live event nor a successful subscribe is a read.
export function useVisibleResult(tab: Ref<Tab | null>, following: Ref<boolean>, scroller: Ref<HTMLElement | null>) {
  const current = computed(() => {
    const id = tab.value?.logicalId
    return id ? inbox.value?.items.find(i => i.logicalId === id) : undefined
  })
  function acknowledge() {
    const view = tab.value
    if (!view?.explicit || view !== activeTab.value || onInbox.value || view.phase !== 'ready' ||
        !view.logicalId || !view.session || view.actionVersions === null || !isOpen() || !initialLive.value) return
    const visit = view.explicit
    const result = current.value
    const seen = observed.get(view)
    if (!result?.version && seen?.visit === visit) return
    const snap = view.snapshot
    const meta = snap?.meta
    if (!snap || !meta || meta.session !== view.session || meta.logicalId !== view.logicalId) return
    const last = snap.items.at(-1)
    const index = (snap.itemBase ?? 0) + snap.items.length - 1
    const tail = last && !last.running ? index + ':' + last.id : undefined
    // Remember the tail on entry even if there was no result to mark.
    // Do not advance it when the final patch beats the result feed.
    const remember = (version: string) => observed.set(view, {
      visit, version, session: view.session, revision: snap.revision, tail,
    })
    if (!result?.version) {
      remember('')
      return
    }
    if (result.manual || (result.session && result.session !== view.session) ||
        (result.kind !== 'unread' && result.kind !== 'error')) return

    // Record attempts, not just successes: only a new visit can retry a mark.
    if (seen?.version === result.version && seen.visit === visit) return
    const previous = seen?.session === view.session && seen.version !== result.version ? seen : undefined
    if (previous?.revision === snap.revision || meta.status === 'working' || meta.status === 'waiting' ||
        meta.busy || meta.working?.active || meta.compacting ||
        meta.dialogs?.length || view.sending || view.pending) return
    const live = liveByLogicalId(view.logicalId)
    if (live && (live.session !== view.session || live.bindingEpoch !== meta.bindingEpoch ||
        (live.lastUserAt ?? 0) > (meta.lastUserAt ?? 0) || live.modified > meta.modified)) return
    if (last?.running || last?.deferredBytes) return

    const el = scroller.value
    if (!el?.isConnected || !following.value || ui.drawerOpen || ui.layers.length || (compact.value && ui.inspector.length) ||
        document.hidden || !document.hasFocus() || !el.clientHeight || el.scrollHeight - el.scrollTop - el.clientHeight >= 24) return
    if (result.kind === 'unread') {
      // A metadata patch or a repeated suffix isn't a new answer.
      if (last?.role !== 'assistant' || last.error || previous?.tail === tail ||
          (!last.text?.trim() && !last.images?.length)) return
      const reply = el.querySelector(`[data-role="reply"][data-item-index="${index}"]`)
      const header = el.closest('main')?.querySelector(':scope > header')
      if (!visible(reply, el.getBoundingClientRect(), header?.getBoundingClientRect().bottom)) return
    } else {
      // The tail may be an earlier error. Only WorkingLine shows this exit.
      if (meta.phase !== 'failed' || meta.readOnly ||
          !visible(el.closest('main')?.querySelector('[role="status"][data-state="error"]'))) return
    }

    remember(result.version)
    void markRead(chatId(), view.logicalId, result.version).catch(() => {})
  }

  watchPostEffect(cleanup => {
    if (!scroller.value || !tab.value?.explicit) return
    acknowledge()
    if (!current.value?.version || current.value.manual) return
    window.addEventListener('focus', acknowledge)
    document.addEventListener('visibilitychange', acknowledge)
    cleanup(() => {
      window.removeEventListener('focus', acknowledge)
      document.removeEventListener('visibilitychange', acknowledge)
    })
  })
  return acknowledge // also check on viewport scroll and resize
}
