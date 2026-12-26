import { computed, onBeforeUnmount, shallowRef, watch, type Ref } from 'vue'
import { plainLines } from '@/lib/format'
import { deferredCard } from '@/lib/toolStatus'
import type { Item } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { activeTab, type Tab } from '@/stores/sessions'
import { historyFailed, historyViewport } from '@/stores/sessionHistory'
import { isToolItem } from './blocks'
import { firstBelow } from './viewport'

export function useHistory(tab: Ref<Tab | null>, scroller: Ref<HTMLElement | null>, following: Ref<boolean>) {
  // Measure wrappers (including content-visibility:auto ones) only once per frame.
  let frame = 0
  function measureSoon() {
    if (frame || !tab.value) return
    frame = requestAnimationFrame(() => {
      frame = 0
      const el = scroller.value
      const cur = tab.value
      if (!el || !cur) return
      const hasOlder = (cur.snapshot?.itemBase ?? 0) > 0
      const stubs = el.getElementsByClassName('mg-history-stub')
      if (!hasOlder && !stubs.length) {
        historyViewport(cur, [], false)
        return
      }
      const h = el.clientHeight
      if (!h) return
      const hits: { index: number; distance: number }[] = []
      if (stubs.length) {
        const top = el.getBoundingClientRect().top
        for (let i = firstBelow(stubs, top - h); i < stubs.length; i++) {
          const node = stubs[i] as HTMLElement
          const r = node.getBoundingClientRect()
          if (r.top > top + 2 * h) break
          hits.push({ index: Number(node.dataset.historyIndex), distance: Math.abs((r.top + r.bottom) / 2 - top - h / 2) })
        }
      }
      const lead = following.value ? h : 2 * h
      historyViewport(cur, hits.sort((a, b) => a.distance - b.distance).map(v => v.index), hasOlder && el.scrollTop <= lead)
    })
  }
  watch([() => tab.value?.snapshot, () => tab.value?.phase], measureSoon, { flush: 'post' })
  onBeforeUnmount(() => {
    cancelAnimationFrame(frame)
    if (tab.value) historyViewport(tab.value, [], false)
  })
  return measureSoon
}

export function deferredPreview(item: Item): string {
  if (item.role !== 'user' && item.role !== 'assistant' && !isToolItem(item)) return ''
  const text = plainLines(item.text)
  return text.trim() ? text : ''
}

export function useLiveTail(tab: Ref<Tab | null>, transcript: Ref<{ items: readonly Item[]; itemBase: number }>) {
  // A large running tool can alternate between a full item and a deferred
  // marker on each window reset. Hold just its last render, never its data in
  // the new snapshot: history reads must still validate the new revision.
  const liveTail = shallowRef<{ item: Item; index: number }>()
  watch([activeTab, () => tab.value?.session, () => tab.value?.logicalId, () => connection.generation, () => connection.state], () => {
    liveTail.value = undefined
  }, { flush: 'sync' })
  watch(transcript, ({ items, itemBase }) => {
    const item = items.at(-1)
    const owner = tab.value
    if (!owner || owner !== activeTab.value || !owner.session || owner.phase !== 'ready' || connection.state !== 'open' ||
        !item?.running || !item.id || !isToolItem(item) || item.toolSummary || item.error) {
      liveTail.value = undefined
      return
    }
    const index = itemBase + items.length - 1
    const last = liveTail.value
    if (!item.deferredBytes || deferredCard(item)) liveTail.value = { item, index }
    else if (deferredPreview(item) || !last || last.index !== index || last.item.id !== item.id || last.item.role !== item.role ||
             last.item.source !== item.source ||
             (item.toolId && item.toolId !== last.item.toolId) || (item.toolName && item.toolName !== last.item.toolName)) {
      liveTail.value = undefined
    }
  }, { immediate: true })
  const refreshing = computed(() => {
    const last = liveTail.value
    const item = transcript.value.items.at(-1)
    return last && item?.deferredBytes && !deferredCard(item) && tab.value && !historyFailed(tab.value, last.index) ? last : undefined
  })
  // An uninterrupted stream can postpone the history reader's quiet period.
  // Don't keep displaying an old progress report indefinitely in that case.
  watch(refreshing, (last, _, cleanup) => {
    if (!last) return
    const timer = setTimeout(() => { liveTail.value = undefined }, 15000)
    cleanup(() => clearTimeout(timer))
  })
  return refreshing
}
