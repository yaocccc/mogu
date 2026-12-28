<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { Events, Methods, type DisplayBlock, type PluginCard } from '@/protocol/types'
import { call, connection, onEvent } from '@/stores/connection'
import { bindingKey } from '@/stores/modelPreviews'
import { summaryWidgets, widgetTitle } from '@/stores/pluginWidgets'
import { useSubtasks } from './subtasks'
import { activeTab, openSession } from '@/stores/sessions'
import { Icon, IconButton, Popover, Spinner } from '@/ui'
import SummaryPin from './SummaryPin.vue'
import { summaryState } from './summaryState'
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
const presentation = computed(() => summaryState(activeTab.value))
const plugins = computed(() => summaryWidgets.value.size > 0)
const readable = computed(() => {
  const tab = activeTab.value
  const meta = tab?.snapshot?.meta
  return connection.state === 'open' && !!tab?.session && tab.phase === 'ready' && tab.actionVersions !== null &&
    meta?.session === tab.session && (!meta.logicalId || !tab.logicalId || meta.logicalId === tab.logicalId)
})
const { tasks, list } = useSubtasks(computed(() => readable.value && (open.value || !plugins.value)), open)
const available = computed(() => plugins.value || tasks.value.length > 0 || !!list.error.value)
const cards = shallowRef<Map<string, PluginCard>>()
const failed = ref(false)
const draftPreview = ref(false)
const sections = computed(() => {
  const out: { id: string; title: string; blocks?: DisplayBlock[]; badge?: string }[] = []
  if (tasks.value.length) out.push({ id: 'subtasks', title: t('Subtasks', '子任务'), badge: String(tasks.value.length) })
  if (!cards.value && !draftPreview.value) return out
  for (const [id, widget] of summaryWidgets.value) {
    const card = cards.value?.get(id)
    if (!card?.blocks) {
      if (widget.emptyText) out.push({
        id, title: widgetTitle(widget), blocks: [{ kind: 'text', text: widget.emptyText }],
        badge: widget.countRows ? '0' : undefined,
      })
      continue
    }
    const block = card.blocks.length === 1 ? card.blocks[0] : undefined
    let badge: string | undefined
    if (block?.kind === 'list') {
      const omitted = block.omitted ?? 0
      badge = widget.countRows
        ? String((block.rows?.length ?? 0) + (Number.isSafeInteger(omitted) && omitted > 0 ? omitted : 0))
        : readOnlyChecklist(block)?.progress
    }
    out.push({ id, title: oneLine(card.title), blocks: card.blocks, badge })
  }
  return out
})
const folded = computed(() => presentation.value.folded)
function toggleSection(id: string) {
  if (!folded.value.delete(id)) folded.value.add(id)
}

// The transcript shrinks as the editor grows or a side pane opens. Follow
// its bounds without taking space from either it or the composer.
// Half the corner pin's height plus 4px of clearance below the trigger.
const gap = computed(() => narrow.value ? 20 : 16)
const room = ref<{ width: number; height: number }>()
const visible = computed(() => open.value && !props.obscured && (!room.value || room.value.height >= 32))
watch(panel, (el, _, cleanup) => {
  const button = trigger.value
  const area = button?.closest('main')?.querySelector('.mg-message-area')
  if (!el || !button || !area) return
  const update = () => {
    const bounds = area.getBoundingClientRect()
    room.value = {
      width: bounds.width - 24,
      height: bounds.bottom - button.getBoundingClientRect().bottom - gap.value - 8,
    }
    popover.value?.place()
  }
  update()
  if (typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(update)
  observer.observe(area)
  cleanup(() => observer.disconnect())
})
// Re-anchor when the header becomes visible again after the mobile drawer closes.
watch(() => props.obscured, obscured => {
  if (open.value && !obscured) popover.value?.place()
}, { flush: 'post' })

function close() {
  open.value = false
  if (panel.value?.contains(document.activeElement)) trigger.value?.focus({ preventScroll: true })
}
function toggle() {
  if (!available.value) return
  presentation.value.hidden = open.value && presentation.value.pinned
  if (open.value) return close()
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
  if (!open.value || !plugins.value || !readable.value || timer !== undefined) return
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
    const valid = new Map<string, PluginCard>()
    for (const card of result.cards) {
      if (card && summaryWidgets.value.has(card.id) && typeof card.title === 'string' &&
          oneLine(card.title) && cardContent(card)) valid.set(card.id, card)
    }
    cards.value = valid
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
}
function retry() {
  failed.value = false
  panel.value?.focus({ preventScroll: true })
  nextRead = 0
  refresh()
}

watch(open, (shown, _, cleanup) => {
  if (!shown) return
  // Keep an open draft's preview only through its first subscription attempt.
  const tab = activeTab.value
  draftPreview.value = !!tab && !tab.session && !tab.logicalId
  if (tab && draftPreview.value) {
    cleanup(watch(() => !!tab.session && (tab.phase !== 'subscribing' || connection.state !== 'open'), () => {
      draftPreview.value = false
    }, { once: true }))
  }
  // The first ready snapshot also starts reads for an already-open draft.
  const stop = watch(() => readable.value ? activeTab.value?.snapshot?.revision : undefined, refresh)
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

// Invalidate even short-lived subscriptions synchronously. Acquiring the
// first binding for an open draft is not a switch or a handoff.
watch([activeTab, available, readable, presentation, () => activeTab.value?.logicalId, () => bindingKey(activeTab.value)],
  ([tab, registered, , state], [previous, , wasReadable, prior]) => {
    if (open.value && registered && tab === previous && state === prior && !wasReadable) return
    close()
    reading = undefined
    open.value = registered && state.pinned && !state.hidden
  }, { flush: 'sync', immediate: true })
</script>

<template>
  <Popover
    v-if="available" ref="popover" :open="open" inline :pinned="presentation.pinned" align="end" :gap="gap"
    :width="`min(20rem, 80vw, ${room?.width ?? 320}px)`" class="pointer-events-auto shrink-0"
    :class="{ invisible: obscured }" :panel-class="visible ? 'group/summary overflow-visible! pointer-events-auto' : 'invisible'" :escape="false"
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
    <SummaryPin v-model="presentation.pinned" :aria-controls="id" />
    <div
      :id="id" ref="panel" tabindex="0" role="region" :aria-label="label" data-testid="summary-panel"
      :style="{ maxHeight: `min(45dvh, ${room?.height ?? 400}px)` }"
      class="overflow-y-auto overscroll-contain px-3.5 py-3 text-control outline-none [overflow-wrap:anywhere] max-md:pt-4"
    >
      <div v-if="failed" role="alert" class="flex items-center gap-2">
        {{ t('Could not load summary', '无法加载摘要') }}
        <button type="button" class="text-accent underline" @click="retry">{{ t('Retry', '重试') }}</button>
      </div>
      <div v-if="list.error.value" role="alert" class="flex items-center gap-2">
        {{ t('Could not load subtasks', '无法加载子任务') }}
        <button type="button" class="text-accent underline" @click="list.refresh()">{{ t('Retry', '重试') }}</button>
      </div>
      <p v-if="!failed && readable && plugins && !cards" role="status" class="flex items-center gap-2 text-muted"><Spinner />{{ t('Loading…', '正在加载…') }}</p>
      <p v-else-if="!sections.length && !failed && !list.error.value && !list.busy.value" role="status" class="text-muted">{{ t('No summary for this session', '当前会话暂无摘要') }}</p>
      <div v-if="sections.length" class="divide-y divide-line">
        <section v-for="section in sections" :key="section.id" class="py-2 first:pt-0 last:pb-0">
          <div class="flex items-center gap-1">
            <h3 class="flex min-w-0 flex-1 items-center gap-2 font-semibold">
              <span class="min-w-0">{{ section.title }}</span>
              <span v-if="section.badge" class="shrink-0 rounded-md bg-hover px-1.5 text-meta tabular-nums">{{ section.badge }}</span>
            </h3>
            <IconButton
              type="button" icon="chevron-down" :size="narrow ? 18 : 16"
              :label="(folded.has(section.id) ? t('Expand', '展开') : t('Collapse', '收起')) + ' · ' + section.title"
              :aria-expanded="!folded.has(section.id)"
              class="-mr-2.5 grid h-6 w-8 shrink-0 place-items-center rounded-control text-muted hover:bg-hover hover:text-fg focus-visible:outline-accent max-md:h-8 max-md:w-10"
              :class="folded.has(section.id) && '[&>svg]:-rotate-90'"
              @pointerdown.prevent @click="toggleSection(section.id)"
            />
          </div>
          <template v-if="!folded.has(section.id)">
            <DisplayBlocks v-if="section.blocks" :blocks="section.blocks" summary
              class="mt-1 [&_.mg-sidebar-entry]:min-h-7 [&_.mg-sidebar-entry]:px-0 [&_.mg-sidebar-entry]:py-0.5" />
            <ul v-else class="mt-1 -mx-1.5">
              <li v-for="task in tasks" :key="task.logicalId">
                <button type="button" data-testid="subtask"
                  class="flex min-h-8 w-full items-center gap-2 rounded-control px-1.5 py-1 text-left hover:bg-hover max-md:min-h-10"
                  @click="openSession(task)">
                  <span class="min-w-0 flex-1">{{ task.title }}</span>
                  <span class="shrink-0 text-meta" :class="task.tone">{{ task.label }}</span>
                  <Icon name="chevron-right" :size="14" class="shrink-0 text-dim" />
                </button>
              </li>
            </ul>
          </template>
        </section>
      </div>
    </div>
  </Popover>
</template>
