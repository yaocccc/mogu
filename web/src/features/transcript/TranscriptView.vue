<script setup lang="ts">
import { buildBlocks, type Block, type BlockLayout } from './blocks'
import { narrow } from '@/lib/media'
import { useVisibleResult } from '@/features/inbox/visible'
import { computed, watch } from 'vue'
import { COLUMN_CLASS, type TranscriptProps } from '@/ext'
import { activeTab, displayEchoes, sessionViewport, tabBySession } from '@/stores/sessions'
import { useHistory, useLiveTail } from './history'
import { useViewport } from './viewport'
import HistoryControl from './HistoryControl.vue'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import InlineDialogs from '@/features/dialogs/InlineDialogs.vue'
import { ui } from '@/stores/ui'
import { recordRun, runStatsFor } from './stats'
import UserMessage from './UserMessage.vue'
import ImageStrip from './ImageStrip.vue'
import TurnView from './TurnView.vue'
import SystemView from './SystemView.vue'
import OtherView from './OtherView.vue'

/**
 * The conversation. Props are frozen (TranscriptProps in src/ext): read-only
 * views reuse this component without a tab.
 *
 * Items are laid out into blocks (blocks.ts) that keep their identity while
 * unchanged, so streaming re-renders only the block that grows. The view
 * follows new output while it is at the bottom; scrolling up by hand stops
 * following and shows "Latest"; scrolling back down (or the button) resumes.
 * Each tab keeps its own scroll position.
 */
const props = withDefaults(defineProps<TranscriptProps>(), { readonly: false, session: '' })

const tab = computed(() => (props.readonly ? null : (tabBySession(props.session) ?? (props.session ? null : activeTab.value))))
const meta = computed(() => tab.value?.snapshot?.meta)
const echoes = computed(() => displayEchoes(tab.value))
const submitting = computed(() => !!tab.value?.sending)

// ---- layout ----

// A new snapshot can carry replacements in the same raw items array.
const transcript = computed(() => ({ items: props.items ?? [], itemBase: tab.value?.snapshot?.itemBase ?? 0 }))
const refreshing = useLiveTail(tab, transcript)
const layout = computed<BlockLayout>((previous) => {
  const { items, itemBase } = transcript.value
  const visible = refreshing.value ? [...items.slice(0, -1), refreshing.value.item] : items
  return buildBlocks(visible, previous, { thinking: ui.showThinking, itemBase })
})
const blocks = computed(() => layout.value.blocks)

// User bubbles and summaries both leave 1.5rem below them. The preceding
// turn reserves that same space for its action row, without another margin.
function isBoundary(block?: Block) {
  return block?.kind === 'user' || block?.kind === 'system'
}

// ---- run stats ----

const statsKey = computed(() => (tab.value ? tab.value.logicalId || tab.value.file || tab.value.session : ''))
const systemScope = computed(() => (tab.value ? (tab.value.logicalId || tab.value.file || tab.value.id) : props.session) + '\0')
const runStats = computed(() => !narrow.value && statsKey.value ? runStatsFor(statsKey.value) : undefined)
watch(
  [statsKey, () => meta.value?.working, () => props.items],
  ([key, w, items]) => recordRun(key, w, items ?? []),
  { immediate: true },
)

/** Blocks far from the end are skipped by the browser while off screen. */
const LIVE_TAIL = 30
function lazyClass(i: number): string {
  return i < blocks.value.length - LIVE_TAIL ? 'mg-lazy' : ''
}

// ---- scrolling ----

const anonymous = sessionViewport(null)
const viewport = computed(() => {
  if (tab.value) return sessionViewport(tab.value)
  return props.readonly && props.session ? sessionViewport(null, props.session) : anonymous
})
const tail = computed(() => {
  const { items, itemBase } = transcript.value
  const last = items[items.length - 1]
  return [itemBase + items.length, last?.id, last?.text?.length ?? 0, echoes.value.length, echoes.value.at(-1)?.operationId, meta.value?.busy] as const
})
const { scroller, following, unseen, toBottom, onScroll, onWheel, intent, onKey, onCodeFold } =
  useViewport(viewport, blocks, submitting, tail, () => {
    measureSoon()
    acknowledge()
  })
const measureSoon = useHistory(tab, scroller, following)
const acknowledge = useVisibleResult(tab, following, scroller)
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
      @click="onCodeFold"
    >
      <div ref="content" class="mg-transcript-start pb-4" :class="COLUMN_CLASS">
        <div data-testid="transcript-column">
        <HistoryControl v-if="transcript.itemBase > 0 && tab" :tab="tab" />
        <div
          v-for="(block, i) in blocks" :key="block.key"
          class="mg-row" :class="[lazyClass(i), block.kind === 'deferred' && 'mg-history-stub']"
          :data-history-block="block.key" :data-item-index="block.index"
          :data-history-index="block.kind === 'deferred' ? block.index : undefined"
        >
          <HistoryControl v-if="block.kind === 'deferred'" :tab="tab" :block="block" />
          <UserMessage v-else-if="block.kind === 'user'" :block="block" :tab="tab" :session="session" :readonly="readonly" />
          <TurnView
            v-else-if="block.kind === 'turn'" :block="block" :tab="tab" :session="session" :readonly="readonly" :run-stats="runStats"
            :before-boundary="isBoundary(blocks[i + 1]) || (i === blocks.length - 1 && echoes.length > 0)"
            :class="isBoundary(blocks[i - 1]) && '[&>*:first-child]:mt-0'"
          />
          <SystemView v-else-if="block.kind === 'system'" :key="tab?.id || session" :block="block" :scope="systemScope" :class="blocks[i - 1]?.kind !== 'turn' && !isBoundary(blocks[i - 1]) && 'mt-6'" />
          <OtherView v-else :block="block" />
        </div>
        <!-- Keep the refresh in the normal viewport-driven chunk queue without a visible skeleton. -->
        <div v-if="refreshing" class="mg-history-stub" :data-history-index="refreshing.index" aria-busy="true" />
        <template v-if="tab && !readonly">
          <div v-for="echo in echoes" :key="echo.operationId" class="mb-6 flex flex-col items-end gap-1.5" data-testid="pending">
            <ImageStrip v-if="echo.images?.length" :images="echo.images" align="right" :class="echo.sending && 'opacity-60'" />
            <div v-if="echo.text" class="max-w-[85%] whitespace-pre-wrap break-words rounded-bubble bg-user px-4 py-2 text-body sm:max-w-[80%]" :class="echo.sending && 'opacity-60'">{{ echo.text }}</div>
            <span v-if="echo.sending" role="status" class="flex items-center gap-1.5 text-caption text-muted">
              <Spinner /> {{ t('Sending…', '正在发送…') }}
            </span>
          </div>
          <InlineDialogs :tab="tab" :session="tab.session" :readonly="false" />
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
/* Remember the live row's height before it can be skipped, without
   preventing adjacent margins from collapsing in the live tail. */
.mg-row {
  contain-intrinsic-size: auto 160px;
}
.mg-lazy {
  content-visibility: auto;
}
</style>
