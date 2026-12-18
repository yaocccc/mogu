<script lang="ts">
import type { Item } from '@/protocol/types'
import { deferredCard } from '@/lib/toolStatus'
import { buildBlocks, isToolItem, sameItems, type Block, type BlockLayout, type LayoutOptions } from './blocks'

interface TranscriptLayout extends BlockLayout {
  prefix: Item[]
}

export function layoutTranscript(items: readonly Item[], previous: TranscriptLayout | undefined, opts: Required<LayoutOptions>): TranscriptLayout {
  // Only a final turn has a safe cut: the preceding item cannot join it.
  if (previous?.prefix.length && previous.thinking === opts.thinking &&
      previous.blocks[0].index === opts.itemBase && items.length > previous.prefix.length &&
      sameItems(previous.prefix, items, 0, previous.prefix.length)) {
    const last = previous.blocks.at(-1)!
    const prior = { blocks: [last], thinking: opts.thinking }
    const tail = buildBlocks(items.slice(previous.prefix.length), prior, { ...opts, itemBase: last.index })
    if (tail.blocks.length === 1 && tail.blocks[0].kind === 'turn') {
      if (tail.blocks[0] === last) return previous
      const blocks = previous.blocks.slice()
      blocks[blocks.length - 1] = tail.blocks[0]
      return { ...previous, blocks }
    }
  }
  const layout = buildBlocks(items, previous, opts)
  const last = layout.blocks.at(-1)
  // Keep our own identities: a producer can replace entries in the same array.
  const prefix = last?.kind === 'turn' ? items.slice(0, last.index - opts.itemBase) : []
  return { ...layout, prefix }
}
</script>

<script setup lang="ts">
import { narrow } from '@/lib/media'
import { routeLabel } from '@/stores/routes'
import { handoffCaption } from './handoff'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { connection } from '@/stores/connection'
import { COLUMN_CLASS, type TranscriptProps } from '@/ext'
import { activeTab, tabBySession, tabMeta } from '@/stores/sessions'
import { historyFailed, historyRead, historyViewport, loadDeferred, loadOlder } from '@/stores/sessionHistory'
import { t } from '@/lib/i18n'
import { Icon, Region } from '@/ui'
import { ui } from '@/stores/ui'
import { moveGroupFolds } from './folds'
import { foldScope } from '@/ui/folds'
import { recordRun, runStatsFor } from './stats'
import UserMessage from './UserMessage.vue'
import ImageStrip from './ImageStrip.vue'
import TurnView from './TurnView.vue'
import SystemView from './SystemView.vue'
import OtherView from './OtherView.vue'
import QueuedMessages from './QueuedMessages.vue'

/**
 * The conversation. Props are frozen (TranscriptProps in src/ext): sub-session
 * recordings reuse this view read-only, without a tab.
 *
 * Items are laid out into blocks (blocks.ts) that keep their identity while
 * unchanged, so streaming re-renders only the block that grows. The view
 * follows new output while it is at the bottom; scrolling up by hand stops
 * following and shows "Latest"; scrolling back down (or the button) resumes.
 * Each tab keeps its own scroll position.
 */
const props = withDefaults(defineProps<TranscriptProps>(), { readonly: false, session: '' })

const tab = computed(() => (props.readonly ? null : (tabBySession(props.session) ?? (props.session ? null : activeTab.value))))
const meta = computed(() => tabMeta(tab.value))
const pending = computed(() => tab.value?.firstEcho?.text ?? tab.value?.pending ?? '')

// ---- layout ----

// A new snapshot can carry replacements in the same raw items array.
const transcript = computed(() => ({ items: props.items ?? [], itemBase: tab.value?.snapshot?.itemBase ?? 0 }))
const loading = computed(() => !!historyRead.value && historyRead.value.tab === tab.value?.id)
// Measure wrappers (including content-visibility:auto ones) only once per frame.
let frame = 0
function measureSoon() {
  if (frame || props.readonly) return
  frame = requestAnimationFrame(() => {
    frame = 0
    const el = scroller.value
    if (!el || !tab.value || !el.clientHeight) return
    const top = el.getBoundingClientRect().top
    const h = el.clientHeight
    const stubs = el.getElementsByClassName('mg-history-stub')
    const hits: { index: number; distance: number }[] = []
    for (let i = firstBelow(stubs, top - h); i < stubs.length; i++) {
      const node = stubs[i] as HTMLElement
      const r = node.getBoundingClientRect()
      if (r.top > top + 2 * h) break
      hits.push({ index: Number(node.dataset.historyIndex), distance: Math.abs((r.top + r.bottom) / 2 - top - h / 2) })
    }
    const lead = following.value ? h : 2 * h
    historyViewport(tab.value, hits.sort((a, b) => a.distance - b.distance).map(v => v.index), el.scrollTop <= lead)
  })
}
watch([() => tab.value?.snapshot, () => tab.value?.phase], measureSoon, { flush: 'post' })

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
  else if (!last || last.index !== index || last.item.id !== item.id || last.item.role !== item.role ||
           last.item.segmentId !== item.segmentId || last.item.source !== item.source ||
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

const layout = computed<TranscriptLayout>((previous) => {
  const { items, itemBase } = transcript.value
  const visible = refreshing.value ? [...items.slice(0, -1), refreshing.value.item] : items
  return layoutTranscript(visible, previous, { thinking: ui.showThinking, itemBase })
})
const blocks = computed(() => layout.value.blocks)

// Only the first existing run can acquire a different first call on prepend.
// Match the retained item itself, not a possibly reused ID after reconnect.
watch([blocks, tab], ([next, owner], [prev, oldOwner]) => {
  const head = prev[0]
  if (!owner || owner !== oldOwner || head?.kind !== 'turn' || !next.length || next[0].index >= head.index) return
  const group = head.parts[0]
  if (group?.kind !== 'tools') return
  for (const block of next) {
    if (block.index > head.index) break
    if (block.kind !== 'turn' || block.index + block.items.length <= head.index) continue
    const merged = block.parts.find(p => p.kind === 'tools' && p.items.includes(group.items[0]))
    if (merged && merged.key !== group.key) moveGroupFolds(foldScope({ ...props, tab: owner }), group.key, merged.key)
  }
})

// User bubbles and summaries both leave 1.5rem below them. The preceding
// turn reserves that same space for its action row, without another margin.
function isBoundary(block?: Block) {
  return block?.kind === 'user' || block?.kind === 'system'
}
const hasPending = computed(() => !!(pending.value || tab.value?.firstEcho?.images?.length))

// ---- run stats ----

const statsKey = computed(() => (tab.value ? tab.value.file || tab.value.session : ''))
const runStats = computed(() => !narrow.value && statsKey.value ? runStatsFor(statsKey.value) : undefined)
watch(
  [statsKey, () => meta.value?.working, () => props.items],
  ([key, w, items]) => recordRun(key, w, items ?? []),
  { immediate: true },
)
function firstItem(b: Block) { return b.kind === 'turn' ? b.items[0] : b.item }
function startsSegment(item: Item, i: number) {
  return item.segmentId && (!i || firstItem(blocks.value[i - 1]).segmentId !== item.segmentId)
}

/** Blocks far from the end are skipped by the browser while off screen. */
const LIVE_TAIL = 30
function lazyClass(i: number): string {
  return i < blocks.value.length - LIVE_TAIL ? 'mg-lazy' : ''
}

// Ordinary rows depend on their neighbours for spacing. Leave translated
// source/gap labels and reactive history controls out of the memo cache.
const rowContext = computed(() => [tab.value, props.session, props.readonly, runStats.value, hasPending.value])
function rowMemo(block: Block, i: number) {
  const item = firstItem(block)
  if (block.kind === 'deferred' || startsSegment(item, i) || item.historyGap) return [{}]
  const rows = blocks.value
  return [block, rows[i - 1], rows[i + 1], lazyClass(i), rowContext.value]
}

// ---- scrolling ----

const scroller = ref<HTMLElement | null>(null)
const content = ref<HTMLElement | null>(null)
const following = ref(true)
const unseen = ref(false)
// Zero is a recent timestamp during the first 600 ms of a page. A layout
// change can scroll the view before the resize callback.
let intentAt: number | undefined
let observer: ResizeObserver | undefined

const positions = new Map<string, { top: number; following: boolean }>()
const viewKey = computed(() => (props.readonly ? 'readonly:' + props.session : (tab.value?.id ?? props.session)))

function distance(el: HTMLElement): number {
  return el.scrollHeight - el.scrollTop - el.clientHeight
}
function toBottom(smooth = false) {
  const el = scroller.value
  if (!el) return
  following.value = true
  unseen.value = false
  intentAt = undefined
  clearAnchor()
  if (smooth && typeof el.scrollTo === 'function') el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
  else el.scrollTop = el.scrollHeight
}
/** A gesture of the user: only those stop following (content growth never does). */
function intent() {
  intentAt = performance.now()
}
function onWheel(e: WheelEvent) {
  intent()
  if (e.deltaY < 0) following.value = false
  else if (e.deltaY > 0 && content.value?.style.marginBottom) toBottom()
}
function onKey(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing) return
  if (!['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '].includes(e.key)) return
  if (e.target instanceof Element) {
    const control = e.target.closest('input, textarea, select, [contenteditable], dialog, [role="dialog"], [data-testid="inline-dialogs"]')
    if (control && scroller.value?.contains(control)) return
    if (e.key === ' ' && e.target.closest('button, [role="button"]')) return
  }
  intent()
  if (['PageUp', 'ArrowUp', 'Home'].includes(e.key) || (e.key === ' ' && e.shiftKey)) following.value = false
  else if (content.value?.style.marginBottom) toBottom()
}
function onScroll() {
  const el = scroller.value
  if (!el) return
  measureSoon()
  // The clamp can dispatch scroll *before* ResizeObserver. Neither it nor
  // the scroll event for our own correction means the reader went to Latest.
  if (clamped(el)) return restore()
  if (anchor?.scrollTop === el.scrollTop) return
  if (distance(el) < 24 && (!anchor || el.scrollTop > anchor.scrollTop)) {
    following.value = true
    unseen.value = false
  } else if (intentAt !== undefined && performance.now() - intentAt < 600) following.value = false
  if (content.value?.style.marginBottom) fitAnchor(el, el.scrollTop)
  snapshot()
}

// ---- keeping the view still ----
// When something above the view changes height (a tool card folding by
// itself, a group opening) while the user reads further up, the text on
// screen must not move. The browser's own scroll anchoring does not hold
// here, so the transcript keeps its own: the first element that starts at
// or below the top of the view, and where it was.
let anchor: { el: Element; top: number; scrollTop: number } | null = null

function clearAnchor() {
  anchor = null
  if (content.value?.style.marginBottom) content.value.style.marginBottom = ''
}

// A fold forced us to the end if the previous offset is no longer reachable.
function clamped(el: HTMLElement) {
  return anchor && anchor.scrollTop > el.scrollHeight - el.clientHeight + 0.5 && distance(el) < 1
}

// Stacked wrappers, in document order. Don't force layout of every lazy
// block just to find the reading anchor or the nearby placeholders.
function firstBelow(nodes: HTMLCollection, top: number) {
  let lo = 0, hi = nodes.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (nodes[mid].getBoundingClientRect().bottom > top) hi = mid
    else lo = mid + 1
  }
  return lo
}

/** The first element starting inside the view, looking into the block at its top edge. */
function firstInView(top: number): Element | null {
  const blocks = content.value?.firstElementChild?.children
  if (!blocks) return null
  let at = firstBelow(blocks, top)
  if (at === blocks.length) return null
  if (blocks[at].hasAttribute('data-history-control') && at + 1 < blocks.length) at++
  let el: Element = blocks[at]
  for (let depth = 0; depth < 8; depth++) {
    if (el.getBoundingClientRect().top >= top - 0.5) return el
    let next: Element | null = null
    for (const child of Array.from(el.children)) {
      const r = child.getBoundingClientRect()
      // Sticky, fixed and absolute elements do not move with the text.
      if (r.height === 0 || /^(sticky|fixed|absolute)$/.test(getComputedStyle(child).position)) continue
      if (r.top >= top - 0.5 || r.bottom > top) {
        next = child
        break
      }
    }
    if (!next) break
    el = next
  }
  return el.getBoundingClientRect().top >= top - 0.5 ? el : blocks[at + 1] ?? null
}

function snapshot() {
  const el = scroller.value
  if (!el || following.value) return clearAnchor()
  const top = el.getBoundingClientRect().top
  const found = firstInView(top)
  anchor = found ? { el: found, top: found.getBoundingClientRect().top - top, scrollTop: el.scrollTop } : null
}

// Showing or hiding thinking (Settings) removes elements above and inside
// the view. Keep the text on screen still: when the anchor sits in a
// thinking block that is about to go, anchor on what follows it instead,
// at the place the thinking block started.
watch(
  () => ui.showThinking,
  () => {
    snapshot()
    const el = scroller.value
    const think = anchor?.el.closest('[data-role="thinking"]')
    if (!el || !anchor || !think) return
    let next: Element | null = null
    for (let cur: Element | null = think; cur && cur !== content.value && !next; cur = cur.parentElement) {
      let sib = cur.nextElementSibling
      while (sib?.matches('[data-role="thinking"]')) sib = sib.nextElementSibling
      next = sib
    }
    if (next) anchor = { ...anchor, el: next, top: think.getBoundingClientRect().top - el.getBoundingClientRect().top }
  },
  { flush: 'pre' },
)
watch(
  () => ui.showThinking,
  () => nextTick(() => (following.value ? toBottom() : restore())),
  { flush: 'post' },
)

// When the lost height was below the reader, the anchor itself may now lie
// beyond the native scroll range. Keep only the missing space, reclaiming it
// as the reader scrolls up, output grows or following resumes.
function fitAnchor(el: HTMLElement, target: number) {
  const body = content.value
  if (!body || (!body.style.marginBottom && target <= el.scrollHeight - el.clientHeight)) return
  const missing = Math.ceil(target + el.clientHeight - body.offsetHeight)
  body.style.marginBottom = missing > 0 ? `${missing}px` : ''
}

/** After content changed height: put the anchor back where it was. */
function restore() {
  const el = scroller.value
  if (!el || following.value || !anchor || !anchor.el.isConnected) return snapshot()
  const top = el.getBoundingClientRect().top
  const delta = anchor.el.getBoundingClientRect().top - top - anchor.top
  const target = el.scrollTop + delta
  fitAnchor(el, target)
  if (Math.abs(delta) > 0.5) el.scrollTop = target
  snapshot()
}

// When a live row becomes lazy, its remembered height can exclude collapsed
// margins. Restore before a subsequent snapshot can capture that temporary shift.
watch(() => blocks.value.length, (length, previous) => {
  if (length <= previous || length <= LIVE_TAIL || following.value) return
  // A patch can arrive after a scroll step but before its scroll event.
  const el = scroller.value
  if (anchor && el && el.scrollTop !== anchor.scrollTop && !clamped(el)) snapshot()
  else restore()
}, { flush: 'post' })

onMounted(() => {
  toBottom()
  measureSoon()
  if (typeof ResizeObserver !== 'undefined' && content.value) {
    observer = new ResizeObserver(() => {
      if (following.value) toBottom()
      else restore()
      measureSoon()
    })
    observer.observe(content.value)
    if (scroller.value) observer.observe(scroller.value)
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
  cancelAnimationFrame(frame)
  if (tab.value) historyViewport(tab.value, [], false)
})

// Switching tabs: remember where the old one was, restore the new one.
watch(
  viewKey,
  (_, old) => {
    const el = scroller.value
    if (el && old) positions.set(old, { top: el.scrollTop, following: following.value })
    clearAnchor()
  },
  { flush: 'pre' },
)
watch(viewKey, (key) =>
  nextTick(() => {
    const saved = positions.get(key)
    const el = scroller.value
    unseen.value = false
    if (!saved || saved.following || !el) return toBottom()
    following.value = false
    el.scrollTop = saved.top
  }),
)

// Measure just before window replacement, not at request time: the reader
// may have moved during a slow chunk, page, or bounded resubscription.
watch(() => tab.value?.snapshot, (next, prev) => {
  const el = scroller.value
  if (!el || !next || !prev || next.meta.session !== prev.meta.session || next.items === prev.items ||
      (next.revision !== prev.revision && next.itemBase === prev.itemBase)) return
  if (following.value && distance(el) < 24) { nextTick(() => { if (following.value) toBottom() }); return }
  const key = viewKey.value
  const height = el.scrollHeight
  const top = el.scrollTop
  following.value = false
  snapshot()
  const saved = anchor
  // Materializing an assistant stub can merge adjacent turns and remount
  // their DOM. Keep a semantic part anchor as well as the exact DOM node.
  const part = saved?.el.closest<HTMLElement>('[data-history-part]') ?? saved?.el.querySelector<HTMLElement>('[data-history-part]')
  const partKey = part?.dataset.historyPart
  const partTop = part?.getBoundingClientRect().top ?? 0
  nextTick(() => {
    if (key !== viewKey.value || !el.isConnected || following.value) return
    // Prepending may merge the first assistant turn and replace its DOM.
    if (saved?.el.isConnected) { anchor = saved; restore() }
    else {
      const replacement = partKey && el.querySelector(`[data-history-part="${CSS.escape(partKey)}"]`)
      if (replacement) el.scrollTop += replacement.getBoundingClientRect().top - partTop
      else el.scrollTop = (next.itemBase ?? 0) < (prev.itemBase ?? 0) ? top + el.scrollHeight - height : top
      snapshot()
    }
  })
}, { flush: 'pre' })

// A routed send moves its pending text into the operation ledger in the same
// tick. Observe the transition synchronously, but scroll after DOM updates.
watch(pending, (text, old) => {
  if (text && !old) nextTick(() => toBottom())
}, { flush: 'sync' })

// New output: follow it, or mark it as unseen.
const tail = computed(() => {
  const { items, itemBase } = transcript.value
  const last = items[items.length - 1]
  return [itemBase + items.length, last?.id, last?.text?.length ?? 0, pending.value, meta.value?.busy] as const
})
watch(
  tail,
  (next, prev) => {
    if (prev && next.every((v, i) => v === prev[i])) return
    if (following.value) nextTick(() => toBottom())
    else unseen.value = true
  },
  { flush: 'post' },
)
</script>

<template>
  <div class="absolute inset-0 flex flex-col">
    <!-- Keep absolutely positioned content (including sr-only history labels)
         inside this scrollport so it cannot extend the mobile shell's scroll range. -->
    <div
      ref="scroller"
      class="relative min-h-0 flex-1 overflow-y-auto scroll-pt-(--mg-header-inset) focus-visible:outline-none [overflow-anchor:none]"
      tabindex="-1"
      data-testid="transcript" data-scroll-indicator="long"
      @scroll.passive="onScroll"
      @wheel.passive="onWheel"
      @touchstart.passive="intent"
      @touchmove.passive="intent"
      @pointerdown="intent"
      @keydown="onKey"
    >
      <div ref="content" class="mg-transcript-start pb-4" :class="COLUMN_CLASS">
        <div data-testid="transcript-column">
        <div v-if="transcript.itemBase > 0 && tab" data-history-control data-testid="history-top" class="mb-2 min-h-1 text-center text-caption text-muted">
          <button v-if="historyFailed(tab)" :disabled="loading" class="hover:text-fg" @click="loadOlder(tab)">{{ t('Retry earlier messages', '重试加载更早的消息') }}</button>
        </div>
        <div
          v-for="(block, i) in blocks" :key="block.key" v-memo="rowMemo(block, i)"
          class="mg-row" :class="[lazyClass(i), block.kind === 'deferred' && 'mg-history-stub']"
          :data-history-index="block.kind === 'deferred' ? block.index : undefined"
        >
          <div v-if="startsSegment(firstItem(block), i)" class="mb-3 border-t border-line pt-1 text-caption text-muted" data-testid="segment-source">{{ t('Source', '来源') }} · {{ routeLabel(firstItem(block)?.source) }}<span v-if="handoffCaption(firstItem(block))"> · {{ handoffCaption(firstItem(block)) }}</span></div>
          <p v-if="firstItem(block)?.historyGap" class="mb-4 text-meta text-warning">{{ t('History unavailable or not verified', '历史不可读或尚未核验') }} · {{ firstItem(block)?.historyGap }}</p>
          <div v-else-if="block.kind === 'deferred'" data-testid="history-deferred" data-role="deferred" :data-id="block.key" :aria-busy="loading && historyRead?.index === block.index" class="mb-4 space-y-2 rounded-card bg-hover px-4 py-3">
            <button v-if="tab && historyFailed(tab, block.index)" class="text-caption text-muted hover:text-fg" :disabled="loading" @click="loadDeferred(tab, block.index)">{{ t('Retry loading message', '重试加载消息') }}</button>
            <template v-else>
              <span class="sr-only">{{ t('Loading message…', '正在加载消息…') }}</span>
              <div class="h-2 w-4/5 rounded-full bg-line" /><div class="h-2 w-1/2 rounded-full bg-line" />
            </template>
          </div>
          <UserMessage v-else-if="block.kind === 'user'" :block="block" :tab="tab" :session="session" :readonly="readonly" />
          <TurnView
            v-else-if="block.kind === 'turn'" :block="block" :tab="tab" :session="session" :readonly="readonly" :run-stats="runStats"
            :before-boundary="isBoundary(blocks[i + 1]) || (i === blocks.length - 1 && hasPending)"
            :class="isBoundary(blocks[i - 1]) && '[&>*:first-child]:mt-0'"
          />
          <SystemView v-else-if="block.kind === 'system'" :block="block" :class="blocks[i - 1]?.kind !== 'turn' && !isBoundary(blocks[i - 1]) && 'mt-6'" />
          <OtherView v-else :block="block" />
        </div>
        <!-- Keep the refresh in the normal viewport-driven chunk queue without a visible skeleton. -->
        <div v-if="refreshing" class="mg-history-stub" :data-history-index="refreshing.index" aria-busy="true" />
        <template v-if="tab && !readonly">
          <div v-if="hasPending" class="mb-6 flex flex-col items-end gap-1.5" data-testid="pending">
            <ImageStrip v-if="tab.firstEcho?.images?.length" :images="tab.firstEcho.images" align="right" />
            <div v-if="pending" class="max-w-[85%] whitespace-pre-wrap break-words rounded-bubble bg-user px-4 py-2 text-body opacity-70 sm:max-w-[80%]">{{ pending }}</div>
          </div>
          <QueuedMessages :tab="tab" />
          <Region id="transcript.after" :tab="tab" :session="tab.session" :readonly="false" />
        </template>
        </div>
      </div>
    </div>
    <Region v-if="tab && tab === activeTab && !readonly" :key="tab.id" id="transcript.overlay" />
    <Transition enter-from-class="opacity-0 translate-y-1" leave-to-class="opacity-0 translate-y-1" enter-active-class="transition" leave-active-class="transition">
      <button
        v-if="!following"
        class="absolute bottom-3 left-1/2 flex -translate-x-1/2 items-center gap-1.5 rounded-full border border-line bg-elevated px-3 py-1 text-meta text-muted shadow-soft hover:text-fg"
        data-testid="latest"
        @click="toBottom(true)"
      >
        <span v-if="unseen" class="size-1.5 rounded-full bg-accent" aria-hidden="true" />
        <Icon name="chevron-down" :size="14" /> {{ t('Latest', '最新') }}
      </button>
    </Transition>
  </div>
</template>

<style scoped>
/* Remember the live row's height before it can be skipped, without
   preventing adjacent margins from collapsing in the live tail. */
.mg-row {
  contain-intrinsic-size: auto 160px;
}
.mg-lazy {
  content-visibility: auto;
}
</style>
