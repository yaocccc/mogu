<script setup lang="ts">
import { computed, onBeforeUnmount, watch } from 'vue'
import type { Item, WorkerTranscriptParams } from '@/protocol/types'
import { Methods, WorkerTranscriptReasons } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { activeTab, tabBySession } from '@/stores/sessions'
import { currentTool } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { t } from '@/lib/i18n'
import { Region, Spinner } from '@/ui'
import { workerView } from './model'
import { NESTED, TranscriptPoller, incompleteNote, statusText } from './poller'
import { reportItems, splitContract } from './format'
import BriefPage from './BriefPage.vue'
import ContractPanel from './ContractPanel.vue'

/**
 * One Worker task's own conversation, read-only, like the terminal
 * client's worker page (pi-goui hostui WorkerSession). It reads the
 * recording through the running Pi (session.workerTranscript) about every
 * half second while it may grow, and stops when the task ended, the page
 * closes, its tab is not in front, or the connection drops (it resumes when
 * the tab is in front and connected again). The conversation renders with
 * the transcript region; without a readable recording the page shows the
 * task's brief details instead.
 */
const props = defineProps<{
  item: Item
  session: string
  /** details.tasks[].index of the task (the daemon addresses recordings by it). */
  index: number
  /** Position of the task in the batch (to find it in a newer snapshot). */
  position: number
  /** The card is inside a recording: nested tasks have no readable recording. */
  nested?: boolean
}>()

const sourceTab = computed(() => (props.session ? tabBySession(props.session) : undefined))
/** The batch item as the session shows it now (the card may have been opened from an older snapshot). */
const item = computed(() => currentTool(sourceTab.value, props.item))
const task = computed(() => workerView(item.value).tasks.find((c) => c.position === props.position) ?? null)

const epoch = sourceTab.value?.snapshot?.meta.bindingEpoch
const generation = connection.generation
const compatible = computed(() => !props.item.segmentId && sourceTab.value?.snapshot?.meta.bindingEpoch === epoch && connection.generation === generation)
const poller = new TranscriptPoller({
  session: props.session,
  toolId: props.item.toolId ?? '',
  task: props.index,
  call: (p: WorkerTranscriptParams) => call(Methods.SessionWorkerTranscript, { ...p, bindingEpoch: epoch }),
})
const s = poller.state

if (props.nested) poller.fallBack(NESTED)
else if (!props.item.toolId || !workerView(props.item).authoritative) poller.fallBack(WorkerTranscriptReasons.NotRecorded)
else if (!props.session || !compatible.value) poller.fallBack(WorkerTranscriptReasons.NotLive)

/** Read only while connected and the task's tab is the one in front. */
const active = computed(() => compatible.value && connection.state === 'open' && !!sourceTab.value && activeTab.value?.id === sourceTab.value.id)
watch(
  active,
  (on) => {
    if (on) poller.start()
    else poller.stop()
  },
  { immediate: true },
)
onBeforeUnmount(() => poller.stop())

const view = computed(() => splitContract(reportItems(s.items)))
const status = computed(() => statusText(s))
const live = computed(() => s.loaded && !s.ended && !s.incomplete && !s.fallback)
</script>

<template>
  <ToolDetailLoad v-if="s.fallback && item.toolSummary" :item="item" :tab="sourceTab" />
  <BriefPage v-else-if="s.fallback" :task="task" :reason="s.fallback" />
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
