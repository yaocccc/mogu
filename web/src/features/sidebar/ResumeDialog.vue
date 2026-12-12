<script setup lang="ts">
import { sessionRows, availability } from './list'
import { call, connection } from '@/stores/connection'
import { Methods } from '@/protocol/types'
import { computed, watch, ref } from 'vue'
import type { SessionSummary } from '@/protocol/types'
import { routeLabel } from '@/stores/routes'
import { errorMessage } from '@/protocol/errors'
import { daemon, initialLive } from '@/stores/daemon'
import { openSession } from '@/stores/sessions'
import { ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { ListBox, Modal, Spinner } from '@/ui'
import { summaryTitle, threadRows, type HistoryRow } from './history'

/** /resume: browse the project's saved sessions and open one. */
const props = defineProps<{ cwd: string }>()
const emit = defineEmits<{ close: [] }>()

const all = ref<SessionSummary[]>([])
const loading = ref(true)
const error = ref('')
const filter = ref('')
const list = ref<{ onKey: (e: KeyboardEvent) => boolean } | null>(null)
const now = Date.now()

const hidden = ref(false)
let request = 0
watch([hidden, () => props.cwd, () => daemon.historyVersion], async ([v, cwd]) => {
  const seq = ++request
  loading.value = true
  error.value = ''
  try {
    const rows = await sessionRows(cwd, 500, v)
    if (seq === request) all.value = rows.sessions
  } catch (e) {
    if (seq === request) error.value = routeLabel(errorMessage(e))
  } finally {
    if (seq === request) loading.value = false
  }
}, { immediate: true })

const rows = computed<HistoryRow[]>(() => {
  const q = filter.value.trim().toLowerCase()
  const list = [...all.value]
  if (hidden.value) {
    const ids = new Set(list.map(x => x.logicalId))
    for (const l of daemon.live) if (l.hidden && l.logicalId && !ids.has(l.logicalId) && l.cwd === props.cwd) list.push(l)
  }
  const r = threadRows(list, initialLive.value === null ? null : daemon.live, hidden.value)
  return q ? r.filter((x) => summaryTitle(x.summary).toLowerCase().includes(q)) : r
})

async function choose(row: HistoryRow) {
  if (hidden.value) {
    const gen = connection.generation
    const logicalId = row.summary.logicalId
    if (!logicalId) return
    try { await call(Methods.SessionsRestore, { logicalId }) }
    catch(e) { error.value = routeLabel(errorMessage(e)); return }
    if (gen !== connection.generation) return
  }
  openSession({ ...row.summary, session: row.session || undefined })
  if (narrow.value) ui.drawerOpen = false
  emit('close')
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') return // the dialog handles it
  list.value?.onKey(e)
}
</script>

<template>
  <Modal :title="t('Resume a session', '恢复会话')" width="34rem" @close="emit('close')">
    <label v-if="daemon.info?.features?.includes('logicalSessionsV1')" class="mb-2 flex gap-2 text-meta text-muted"><input v-model="hidden" type="checkbox" />{{ t('Hidden sessions · choose to restore', '隐藏的会话 · 选择以恢复') }}</label>
    <input
      v-model="filter"
      autofocus
      :placeholder="t('Filter by title…', '按标题筛选…')"
      class="mb-2 w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
      data-testid="resume-filter"
      @keydown="onKey"
    />
    <div v-if="loading" class="flex items-center gap-2 px-1 py-3 text-sm text-muted"><Spinner /> {{ t('Loading…', '正在加载…') }}</div>
    <p v-else-if="error" class="px-1 py-3 text-sm text-danger">{{ t('History unavailable: ', '历史不可用：') + error }}</p>
    <ListBox
      v-else
      ref="list"
      :items="rows"
      max-height="55vh"
      :empty="filter ? t('No matching sessions', '没有匹配的会话') : t('No saved sessions found in this project', '当前项目暂未找到历史会话')"
      @choose="choose"
      @cancel="emit('close')"
    >
      <template #default="{ item }">
        <div class="flex items-center gap-2" :style="{ paddingLeft: item.depth * 12 + 'px' }">
          <span v-if="item.depth" class="text-dim">↳</span>
          <span v-if="item.state === 'waiting'" class="font-semibold text-warning">?</span>
          <span class="min-w-0 flex-1 truncate" :class="item.state === 'working' && 'mg-sweep'">{{ summaryTitle(item.summary) }} {{ availability(item.summary.availability) }}</span>
          <span class="shrink-0 text-[11px] text-dim">{{ relativeTime(item.summary.modified, now) }}</span>
        </div>
      </template>
    </ListBox>
  </Modal>
</template>
