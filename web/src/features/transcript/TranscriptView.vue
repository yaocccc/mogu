<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { COLUMN_CLASS, GUTTER_VAR, type TranscriptProps } from '@/ext'
import { activeTab, tabBySession, tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon, Region } from '@/ui'
import { ui } from '@/stores/ui'
import { buildBlocks, type Block, type BlockCache } from './blocks'
import { recordRun, runStatsFor } from './stats'
import UserMessage from './UserMessage.vue'
import TurnView from './TurnView.vue'
import SystemView from './SystemView.vue'
import OtherView from './OtherView.vue'
import QueuedMessages from './QueuedMessages.vue'

/**
 * The conversation. Props are frozen (TranscriptProps in src/ext): Worker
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
const pending = computed(() => tab.value?.pending ?? '')

// ---- layout ----

let cache: BlockCache | undefined
const blocks = computed<Block[]>(() => {
  const r = buildBlocks(props.items ?? [], cache, { thinking: ui.showThinking })
  cache = r.cache
  return r.blocks
})

// ---- run stats ----

const statsKey = computed(() => (tab.value ? tab.value.file || tab.value.session : ''))
watch(
  () => [statsKey.value, meta.value?.working] as const,
  ([key, w]) => recordRun(key, w, props.items ?? []),
  { immediate: true },
)
function statsOf(block: Block): string {
  if (block.kind !== 'turn' || !statsKey.value) return ''
  const m = runStatsFor(statsKey.value)
  if (!m) return ''
  for (let i = block.items.length - 1; i >= 0; i--) {
    const s = m.get(block.items[i].id)
    if (s) return s
  }
  return ''
}

/** Blocks far from the end are skipped by the browser while off screen. */
const LIVE_TAIL = 30
function lazyClass(i: number): string {
  return i < blocks.value.length - LIVE_TAIL ? 'mg-lazy' : ''
}

// ---- scrolling ----

const scroller = ref<HTMLElement | null>(null)
const content = ref<HTMLElement | null>(null)
const following = ref(true)
const unseen = ref(false)
let intentAt = 0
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
  intentAt = 0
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
}
function onKey(e: KeyboardEvent) {
  intent()
  if (['PageUp', 'ArrowUp', 'Home'].includes(e.key)) following.value = false
}
function onScroll() {
  const el = scroller.value
  if (!el) return
  if (distance(el) < 24) {
    following.value = true
    unseen.value = false
  } else if (performance.now() - intentAt < 600) following.value = false
  snapshot()
}

// ---- keeping the view still ----
// When something above the view changes height (a tool card folding by
// itself, a group opening) while the user reads further up, the text on
// screen must not move. The browser's own scroll anchoring does not hold
// here, so the transcript keeps its own: the first element that starts at
// or below the top of the view, and where it was.
let anchor: { el: Element; top: number } | null = null

/** The first element starting inside the view, looking into the block at its top edge. */
function firstInView(top: number): Element | null {
  const col = content.value?.firstElementChild
  if (!col) return null
  const blocks = col.children
  // Blocks are stacked: find the first whose bottom is below the top edge.
  let lo = 0
  let hi = blocks.length - 1
  let at = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (blocks[mid].getBoundingClientRect().bottom > top) {
      at = mid
      hi = mid - 1
    } else lo = mid + 1
  }
  if (at < 0) return null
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
  if (!el || following.value) {
    anchor = null
    return
  }
  const top = el.getBoundingClientRect().top
  const found = firstInView(top)
  anchor = found ? { el: found, top: found.getBoundingClientRect().top - top } : null
}

// Showing or hiding thinking (/thoughts) removes elements above and inside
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
    if (next) anchor = { el: next, top: think.getBoundingClientRect().top - el.getBoundingClientRect().top }
  },
  { flush: 'pre' },
)
watch(
  () => ui.showThinking,
  () => nextTick(() => (following.value ? toBottom() : restore())),
  { flush: 'post' },
)

/** After content changed height: put the anchor back where it was. */
function restore() {
  const el = scroller.value
  if (!el || following.value || !anchor || !anchor.el.isConnected) return snapshot()
  const top = el.getBoundingClientRect().top
  const delta = anchor.el.getBoundingClientRect().top - top - anchor.top
  if (Math.abs(delta) > 0.5) el.scrollTop += delta
  snapshot()
}

// The scroll bar narrows the column; the composer below copies the width it
// takes (GUTTER_VAR) so both columns line up exactly. Recordings in the
// details pane do not set it.
function syncGutter() {
  const el = scroller.value
  if (props.readonly || !el) return
  document.documentElement.style.setProperty(GUTTER_VAR, Math.max(0, el.offsetWidth - el.clientWidth) + 'px')
}

onMounted(() => {
  toBottom()
  syncGutter()
  if (typeof ResizeObserver !== 'undefined' && content.value) {
    observer = new ResizeObserver(() => {
      syncGutter()
      if (following.value) toBottom()
      else restore()
    })
    observer.observe(content.value)
    if (scroller.value) observer.observe(scroller.value)
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
  if (!props.readonly) document.documentElement.style.removeProperty(GUTTER_VAR)
})

// Switching tabs: remember where the old one was, restore the new one.
watch(
  viewKey,
  (_, old) => {
    const el = scroller.value
    if (el && old) positions.set(old, { top: el.scrollTop, following: following.value })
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

// Sending a message from here returns to the end.
watch(pending, (text, old) => {
  if (text && !old) nextTick(() => toBottom())
})

// New output: follow it, or mark it as unseen.
const tail = computed(() => {
  const items = props.items ?? []
  const last = items[items.length - 1]
  return [items.length, last?.id, last?.text?.length ?? 0, pending.value, meta.value?.busy] as const
})
watch(
  tail,
  () => {
    if (following.value) nextTick(() => toBottom())
    else unseen.value = true
  },
  { flush: 'post' },
)
</script>

<template>
  <div class="absolute inset-0 flex flex-col">
    <div
      ref="scroller"
      class="min-h-0 flex-1 overflow-y-auto [overflow-anchor:none] [scrollbar-gutter:stable]"
      tabindex="-1"
      data-testid="transcript"
      @scroll.passive="onScroll"
      @wheel.passive="onWheel"
      @touchstart.passive="intent"
      @touchmove.passive="intent"
      @pointerdown="intent"
      @keydown="onKey"
    >
      <div ref="content" class="pt-6 pb-4" :class="COLUMN_CLASS">
        <div data-testid="transcript-column">
        <template v-for="(block, i) in blocks" :key="block.key">
          <div :class="lazyClass(i)">
            <UserMessage v-if="block.kind === 'user'" :block="block" :tab="tab" :session="session" :readonly="readonly" />
            <TurnView v-else-if="block.kind === 'turn'" :block="block" :tab="tab" :session="session" :readonly="readonly" :stats="statsOf(block)" />
            <SystemView v-else-if="block.kind === 'system'" :block="block" />
            <OtherView v-else :block="block" />
          </div>
        </template>
        <template v-if="tab && !readonly">
          <div v-if="pending" class="mb-5 flex justify-end" data-testid="pending">
            <div class="max-w-[85%] whitespace-pre-wrap break-words rounded-bubble rounded-br-control bg-user px-4 py-2 text-body opacity-70 sm:max-w-[80%]">{{ pending }}</div>
          </div>
          <QueuedMessages :tab="tab" />
          <Region id="transcript.after" :tab="tab" :session="tab.session" :readonly="false" />
        </template>
        </div>
      </div>
    </div>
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
/* Off-screen blocks far from the end skip layout and paint until needed. */
.mg-lazy {
  content-visibility: auto;
  contain-intrinsic-size: auto 160px;
}
</style>
