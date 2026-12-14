<script setup lang="ts">
import { sessionRows, availability } from './list'
import { call, connection } from '@/stores/connection'
import { Methods, type SessionSummary } from '@/protocol/types'
import { computed, onMounted, onUnmounted, watch, ref } from 'vue'
import { routeLabel } from '@/stores/routes'
import { errorMessage } from '@/protocol/errors'
import { daemon, initialLive, logicalSessions } from '@/stores/daemon'
import { activeTab, openSession } from '@/stores/sessions'
import { previews, previewKey, routed } from '@/stores/modelPreviews'
import { closeDrawer, openLayer, toast } from '@/stores/ui'
import { oneLine, relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { ActionMenu, ListBox, Modal } from '@/ui'
import { canDelete, clearArchive, rowTarget, sessionMenu } from './actions'
import ConfirmDialog from './ConfirmDialog.vue'
import { summaryTitle, threadRows, type HistoryRow } from './history'

/** /resume: browse current, cross-project or archived sessions. */
const props = defineProps<{ cwd: string }>()
const emit = defineEmits<{ close: [] }>()

const all = ref<SessionSummary[]>([])
const loading = ref(true)
const error = ref('')
const filter = ref('')
const list = ref<{ onKey: (e: KeyboardEvent) => boolean } | null>(null)
const now = Date.now()

type Scope = 'current' | 'all' | 'archived' | `backend:${string}`
const scope = ref<Scope>('current')
const backend = computed(() => scope.value.startsWith('backend:') ? scope.value.slice('backend:'.length) : '')
// Instance IDs are opaque. Keep discovery order ahead of fallback sources from any page.
const instances = ref(new Set<string>())
const sources = ref(new Set<string>())
const scopeBar = ref<HTMLElement | null>(null)
const scopes = computed(() => {
  const items: { id: Scope; label: string; backendId?: string }[] = [
    { id: 'current', label: t('Current project', '当前项目') },
    { id: 'all', label: t('All projects', '全部项目') },
  ]
  if (!logicalSessions()) return items
  items.push({ id: 'archived', label: t('Archived', '已归档') })
  const names = new Map<string, string>()
  if (routed() && activeTab.value) {
    const preview = previews.value[previewKey(activeTab.value)]
    for (const r of preview?.routes ?? []) {
      if (r.backendId) names.set(r.backendId, oneLine(r.backendName) || oneLine(r.backendId))
    }
  }
  for (const id of [...instances.value, ...sources.value, backend.value]) {
    if (id && !names.has(id)) names.set(id, oneLine(id))
  }
  names.delete('mixed')
  // One instance needs no filter; a selected one stays visible until reset.
  if (names.size < 2 && !backend.value) return items
  const counts = new Map<string, number>()
  for (const label of names.values()) counts.set(label, (counts.get(label) ?? 0) + 1)
  for (const [id, label] of names) {
    items.push({ id: `backend:${id}`, backendId: id, label: counts.get(label) === 1 ? label : `${label} (${oneLine(id)})` })
  }
  return items
})
watch([scope, scopes], () => {
  scopeBar.value?.querySelector('[aria-pressed="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}, { flush: 'post' })
function scrollScopes(e: WheelEvent) {
  const bar = scopeBar.value
  if (!bar || e.deltaX || e.ctrlKey || bar.scrollWidth <= bar.clientWidth) return
  bar.scrollLeft += e.deltaY
  e.preventDefault()
}
const archived = computed(() => scope.value === 'archived')
const search = ref<HTMLInputElement | null>(null)
const restoring = ref(false)
const clearing = ref(false)
let closed = false
onMounted(() => search.value?.focus())
onUnmounted(() => { closed = true })

function switchScope(id: Scope) {
  if (restoring.value || clearing.value) return
  scope.value = id
  search.value?.focus()
}

// All backend filters share the same paginated, non-archived result, even in flight.
const listing = computed(() => backend.value ? 'all' : scope.value)
let allProjects: SessionSummary[] | undefined
let request = 0
watch(() => connection.generation, () => {
  instances.value.clear()
  sources.value.clear()
  if (backend.value) scope.value = 'current'
})
watch([listing, () => props.cwd, () => connection.generation, clearing, () => daemon.historyVersion], async (
  [group, cwd, gen, busy, version], [oldGroup, oldCwd, oldGen, wasBusy, oldVersion],
) => {
  const seq = ++request
  if (gen !== oldGen || version !== oldVersion || busy) allProjects = undefined
  if (busy) return // Coalesce per-deletion change events into one final refresh.
  // A background sessions.changed refresh must not unmount an open row menu.
  if (group !== oldGroup || cwd !== oldCwd || gen !== oldGen || wasBusy) {
    all.value = []
    loading.value = true
  }
  error.value = ''
  try {
    if (group === 'all' && allProjects) {
      all.value = allProjects
      return
    }
    const rows = await sessionRows(group === 'current' ? cwd : '', 500, group === 'archived')
    if (seq !== request) return
    if (group === 'all') allProjects = rows.sessions
    all.value = rows.sessions
    for (const scan of rows.discovery) if (scan.instance) instances.value.add(scan.instance)
    for (const { source } of rows.sessions) if (source && source !== 'mixed') sources.value.add(source)
  } catch (e) {
    if (seq === request) error.value = routeLabel(errorMessage(e))
  } finally {
    if (seq === request) loading.value = false
  }
}, { immediate: true })

const unfiltered = computed(() => {
  const source = backend.value
  const list = source ? all.value.filter(s => s.source === source) : [...all.value]
  if (archived.value) {
    const ids = new Set(list.map(x => x.logicalId))
    for (const l of daemon.live) if (l.hidden && l.logicalId && !ids.has(l.logicalId)) list.push(l)
  }
  return threadRows(list, initialLive.value === null ? null : daemon.live, archived.value)
})
const rows = computed(() => {
  const q = filter.value.trim().toLowerCase()
  return q ? unfiltered.value.filter(x => summaryTitle(x.summary).toLowerCase().includes(q)) : unfiltered.value
})

const canClear = computed(() => archived.value && logicalSessions() && !loading.value && !error.value &&
  !restoring.value && !clearing.value && unfiltered.value.some(row => row.summary.logicalId && canDelete(rowTarget(row, true), true)))

function askClear() {
  if (!canClear.value) return
  // threadRows deduplicates by logical ID. Freeze the full set and deletion hints at confirmation.
  const targets = unfiltered.value.map(row => rowTarget(row, true))
  const count = targets.length
  const generation = connection.generation
  openLayer(ConfirmDialog, {
    title: t('Clear archived sessions?', '清空已归档会话？'),
    message: t(
      `Permanently delete all ${count} archived sessions across all projects, including those outside the current search? This deletes native histories and all Codex-spawned subthreads. Unsupported sessions are skipped. This cannot be undone.`,
      `永久删除所有项目的 ${count} 个归档会话，包括未匹配当前搜索的会话？将删除原生历史及 Codex 派生的所有子线程。不支持删除的会话会跳过。此操作不可撤销。`,
    ),
    confirm: t('Delete all', '全部删除'),
    run: async () => {
      if (closed || clearing.value || generation !== connection.generation) return
      clearing.value = true
      try {
        await clearArchive(targets, generation)
      } finally {
        clearing.value = false
        search.value?.focus()
      }
    },
  })
}

async function restore(row: HistoryRow): Promise<boolean> {
  const gen = connection.generation
  const logicalId = row.summary.logicalId
  if (!logicalId || restoring.value) return false
  restoring.value = true
  try {
    await call(Methods.SessionsRestore, { logicalId })
    return !closed && gen === connection.generation
  } catch (e) {
    if (!closed && gen === connection.generation) toast('error', t('Restore failed: ', '恢复失败：') + routeLabel(errorMessage(e)))
    return false
  } finally {
    restoring.value = false
    search.value?.focus()
  }
}

function menu(row: HistoryRow) {
  return sessionMenu(rowTarget(row, archived.value), logicalSessions(), archived.value ? () => restore(row) : undefined)
}

async function choose(row: HistoryRow) {
  if (archived.value && !await restore(row)) return
  openSession({ ...row.summary, session: row.session || undefined })
  closeDrawer()
  emit('close')
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') return // the dialog handles it
  if (e.key === 'Tab') {
    e.preventDefault()
    const items = scopes.value
    const i = items.findIndex(s => s.id === scope.value)
    switchScope(items[(i + (e.shiftKey ? -1 : 1) + items.length) % items.length].id)
    return
  }
  list.value?.onKey(e)
}
</script>

<template>
  <Modal :title="t('Resume a session', '恢复会话')" width="34rem" :dismissable="!clearing" @close="emit('close')">
    <template #header>
      <h2 class="mr-auto hidden shrink-0 text-[15px] font-semibold sm:block">{{ t('Resume a session', '恢复会话') }}</h2>
      <div ref="scopeBar" class="flex min-w-0 overflow-x-auto rounded-control border border-line p-0.5 text-meta [scrollbar-width:none] max-sm:mr-auto" data-testid="resume-scopes" @wheel="scrollScopes">
        <template v-for="(item, i) in scopes" :key="item.id">
          <span
            v-if="item.backendId && i > 0 && !scopes[i - 1].backendId"
            aria-hidden="true" class="mx-1 my-1 w-px shrink-0 self-stretch bg-line" data-testid="resume-scope-separator"
          />
          <button
            class="max-w-full shrink-0 truncate rounded px-2 py-0.5 max-md:px-2.5 max-md:py-1.5"
            :title="item.label"
            :class="scope === item.id ? 'bg-selected font-medium text-selected-fg' : 'text-muted hover:text-fg'"
            :aria-pressed="scope === item.id"
            :data-testid="item.backendId ? 'resume-backend' : 'resume-' + item.id"
            :data-backend="item.backendId"
            :disabled="restoring || clearing"
            @click="switchScope(item.id)"
          >{{ item.label }}</button>
        </template>
      </div>
    </template>
    <input
      ref="search"
      v-model="filter"
      autofocus
      :placeholder="t('Filter by title…', '按标题筛选…')"
      class="mb-2 w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
      data-testid="resume-filter"
      aria-keyshortcuts="Shift+F10"
      @keydown="onKey"
    />
    <div class="flex h-[min(55dvh,32rem)] flex-col" :aria-busy="loading || restoring || clearing">
      <div v-if="archived" class="mb-2 flex shrink-0 items-center justify-between gap-2 text-meta text-muted">
        <span>{{ t('Select a session to open it.', '选择会话以打开。') }}</span>
        <button
          class="shrink-0 rounded px-2 py-1 text-danger enabled:hover:bg-hover disabled:opacity-50"
          data-testid="resume-clear"
          :disabled="!canClear"
          @click="askClear"
        >{{ clearing ? t('Clearing…', '正在清空…') : t('Clear', '清空') }}</button>
      </div>
      <div v-if="loading || restoring || clearing" class="overflow-hidden px-3 py-1 motion-safe:animate-pulse" role="status" data-testid="resume-skeleton">
        <span class="sr-only">{{ t('Loading…', '正在加载…') }}</span>
        <div v-for="n in 14" :key="n" class="flex h-10 items-center gap-3" aria-hidden="true">
          <div class="mr-auto h-3 rounded bg-line" :class="n % 3 === 0 ? 'w-1/3' : n % 3 === 1 ? 'w-1/2' : 'w-2/5'" />
          <div v-if="scope !== 'current'" class="h-2.5 w-1/5 rounded bg-line" />
          <div class="h-2.5 w-9 rounded bg-line" />
          <div class="size-4 rounded bg-line" />
        </div>
      </div>
      <p v-else-if="error" class="px-1 py-3 text-sm text-danger">{{ t('History unavailable: ', '历史不可用：') + error }}</p>
      <ListBox
        v-else
        ref="list"
        :key="scope"
        :items="rows"
        class="min-h-0"
        max-height="100%"
        :empty="filter ? t('No matching sessions', '没有匹配的会话') : archived ? t('No archived sessions', '暂无已归档会话') : t('No saved sessions found', '暂未找到历史会话')"
        @choose="choose"
        @cancel="emit('close')"
      >
        <template #default="{ item }">
          <div class="group flex items-center gap-2" :style="{ paddingLeft: item.depth * 12 + 'px' }">
            <span v-if="item.depth" class="text-dim">↳</span>
            <span v-if="item.state === 'waiting'" class="font-semibold text-warning">?</span>
            <span class="min-w-0 flex-1 truncate" :class="item.state === 'working' && 'mg-sweep'">{{ summaryTitle(item.summary) }} {{ availability(item.summary.availability) }}</span>
            <span v-if="scope !== 'current'" class="max-w-[35%] truncate text-meta text-muted" :title="oneLine(item.summary.cwd)">{{ oneLine(item.summary.cwd) }}</span>
            <span class="shrink-0 text-[11px] text-dim">{{ relativeTime(item.summary.modified, now) }}</span>
            <ActionMenu
              :key="item.summary.logicalId || item.summary.file"
              class="shrink-0 max-md:[&>button]:p-2"
              :entries="menu(item)" :label="t('Session actions', '会话操作') + ' (Shift+F10)'"
              testid="resume-more"
              @mousedown.stop
            />
          </div>
        </template>
      </ListBox>
    </div>
  </Modal>
</template>
