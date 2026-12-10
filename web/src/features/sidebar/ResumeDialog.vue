<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Methods } from '@/protocol/types'
import type { SessionSummary } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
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

onMounted(async () => {
  try {
    const v = await call(Methods.SessionsList, { cwd: props.cwd, limit: 500 })
    all.value = v.sessions ?? []
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    loading.value = false
  }
})

const rows = computed<HistoryRow[]>(() => {
  const q = filter.value.trim().toLowerCase()
  const r = threadRows(all.value, daemon.live)
  return q ? r.filter((x) => summaryTitle(x.summary).toLowerCase().includes(q)) : r
})

function choose(row: HistoryRow) {
  openSession({ file: row.summary.file, cwd: row.summary.cwd })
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
      :empty="filter ? t('No matching sessions', '没有匹配的会话') : t('No saved sessions in this project', '当前项目没有历史会话')"
      @choose="choose"
      @cancel="emit('close')"
    >
      <template #default="{ item }">
        <div class="flex items-center gap-2" :style="{ paddingLeft: item.depth * 12 + 'px' }">
          <span v-if="item.depth" class="text-dim">↳</span>
          <span v-if="item.state === 'waiting'" class="font-semibold text-warning">?</span>
          <span class="min-w-0 flex-1 truncate" :class="item.state === 'working' && 'mg-sweep'">{{ summaryTitle(item.summary) }}</span>
          <span class="shrink-0 text-[11px] text-dim">{{ relativeTime(item.summary.modified, now) }}</span>
        </div>
      </template>
    </ListBox>
  </Modal>
</template>
