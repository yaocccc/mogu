<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, toRaw, watch } from 'vue'
import type { DisplayOpen, Item, WorkerTranscriptParams } from '@/protocol/types'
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
import { toolParent, toolTargets } from '@/features/plugins/toolView'
import { STALE, TranscriptPoller, incompleteNote, reasonText } from './poller'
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
  linkKey: string
  transcript: DisplayOpen
  currentTarget?: () => string | undefined
}>()

// A logical reopen clears the handle temporarily. A different tab may even
// acquire it, so never look the page up by handle again.
const original = props.tab !== undefined ? props.tab : tabBySession(props.session)
const sourceTab = computed(() => original && getTab(original.id) === original ? original : undefined)
const logicalId = original?.logicalId || ''
const epoch = original?.snapshot?.meta.bindingEpoch ?? 0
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
  task: props.transcript.task,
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

if (!original || props.item.segmentId) poller.value.fallBack(WorkerTranscriptReasons.NotLive)

const item = computed(() => sourceTab.value && toolParent(sourceTab.value, props.item.id))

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
  if (meta.session !== props.session || (meta.logicalId || '') !== logicalId || (meta.bindingEpoch ?? 0) !== epoch) return 'retire'

  const live = item.value
  // Only a pinned recording may survive a parent outside the loaded window.
  if (!live) {
    if (!snap.itemBase || props.item.segmentId) return 'retire'
    if (!s.value.id) return 'wait'
  } else {
    const target = toolTargets(live)?.get(props.linkKey)
    if (!target || live.segmentId !== props.item.segmentId || live.source !== props.item.source ||
      (live.role !== 'tool' && live.role !== 'toolResult') || live.toolName !== parent.value.toolName ||
      live.toolId !== parent.value.toolId || live.display?.plugin !== props.item.display?.plugin) return 'retire'
    const grant = props.currentTarget ? props.currentTarget() : toolTargets(props.item)?.get(props.linkKey)
    if (target !== grant) return 'wait'
  }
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

const current = computed(() => binding.value === 'keep' && s.value.fallback !== STALE && s.value.reason !== STALE)
// A compact card can omit the native tool ID. Only this explicit recording
// request may need the original item; a summary with an ID never does.
const loadCall = computed(() => current.value && item.value && !parent.value.toolId && !poller.value.done &&
  (item.value.toolSummary || deferredCard(item.value)) && original === activeTab.value)
const header = computed(() => current.value ? props.transcript.header : undefined)
const intro = computed(() => {
  if (!current.value || (!s.value.loaded && !s.value.fallback)) return
  if (!s.value.items.some(i => i.role === 'user' && i.text?.trim())) return props.transcript.intro
})

// Start after ready hooks have run: the transport goes open just before it
// advances the generation and the session store begins reopening the tab.
watch(
  () => [binding.value, activeTab.value, poller.value, loadCall.value] as const,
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
const collapseTools = computed(() => props.transcript.collapseTools === true)
const foldKey = (i: Item, index: number) => s.value.id + '|' + (i.id ? 'item:' + i.id : 'at:' + (s.value.omitted + index))
function entryMemo(i: Item, key: string) {
  return [key, i.role, i.text, i.thinking, i.toolName, i.toolHint, i.error, i.running, i.running && stopped.value, i.hasResult,
    collapseTools.value, callArgs(toRaw(i.display?.detail)), callArgs(toRaw(i.arguments)), callArgs(toRaw(i.details))]
}

// Position the scrollport so absolute sr-only labels don't extend the outer inspector.
const page = ref<HTMLElement>()
onMounted(() => page.value?.focus({ preventScroll: true }))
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
  <div ref="page" tabindex="-1" class="outline-none relative h-full min-w-0 space-y-3 overflow-y-auto p-4 text-control select-text [overflow-wrap:anywhere]"
    data-testid="subsession-page" :data-ended="s.ended" :data-incomplete="s.incomplete" :data-live="live" @scroll="onScroll">
    <ToolDetailLoad v-if="loadCall && item" :item="item" :tab="sourceTab" />
    <p v-if="s.fallback" class="text-muted" data-testid="subsession-reason">{{ reasonText(s.fallback) }}</p>
    <div v-if="header?.length" data-testid="subsession-header">
      <Region id="tool.display.blocks" single :blocks="header" log path="header:" />
    </div>
    <div v-if="intro?.length" class="space-y-3" data-testid="subsession-intro">
      <Region id="tool.display.blocks" single :blocks="intro" log path="intro:" />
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
      <p v-else-if="s.ended" class="text-dim">{{ t('No messages yet', '还没有消息') }}</p>
      <div v-if="s.incomplete || warning || s.error" class="border-l-2 border-warning pl-3 text-meta text-warning"
        :data-testid="s.incomplete ? 'subsession-incomplete' : 'subsession-warning'">
        <p v-if="s.incomplete">{{ incompleteNote(s) }}</p>
        <p v-else-if="warning">{{ warning }}</p>
        <pre v-if="s.error" class="mt-1 whitespace-pre-wrap font-mono">{{ logText(s.error) }}</pre>
      </div>
      <div v-else-if="!s.ended && !loadCall" class="flex items-center gap-2 text-meta text-dim" data-testid="subsession-progress">
        <Spinner v-if="!s.paused" />
        {{ s.paused ? t('Paused', '已暂停') : live ? t('Running…', '运行中…') : t('Reading…', '正在读取…') }}
      </div>
    </template>
  </div>
</template>
