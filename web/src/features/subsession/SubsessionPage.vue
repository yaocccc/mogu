<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, toRaw, watch } from 'vue'
import type { DisplayBlock, DisplayRow, Item, WorkerTranscriptParams } from '@/protocol/types'
import { Methods, WorkerTranscriptReasons } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { activeTab, getTab, tabBySession, type Tab } from '@/stores/sessions'
import { deferredCard } from '@/lib/toolStatus'
import { toolContent } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { logText, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { callArgs } from '@/lib/values'
import { Region, Spinner } from '@/ui'
import { NESTED, STALE, TranscriptPoller, incompleteNote, reasonText } from './poller'
import LogEntry from './LogEntry.vue'
import { provideActivityFolds } from '@/features/plugins/ActivityRow.vue'

/**
 * Read-only recording, originally based on pi-goui hostui WorkerSession
 * (MIT, Copyright (c) 2026 cavaldos). Only the daemon resolves the row
 * address. After reconnect, wait for the same tab, binding and display
 * before restarting the read from revision zero.
 */
const props = defineProps<{
  item: Item
  tab?: Tab | null
  session: string
  task: number
  nested?: boolean
}>()

// A logical reopen clears the handle temporarily. A different tab may even
// acquire it, so never look the page up by handle again.
const original = props.nested ? undefined
  : props.tab !== undefined ? props.tab
  : props.session ? tabBySession(props.session) : undefined
const sourceTab = computed(() => original && getTab(original.id) === original ? original : undefined)
const logicalId = original?.logicalId || ''
const epoch = original?.snapshot?.meta.bindingEpoch
const url = connection.url
const { pid, startedAt } = daemon.info ?? {}
const generation = ref(connection.generation)
// A compact running card can lack the call ID. Resolve it only from the
// same immutable stub, never from a later item with a similar task.
const parent = computed(() => toolContent(props.item))
const newPoller = (id = '') => new TranscriptPoller({
  session: props.session,
  id,
  toolId: parent.value.toolId ?? '',
  task: props.task,
  call: (p: WorkerTranscriptParams) => call(Methods.SessionWorkerTranscript, { ...p, bindingEpoch: epoch }),
})
const poller = shallowRef(newPoller())
watch(() => parent.value.toolId, (id, old) => {
  if (id && !old && !poller.value.done && !poller.value.state.id) {
    poller.value.stop()
    poller.value = newPoller()
  }
}, { flush: 'sync' })
const s = computed(() => poller.value.state)

if (props.nested) poller.value.fallBack(NESTED)
else if (!props.item.toolId && !deferredCard(props.item)) poller.value.fallBack(WorkerTranscriptReasons.NotRecorded)
else if (!original || props.item.segmentId) poller.value.fallBack(WorkerTranscriptReasons.NotLive)

const item = computed(() => {
  if (!original) return props.item
  const live = sourceTab.value?.snapshot?.items.find(i => props.item.id ? i.id === props.item.id : i === toRaw(props.item))
  return live && toolContent(live)
})
// The daemon alone resolves the row to a recording. Match by task, never
// by position or raw details, including after a lazy read or reconnect.
function findRow(blocks?: DisplayBlock[]): DisplayRow | undefined {
  for (const block of blocks ?? []) {
    if (block.kind === 'section') {
      const nested = findRow(block.blocks)
      if (nested) return nested
    }
    if (block.kind !== 'list') continue
    for (const row of block.rows ?? []) {
      if (row.open?.kind === 'subsession' && row.open.task === props.task) return row
      const nested = findRow(row.blocks)
      if (nested) return nested
    }
  }
}
const display = computed(() => {
  const current = item.value?.display
  return current?.plugin === props.item.display?.plugin ? current : undefined
})
const detail = computed(() => findRow(display.value?.detail))
const row = computed(() => detail.value ?? findRow(display.value?.blocks))

// Until the tab shows a different snapshot it hasn't subscribed again.
let stale: unknown = null
watch(() => connection.generation, () => {
  stale = toRaw(sourceTab.value?.snapshot)
}, { flush: 'sync' })

const retired = ref(false)
const binding = computed((): 'keep' | 'wait' | 'renew' | 'retire' => {
  if (!original) return 'keep'
  if (retired.value) return 'retire'
  const tab = sourceTab.value
  if (!tab || connection.url !== url || daemon.info?.pid !== pid || daemon.info?.startedAt !== startedAt) return 'retire'
  if ((tab.logicalId || '') !== logicalId || (tab.session && tab.session !== props.session)) return 'retire'
  if (tab.phase === 'opening' || tab.phase === 'subscribing' || tab.phase === 'sync-failed') return 'wait'
  if (tab.phase !== 'ready' || tab.session !== props.session) return 'retire'
  const snap = tab.snapshot
  const renew = connection.generation !== generation.value
  if (connection.state !== 'open' || !snap || (renew && toRaw(snap) === stale)) return 'wait'
  const { meta } = snap
  if (meta.session !== props.session || (meta.logicalId || '') !== logicalId || meta.bindingEpoch !== epoch) return 'retire'

  const live = item.value
  if (live && (live.segmentId !== props.item.segmentId || (live.role !== 'tool' && live.role !== 'toolResult'))) return 'retire'
  if ((live?.toolId && live.toolId !== parent.value.toolId) || (live?.toolName && live.toolName !== parent.value.toolName)) return 'retire'
  // Summaries may lack detail-only rows. For partial data we can resume
  // by pinned recording id, but must not guess a task by position.
  if (!live && (!snap.itemBase || props.item.segmentId)) return 'retire'
  if (live?.toolSummary && live.display?.plugin !== props.item.display?.plugin) return 'retire'
  if (!live || live.deferredBytes) {
    // A pinned recording can survive a reset. Otherwise confirm the address
    // from a full read, even if a newer card interrupted the previous read.
    const sameCall = live && (live === toRaw(props.item) || (live.toolId && live.toolId === parent.value.toolId))
    if (!s.value.id && (!live || !deferredCard(live) || !sameCall || !row.value)) return 'wait'
  } else if (live.toolId !== parent.value.toolId || live.toolName !== parent.value.toolName ||
    (!live.toolSummary && !row.value)) return 'retire'
  return renew ? 'renew' : 'keep'
})
watch(binding, (b) => {
  const old = poller.value
  if (b === 'keep') return
  if (b === 'retire') {
    retired.value = true
    return old.retire(STALE)
  }
  old.stop()
  if (b === 'wait') return
  generation.value = connection.generation
  if (!old.done) poller.value = newPoller(old.state.id)
}, { immediate: true, flush: 'sync' })

// A final summary replaces the running display even if the recording
// already ended. Refresh only this explicitly opened page, independently
// of polling: sealed history can read the item but never the recording.
const current = computed(() => binding.value === 'keep' && s.value.fallback !== STALE && s.value.reason !== STALE)
const loadIntro = computed(() => current.value && item.value && (item.value.toolSummary || (!s.value.id && deferredCard(item.value))) &&
  original && original === activeTab.value)
const header = computed(() => current.value && !item.value?.toolSummary ? row.value?.open?.header : undefined)
// Use the recorded task text instead of repeating its contract from the display.
const intro = computed(() => {
  if (!current.value || item.value?.toolSummary || (!s.value.loaded && !s.value.fallback)) return
  if (!s.value.items.some(i => i.role === 'user' && i.text?.trim())) return row.value?.open?.intro
})
const report = computed(() => current.value && !item.value?.toolSummary &&
  (s.value.fallback || s.value.incomplete || (s.value.ended && !s.value.items.length))
  ? row.value?.blocks : undefined)

// Start after ready hooks have run: the transport goes open just before it
// advances the generation and the session store begins reopening the tab.
watch(
  () => [binding.value, activeTab.value, poller.value, loadIntro.value] as const,
  ([state, active, p, loading]) => {
    if (!loading && state === 'keep' && !parent.value.toolId && !p.done) p.fallBack(WorkerTranscriptReasons.NotRecorded)
    else if ((!loading || p.state.id) && state === 'keep' && active === original) p.start()
    else p.stop()
  },
  { immediate: true },
)
onBeforeUnmount(() => poller.value.stop())

const live = computed(() => s.value.loaded && !s.value.ended && !s.value.incomplete && !s.value.paused)
const warning = computed(() => s.value.ended && s.value.status !== 'completed' ? oneLine(s.value.status) : '')

// Full revisions contain fresh objects even for old entries. Compare the actual
// rendered fields, not just IDs: an earlier running tool can gain a result.
const stopped = computed(() => s.value.ended || s.value.failed)
// Opened rows belong to this page, not to the entries a read replaces.
const folds = provideActivityFolds()
const collapseTools = computed(() => row.value?.open?.collapseTools === true)
const foldKey = (i: Item, index: number) => s.value.id + '|' + (i.id ? 'item:' + i.id : 'at:' + (s.value.omitted + index))
function entryMemo(i: Item, key: string) {
  return [key, i.role, i.text, i.thinking, i.toolName, i.toolHint, i.error, i.running, i.running && stopped.value, i.hasResult,
    collapseTools.value, callArgs(toRaw(i.display?.detail)), callArgs(toRaw(i.arguments)), callArgs(toRaw(i.details))]
}

// Position the scrollport so absolute sr-only labels don't extend the outer inspector.
const page = ref<HTMLElement>()
let following = true
function onScroll() {
  const el = page.value
  if (el) following = el.scrollHeight - el.scrollTop - el.clientHeight <= 4
}
// Activity toggles can move the bottom without emitting a scroll event.
watch(() => folds.size, onScroll, { flush: 'post' })
watch(() => [s.value.items, s.value.ended, s.value.incomplete, s.value.paused], () => {
  const el = page.value
  if (el && following && s.value.items.length) el.scrollTop = el.scrollHeight
}, { flush: 'post' })
</script>

<template>
  <div ref="page" class="relative h-full min-w-0 space-y-3 overflow-y-auto p-4 text-control select-text [overflow-wrap:anywhere]"
    data-testid="subsession-page" :data-ended="s.ended" :data-incomplete="s.incomplete" :data-live="live" @scroll="onScroll">
    <ToolDetailLoad v-if="loadIntro && item" :item="item" :tab="sourceTab" />
    <p v-if="s.fallback" class="text-muted" data-testid="subsession-reason">{{ reasonText(s.fallback) }}</p>
    <div v-if="header?.length" data-testid="subsession-header">
      <Region id="tool.display.blocks" single :blocks="header" log path="header:" />
    </div>
    <div v-if="intro?.length || report?.length" class="space-y-3" data-testid="subsession-intro">
      <Region v-if="intro?.length" id="tool.display.blocks" single :blocks="intro" log path="intro:" />
      <Region v-if="report?.length" id="tool.display.blocks" single :blocks="report" log path="report:" />
    </div>
    <template v-if="!s.fallback">
      <p v-if="s.omitted > 0" class="text-meta text-dim" data-testid="subsession-omitted">
        {{ t(s.omitted + ' earlier items omitted', '已省略较早的 ' + s.omitted + ' 项内容') }}
      </p>
      <div v-if="s.items.length" data-recording class="space-y-4">
        <LogEntry
          v-for="(entry, index) in s.items" :key="foldKey(entry, index)" v-memo="entryMemo(entry, foldKey(entry, index))"
          :item="entry" :stopped="stopped" :collapse-tools="collapseTools" :fold-key="foldKey(entry, index)"
        />
      </div>
      <p v-else-if="s.ended && !report?.length" class="text-dim">{{ t('No messages yet', '还没有消息') }}</p>
      <div v-if="s.incomplete || warning || s.error" class="border-l-2 border-warning pl-3 text-meta text-warning"
        :data-testid="s.incomplete ? 'subsession-incomplete' : 'subsession-warning'">
        <p v-if="s.incomplete">{{ incompleteNote(s) }}</p>
        <p v-else-if="warning">{{ warning }}</p>
        <pre v-if="s.error" class="mt-1 whitespace-pre-wrap font-mono">{{ logText(s.error) }}</pre>
      </div>
      <div v-else-if="!s.ended && !loadIntro" class="flex items-center gap-2 text-meta text-dim" data-testid="subsession-progress">
        <Spinner v-if="!s.paused" />
        {{ s.paused ? t('Paused', '已暂停') : live ? t('Running…', '运行中…') : t('Reading…', '正在读取…') }}
      </div>
    </template>
  </div>
</template>
