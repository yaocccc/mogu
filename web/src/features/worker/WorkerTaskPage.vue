<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, toRaw, watch } from 'vue'
import type { Item, WorkerTranscriptParams } from '@/protocol/types'
import { Methods, WorkerTranscriptReasons } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { activeTab, getTab, tabBySession } from '@/stores/sessions'
import { toolContent } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { t } from '@/lib/i18n'
import { Region, Spinner } from '@/ui'
import { workerView } from './model'
import { NESTED, STALE, TranscriptPoller, incompleteNote, statusText } from './poller'
import { reportItems, splitContract } from './format'
import BriefPage from './BriefPage.vue'
import ContractPanel from './ContractPanel.vue'

/**
 * One Worker task's own conversation, read-only, like the terminal
 * client's worker page (pi-goui hostui WorkerSession). It reads the
 * recording through the running Pi (session.workerTranscript) about every
 * half second while it may grow, and stops when the task ended, the page
 * closes, its tab is not in front, or the connection drops (it resumes when
 * the tab is in front and connected again). After a reconnect it reads
 * again from the start with a new poller, only once the session's tab was
 * subscribed again on the new connection with the same handle and binding
 * and no conflicting recording; otherwise the page is retired and the
 * task must be opened again. The conversation renders with
 * the transcript region; without a readable recording the page shows the
 * task's brief details instead.
 */
const props = defineProps<{
  item: Item
  session: string
  /** details.tasks[].index of the task (the daemon addresses recordings by it). */
  index: number
  /** Position in the original batch only, never in a newer snapshot. */
  position: number
  /** The card is inside a recording: nested tasks have no readable recording. */
  nested?: boolean
}>()

// A logical reopen clears the handle temporarily. A different tab may even
// acquire it, so never look the page up by handle again.
const original = props.session ? tabBySession(props.session) : undefined
const sourceTab = computed(() => original && getTab(original.id) === original ? original : undefined)
const logicalId = original?.logicalId || ''
const epoch = original?.snapshot?.meta.bindingEpoch
const url = connection.url
const { pid, startedAt } = daemon.info ?? {}
const batch = workerView(props.item)
const opened = batch.tasks.find(c => c.position === props.position && c.index === props.index)
const generation = ref(connection.generation)
const newPoller = (id = '') => new TranscriptPoller({
  session: props.session,
  id,
  toolId: props.item.toolId ?? '',
  task: props.index,
  call: (p: WorkerTranscriptParams) => call(Methods.SessionWorkerTranscript, { ...p, bindingEpoch: epoch }),
})
const poller = shallowRef(newPoller(opened?.transcriptId))
const s = computed(() => poller.value.state)

if (props.nested) poller.value.fallBack(NESTED)
else if (!props.item.toolId || !batch.authoritative || !opened) poller.value.fallBack(WorkerTranscriptReasons.NotRecorded)
else if (!original || props.item.segmentId) poller.value.fallBack(WorkerTranscriptReasons.NotLive)

const item = computed(() => {
  const live = sourceTab.value?.snapshot?.items.find(i => i.id === props.item.id)
  return live && toolContent(live)
})
const task = computed(() => {
  if (!item.value || item.value.toolSummary || item.value.deferredBytes) return
  const view = workerView(item.value)
  if (!view.authoritative) return
  const id = s.value.id
  if (id) {
    const recorded = view.tasks.find(c => c.transcriptId === id)
    if (recorded || opened?.transcriptId) return recorded
  }
  // Legacy tasks may lack a descriptor even after a reply supplied its id.
  // An implicit index (array position) only identifies the original row.
  const matches = view.tasks.filter(c => c.index === props.index)
  if (matches.length !== 1) return
  const candidate = matches[0]
  if (candidate.raw.index !== props.index && toRaw(item.value) !== toRaw(props.item)) return
  if (!id || !candidate.transcriptId) return candidate
})

// Until the tab shows a different snapshot it hasn't subscribed again.
let stale: unknown = null
watch(() => connection.generation, () => {
  stale = toRaw(sourceTab.value?.snapshot)
}, { flush: 'sync' })

const binding = computed((): 'keep' | 'wait' | 'renew' | 'retire' => {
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
  if (live?.segmentId || (live && live.role !== 'tool')) return 'retire'
  if ((live?.toolId && live.toolId !== props.item.toolId) || (live?.toolName && live.toolName !== 'worker')) return 'retire'
  // A partial window or lazy stub says nothing about the task. Only the
  // pinned id can be checked by the daemon without guessing an index.
  if (!live && !snap.itemBase) return 'retire'
  if (!live || live.toolSummary || live.deferredBytes) {
    if (!s.value.id) return 'wait'
  } else if (live.toolId !== props.item.toolId || live.toolName !== 'worker' || !task.value) return 'retire'
  // Drop any index-only request as soon as the task declares a recording.
  return renew || (!s.value.id && task.value?.transcriptId) ? 'renew' : 'keep'
})
watch(binding, (b) => {
  const old = poller.value
  if (old.done || b === 'keep') return
  if (b === 'retire') return old.retire(STALE)
  old.stop()
  if (b === 'wait') return
  generation.value = connection.generation
  poller.value = newPoller(old.state.id || task.value?.transcriptId)
}, { immediate: true, flush: 'sync' })

// Start after ready hooks have run: the transport goes open just before it
// advances the generation and the session store begins reopening the tab.
watch(
  () => [binding.value, activeTab.value, poller.value] as const,
  ([state, active, p]) => {
    if (state === 'keep' && active === original) p.start()
    else p.stop()
  },
  { immediate: true },
)
onBeforeUnmount(() => poller.value.stop())

const view = computed(() => splitContract(reportItems(s.value.items)))
const status = computed(() => statusText(s.value))
const live = computed(() => s.value.loaded && !s.value.ended && !s.value.incomplete && !s.value.fallback)
</script>

<template>
  <ToolDetailLoad v-if="s.fallback && s.fallback !== STALE && binding === 'keep' && item?.toolSummary" :item="item" :tab="sourceTab" />
  <BriefPage v-else-if="s.fallback" :task="(binding === 'keep' && task) || opened || null" :reason="s.fallback" />
  <div v-else class="flex h-full min-h-0 flex-col" data-testid="worker-page" :data-ended="s.ended" :data-incomplete="s.incomplete">
    <div class="flex shrink-0 items-center gap-2 border-b border-line px-4 py-1.5 text-meta text-muted" data-testid="worker-status">
      <span v-if="live" class="relative flex size-2">
        <span class="absolute inline-flex size-full animate-ping rounded-full bg-success opacity-60 motion-reduce:animate-none" />
        <span class="relative inline-flex size-2 rounded-full bg-success" />
      </span>
      <Spinner v-else-if="!s.loaded" />
      <span class="min-w-0 truncate">{{ status }}</span>
      <span v-if="s.paused && !s.ended && !s.failed && s.loaded" class="ml-auto shrink-0 text-dim">{{ t('Paused', '已暂停') }}</span>
    </div>
    <div v-if="!s.loaded" class="p-4 text-control text-muted">{{ t('Reading the Worker session…', '正在读取 Worker 会话…') }}</div>
    <template v-else>
      <ContractPanel v-if="view.contract" :contract="view.contract" />
      <p v-if="s.omitted > 0" class="shrink-0 border-b border-line px-4 py-1.5 text-meta text-dim" data-testid="worker-omitted">
        {{ t(s.omitted + ' earlier items omitted', '已省略较早的 ' + s.omitted + ' 项内容') }}
      </p>
      <div class="relative min-h-0 flex-1">
        <div v-if="!view.items.length" class="p-4 text-control text-dim">{{ t('No messages yet', '还没有消息') }}</div>
        <Region v-else id="transcript" single :items="view.items" readonly session="" />
      </div>
      <div v-if="s.incomplete" class="max-h-[30%] shrink-0 overflow-y-auto border-t border-warning/30 bg-warning-soft px-4 py-2 text-meta select-text" data-testid="worker-incomplete">
        <p class="text-warning">{{ incompleteNote(s) }}</p>
        <pre v-if="s.error" class="mt-1 whitespace-pre-wrap break-words font-mono text-muted">{{ s.error }}</pre>
      </div>
    </template>
  </div>
</template>
