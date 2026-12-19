<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { Events, Methods, type PluginCard } from '@/protocol/types'
import { call, connection, onEvent } from '@/stores/connection'
import { bindingKey } from '@/stores/modelPreviews'
import { summaryIds } from '@/stores/pluginWidgets'
import { activeTab, isEmptyTab } from '@/stores/sessions'
import { ui } from '@/stores/ui'
import { Icon, Popover, Spinner } from '@/ui'
import SectionHeading from '../sidebar/SectionHeading.vue'
import { cardContent } from './cards'
import { readOnlyChecklist } from './display'
import DisplayBlocks from './DisplayBlocks.vue'

const props = defineProps<{ obscured?: boolean }>()
const id = useId()
const label = computed(() => t('Summary', '摘要'))
const popover = ref<InstanceType<typeof Popover>>()
const trigger = ref<HTMLButtonElement>()
const panel = ref<HTMLElement>()
const open = ref(false)
const available = computed(() => {
  const tab = activeTab.value
  return summaryIds.value.size > 0 && connection.state === 'open' && !!tab?.session &&
    tab.phase === 'ready' && !!tab.snapshot && !isEmptyTab(tab)
})
const cards = shallowRef<PluginCard[]>()
const failed = ref(false)
const sections = computed(() => cards.value?.map(card => ({
  card,
  checklist: card.blocks?.length === 1 ? readOnlyChecklist(card.blocks[0]) : undefined,
})))
const folded = ref(new Set<string>())
function toggleSection(id: string) {
  if (!folded.value.delete(id)) folded.value.add(id)
}

// The transcript shrinks as the editor grows or a side pane opens. Follow
// its bounds without taking space from either it or the composer.
const gap = 6
const room = ref<{ width: number; height: number }>()
const visible = computed(() => open.value && !props.obscured && (!room.value || room.value.height >= 32))
watch(visible, (shown, _, cleanup) => {
  if (!shown) return
  ui.summaryVisible = true
  cleanup(() => { ui.summaryVisible = false })
})
watch(panel, (el, _, cleanup) => {
  const button = trigger.value
  const area = button?.closest('main')?.querySelector('.mg-message-area')
  if (!el || !button || !area) return
  const update = () => {
    const bounds = area.getBoundingClientRect()
    room.value = {
      width: bounds.width - 24,
      height: bounds.bottom - button.getBoundingClientRect().bottom - gap - 8,
    }
    popover.value?.place()
  }
  update()
  if (typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(update)
  observer.observe(area)
  cleanup(() => observer.disconnect())
})
// The header can also move without resizing the message area.
watch([() => ui.sidebarSide, () => props.obscured], () => {
  if (open.value && !props.obscured) popover.value?.place()
}, { flush: 'post' })

function close() {
  open.value = false
  if (panel.value?.contains(document.activeElement)) trigger.value?.focus({ preventScroll: true })
}
function toggle() {
  if (open.value) return close()
  if (!available.value) return
  open.value = true
  void nextTick(() => panel.value?.focus({ preventScroll: true }))
}

// Keep one outstanding read even across a quick close/reopen. A new patch
// never postpones an already scheduled read, or discards a streaming result.
let generation = 0
let reading: number | undefined
let trailing = false
let nextRead = 0
let timer: ReturnType<typeof setTimeout> | undefined
function refresh() {
  if (!open.value || !available.value || timer !== undefined) return
  if (reading !== undefined) {
    trailing = true
    return
  }
  const wait = nextRead - Date.now()
  if (wait > 0) {
    timer = setTimeout(() => { timer = undefined; refresh() }, wait)
    return
  }
  void read()
}
async function read() {
  const tab = activeTab.value!
  const token = generation
  reading = token
  nextRead = Date.now() + 300
  try {
    const result = await call(Methods.SessionSummary, {
      session: tab.session, bindingEpoch: tab.snapshot!.meta.bindingEpoch ?? 0,
    })
    if (token !== generation) return
    cards.value = result.cards.filter(c => c && summaryIds.value.has(c.id) && typeof c.title === 'string' &&
      oneLine(c.title) && cardContent(c))
    failed.value = false
  } catch {
    if (token === generation) failed.value = true
  } finally {
    if (reading === token) {
      reading = undefined
      if (trailing) {
        trailing = false
        refresh()
      }
    }
  }
}
function reset() {
  generation++
  failed.value = false
  cards.value = undefined
  folded.value.clear()
}
function retry() {
  failed.value = false
  panel.value?.focus({ preventScroll: true })
  nextRead = 0
  refresh()
}

// See even short-lived subscribing/offline states, not just their final value.
watch([activeTab, available, () => activeTab.value?.logicalId, () => bindingKey(activeTab.value)], () => {
  close()
  reading = undefined // A different subscription need not wait for the old read.
}, { flush: 'sync' })
watch(open, (shown, _, cleanup) => {
  if (!shown) return
  const stop = watch(() => activeTab.value?.snapshot?.revision, refresh)
  const off = onEvent(Events.PluginsSummaryChanged, refresh)
  const offReload = onEvent(Events.PluginsChanged, () => {
    reset() // {} can replace a renderer without changing its registration
    refresh()
  })
  cleanup(() => {
    stop()
    off()
    offReload()
    reset()
    clearTimeout(timer)
    timer = undefined
    nextRead = 0
    trailing = false
  })
  refresh()
}, { flush: 'sync' })
</script>

<template>
  <Popover
    v-if="available" ref="popover" :open="open" pinned align="end" :gap="gap"
    :width="`min(20rem, 80vw, ${room?.width ?? 320}px)`" class="pointer-events-auto order-last shrink-0"
    :class="{ invisible: obscured }" :panel-class="visible ? 'pointer-events-auto' : 'invisible'" :escape="visible"
    @update:open="close"
  >
    <template #trigger>
      <button
        ref="trigger" type="button" :title="label" :aria-label="label" :aria-expanded="open" :aria-controls="open ? id : undefined"
        class="flex size-9 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg focus-visible:outline-2 focus-visible:outline-accent max-md:size-11"
        :class="open && 'bg-hover text-fg'" data-testid="session-summary" @click="toggle"
      >
        <Icon name="summary" :size="narrow ? 20 : 16" />
      </button>
    </template>
    <div
      :id="id" ref="panel" tabindex="0" role="region" :aria-label="label" data-testid="summary-panel"
      :style="{ maxHeight: `min(45dvh, ${room?.height ?? 400}px)` }"
      class="overflow-y-auto overscroll-contain p-3 text-control [overflow-wrap:anywhere] focus-visible:-outline-offset-2 focus-visible:outline-accent"
    >
      <div v-if="failed" role="alert" class="flex items-center gap-2">
        {{ t('Could not load summary', '无法加载摘要') }}
        <button type="button" class="text-accent underline" @click="retry">{{ t('Retry', '重试') }}</button>
      </div>
      <p v-else-if="!cards" role="status" class="flex items-center gap-2 text-muted"><Spinner />{{ t('Loading…', '正在加载…') }}</p>
      <p v-else-if="!cards.length" role="status" class="text-muted">{{ t('No summary for this session', '当前会话暂无摘要') }}</p>
      <div v-else class="divide-y divide-line">
        <section v-for="{ card, checklist } in sections" :key="card.id" class="py-2 first:pt-0 last:pb-0">
          <SectionHeading
            v-if="checklist" :id="'summary-' + card.id" :label="oneLine(card.title)" :count="checklist.progress" wrap
            :folded="folded.has(card.id)" @pointerdown.prevent @toggle="toggleSection(card.id)"
          />
          <h3 v-else class="mb-1 font-semibold">{{ oneLine(card.title) }}</h3>
          <DisplayBlocks v-if="!checklist || !folded.has(card.id)" :blocks="card.blocks" />
        </section>
      </div>
    </div>
  </Popover>
</template>
