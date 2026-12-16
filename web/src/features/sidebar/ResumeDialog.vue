<script setup lang="ts">
import { archiveSnapshot, availability, nearEnd, useSessionPages } from './list'
import { call, connection } from '@/stores/connection'
import { Methods, type SessionSummary } from '@/protocol/types'
import { computed, onMounted, onUnmounted, watch, ref } from 'vue'
import { routeLabel } from '@/stores/routes'
import { errorMessage } from '@/protocol/errors'
import { daemon, initialLive, logicalSessions } from '@/stores/daemon'
import { activeTab, openSession } from '@/stores/sessions'
import { previews, previewKey, routed } from '@/stores/modelPreviews'
import { closeDrawer, openLayer, toast } from '@/stores/ui'
import { knownSummaryTitle, oneLine, relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { scrollThumb } from '@/lib/scroll'
import { ActionMenu, ListBox, Modal } from '@/ui'
import { listStep } from '@/ui/keys'
import { canDelete, clearArchive, rowTarget, sessionMenu } from './actions'
import ConfirmDialog from './ConfirmDialog.vue'
import { keyOf, summaryTitle, threadRows, type HistoryRow } from './history'

/** /resume: browse current, cross-project or archived sessions. */
const props = defineProps<{ cwd: string }>()
const emit = defineEmits<{ close: [] }>()

const { pages, sessions: all, total, pending, waiting, next, loading, busy, error, reset, start, refresh, more } = useSessionPages()
const preparing = ref(false)
const filter = ref('')
const list = ref<{ onKey: (e: KeyboardEvent) => boolean; $el?: HTMLElement } | null>(null)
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
  if (restoring.value || clearing.value || preparing.value) return
  scope.value = id
  search.value?.focus()
}

const query = computed(() => filter.value.trim())
let legacy = false
watch(pages, results => {
  if (!results.length) return
  legacy = !logicalSessions() || results[0].total == null
  for (const page of results) {
    for (const scan of page.discovery ?? []) if (scan.instance) instances.value.add(scan.instance)
    for (const { source } of page.sessions ?? []) if (source && source !== 'mixed') sources.value.add(source)
  }
})
watch(() => connection.generation, () => {
  legacy = false
  instances.value.clear()
  sources.value.clear()
  if (backend.value) scope.value = 'current'
})

function load() {
  const logical = logicalSessions()
  const indexed = logical && !legacy
  void start({
    cwd: scope.value === 'current' ? props.cwd : '',
    ...(archived.value ? { hidden: true } : {}),
    ...(indexed && query.value ? { query: query.value } : {}),
    ...(indexed && backend.value ? { source: backend.value } : {}),
  }, logical)
}

watch([scope, () => props.cwd, () => connection.generation, clearing, query], (
  [group, cwd, gen, deleting, q], [oldGroup, oldCwd, oldGen, wasDeleting, oldQuery], cleanup,
) => {
  if (deleting) return
  const sameScope = cwd === oldCwd && gen === oldGen && !wasDeleting
  if (legacy && sameScope) {
    // Old daemons ignore query/source. Backend filters share the all-projects list.
    const global = (s: Scope) => s === 'all' || s.startsWith('backend:')
    if (group === oldGroup || (global(group) && oldGroup && global(oldGroup))) return
  }
  if (sameScope && group === oldGroup && q !== oldQuery) {
    reset()
    const timer = setTimeout(load, 180)
    cleanup(() => clearTimeout(timer))
  } else load()
}, { immediate: true })

watch([() => daemon.historyVersion, clearing], ([, deleting], [, wasDeleting], cleanup) => {
  if (deleting || wasDeleting) return
  const timer = setTimeout(refresh, 150)
  cleanup(() => clearTimeout(timer))
})

function archiveRows(list: SessionSummary[], waitingForTitles = false) {
  const ids = new Set(list.map(x => x.logicalId))
  const extra = daemon.live.filter(l => l.hidden && l.logicalId && !ids.has(l.logicalId)
    && (!waitingForTitles || knownSummaryTitle(l)))
  return threadRows([...list, ...extra], initialLive.value === null ? null : daemon.live, true)
}

const serverSearch = computed(() => logicalSessions() && total.value != null && !!query.value)
const searching = computed(() => serverSearch.value && pending.value)
const unfiltered = computed(() => {
  const list = backend.value ? all.value.filter(s => s.source === backend.value) : all.value
  if (archived.value && !serverSearch.value) return archiveRows(list, waiting.value)
  return threadRows(list, initialLive.value === null ? null : daemon.live, archived.value)
})
const rows = computed(() => {
  const q = query.value.toLowerCase()
  return q && !serverSearch.value ? unfiltered.value.filter(x => summaryTitle(x.summary).toLowerCase().includes(q)) : unfiltered.value
})

// The search can have no matches even when other archived rows are deletable.
const needSnapshot = computed(() => serverSearch.value || !!next.value || (total.value != null && all.value.length !== total.value))
const canClear = computed(() => archived.value && logicalSessions() && !loading.value && !error.value && !busy.value &&
  !restoring.value && !clearing.value && !preparing.value &&
  (needSnapshot.value || unfiltered.value.some(row => row.summary.logicalId && canDelete(rowTarget(row, true), true))))

async function askClear() {
  if (!canClear.value) return
  const generation = connection.generation
  const current = () => !closed && generation === connection.generation && archived.value
  let snapshot = unfiltered.value
  if (needSnapshot.value) {
    preparing.value = true
    try {
      const sessions = await archiveSnapshot(current)
      if (!sessions || !current()) return
      snapshot = archiveRows(sessions)
    } catch {
      if (current()) toast('error', t('Could not load the complete archive. Try again.', '无法完整加载归档，请重试。'))
      return
    } finally {
      preparing.value = false
    }
  }
  // Freeze deduplicated IDs and deletion hints before confirmation.
  const targets = snapshot.map(row => rowTarget(row, true))
  if (!targets.some(target => target.logicalId && canDelete(target, true))) {
    toast('warning', t('No archived sessions can be deleted.', '暂无可删除的归档会话。'))
    return
  }
  const count = targets.length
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
  // Fetch ahead of the last rows. Wait at the end instead of wrapping around.
  if (listStep(e, true) === 1 && next.value && !preparing.value) {
    // The pointer also moves the cursor: read it from the list itself.
    const at = Number(list.value?.$el?.querySelector('[aria-selected="true"]')?.getAttribute('data-index') ?? 0)
    if (at >= rows.value.length - 4) void more()
    if (at === rows.value.length - 1) {
      e.preventDefault()
      return
    }
  }
  list.value?.onKey(e)
}

// Search results show their position even before the first scroll. Paging
// can change the scroll range without resizing the list's viewport.
const indicator = ref<ReturnType<typeof scrollThumb>>()
function updateIndicator() {
  const el = list.value?.$el
  indicator.value = el && scrollThumb(el.clientHeight, el.scrollHeight, el.scrollTop, el.offsetTop)
}
watch(list, (box, _, cleanup) => {
  updateIndicator()
  if (!box?.$el || typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(updateIndicator)
  observer.observe(box.$el)
  cleanup(() => observer.disconnect())
}, { flush: 'post' })
watch(rows, updateIndicator, { flush: 'post' })

function scrolled(e: Event) {
  if (e.type === 'scroll') updateIndicator()
  if (next.value && !preparing.value && nearEnd(e.currentTarget as HTMLElement, e)) void more()
}
</script>

<template>
  <Modal :title="t('Resume a session', '恢复会话')" width="34rem" :dismissable="!clearing" @close="emit('close')">
    <template #header>
      <h2 class="mr-auto hidden shrink-0 text-[15px] font-semibold sm:block">{{ t('Resume a session', '恢复会话') }}</h2>
      <div ref="scopeBar" class="flex min-w-0 overflow-x-auto rounded-control border border-line p-0.5 text-meta max-sm:mr-auto" data-testid="resume-scopes" @wheel="scrollScopes">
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
      :placeholder="t('Search sessions…', '搜索会话…')"
      :disabled="preparing"
      class="mb-2 w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
      data-testid="resume-filter"
      aria-keyshortcuts="Shift+F10"
      @keydown="onKey"
    />
    <div class="relative flex h-[min(55dvh,32rem)] flex-col" :aria-busy="busy || waiting || loading || restoring || clearing || preparing || searching">
      <div v-if="archived" class="mb-2 flex shrink-0 items-center justify-between gap-2 text-meta text-muted">
        <span>{{ t('Select a session to open it.', '选择会话以打开。') }}</span>
        <button
          class="shrink-0 rounded px-2 py-1 text-danger enabled:hover:bg-hover disabled:opacity-50"
          data-testid="resume-clear"
          :disabled="!canClear"
          @click="askClear"
        >{{ preparing ? t('Loading…', '正在加载…') : clearing ? t('Clearing…', '正在清空…') : t('Clear', '清空') }}</button>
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
        data-scroll-indicator="persistent"
        :key="scope"
        :items="rows"
        :item-key="row => keyOf(row.summary)"
        class="min-h-0"
        max-height="100%"
        :empty="searching ? t('Searching…', '搜索中…') : filter ? t('No matching sessions', '没有匹配的会话') : archived ? t('No archived sessions', '暂无已归档会话') : t('No saved sessions found', '暂未找到历史会话')"
        @choose="choose"
        @cancel="emit('close')"
        @scroll.passive="scrolled"
        @wheel.passive="scrolled"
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
      <div
        v-if="indicator" aria-hidden="true" data-testid="resume-scroll-thumb"
        class="pointer-events-none absolute right-px w-[3px] rounded-full bg-(--mg-scroll)"
        :style="{ top: indicator.start, height: indicator.length }"
      />
      <p v-if="!loading && !clearing && !restoring && (searching || waiting) && rows.length" class="mt-2 shrink-0 text-meta text-muted" role="status">{{ searching ? t('Searching…', '搜索中…') : t('Loading…', '正在加载…') }}</p>
    </div>
  </Modal>
</template>
