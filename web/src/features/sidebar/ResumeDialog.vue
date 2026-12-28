<script setup lang="ts">
import { archiveSnapshot, availability, nearEnd, useSessionPages } from './list'
import { call, connection } from '@/stores/connection'
import { Methods, type SessionSummary } from '@/protocol/types'
import { computed, onUnmounted, watch, ref } from 'vue'
import { disambiguateLabels, routeLabel } from '@/stores/routes'
import { errorMessage } from '@/protocol/errors'
import { backendIdentityOf, backendTooltipOf, daemon, initialLive, ownerBackendOf } from '@/stores/daemon'
import { activeTab, openSession } from '@/stores/sessions'
import { previews, previewKey } from '@/stores/modelPreviews'
import { closeDrawer, openLayer, toast } from '@/stores/ui'
import { knownSummaryTitle, oneLine, relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { scrollThumb } from '@/lib/scroll'
import { ActionMenu, BrandIcon, ConfirmDialog, ListBox, Modal, resolveBrandMark } from '@/ui'
import { listStep } from '@/ui/keys'
import { canDelete, clearArchive, deletionPending, rowTarget, sessionMenu } from './actions'
import { keyOf, threadRows, type HistoryRow } from './history'
import { groupDelegates } from './projection'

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
  items.push({ id: 'archived', label: t('Archived', '已归档') })
  const entries: [string, string | undefined][] = []
  if (activeTab.value) {
    const preview = previews.value[previewKey(activeTab.value)]
    for (const r of preview?.routes ?? []) {
      if (r.backendId && r.backendId !== 'mixed') entries.push([r.backendId, r.backendName])
    }
  }
  for (const id of [...instances.value, ...sources.value, backend.value]) {
    if (id && id !== 'mixed') entries.push([id, backendIdentityOf(daemon.info, id)?.name])
  }
  const names = disambiguateLabels(entries)
  // One instance needs no filter; a selected one stays visible until reset.
  if (names.size < 2 && !backend.value) return items
  for (const [id, label] of names) items.push({ id: `backend:${id}`, backendId: id, label })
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
const restoring = ref(false)
const clearing = ref(false)
let closed = false
let refreshTimer: ReturnType<typeof setTimeout> | undefined
function cancelRefresh() {
  clearTimeout(refreshTimer)
  refreshTimer = undefined
}
onUnmounted(() => {
  closed = true
  cancelRefresh()
})

function switchScope(id: Scope) {
  if (restoring.value || clearing.value || preparing.value) return
  scope.value = id
}

const query = computed(() => filter.value.trim())
watch(pages, results => {
  if (!results.length) return
  for (const page of results) {
    for (const scan of page.discovery ?? []) if (scan.instance) instances.value.add(scan.instance)
    for (const { source } of page.sessions ?? []) if (source && source !== 'mixed') sources.value.add(source)
  }
})
watch(() => connection.generation, () => {

  instances.value.clear()
  sources.value.clear()
  if (backend.value) scope.value = 'current'
})

function load() {
  cancelRefresh()
  void start({
    ...(scope.value === 'current' ? { projectCwd: props.cwd } : { cwd: '' }),
    ...(archived.value ? { hidden: true } : {}),
    ...(query.value ? { query: query.value } : {}),
    ...(backend.value ? { source: backend.value } : {}),
  })
}

watch([scope, () => props.cwd, () => connection.generation, clearing, query], (
  [group, cwd, gen, deleting, q], [oldGroup, oldCwd, oldGen, wasDeleting, oldQuery], cleanup,
) => {
  if (deleting) return
  const sameScope = cwd === oldCwd && gen === oldGen && !wasDeleting

  if (sameScope && group === oldGroup && q !== oldQuery) {
    reset()
    const timer = setTimeout(load, 180)
    cleanup(() => clearTimeout(timer))
  } else load()
}, { immediate: true })

watch([() => daemon.historyVersion, clearing], ([, deleting], [, wasDeleting], cleanup) => {
  if (deleting || wasDeleting) return
  cancelRefresh()
  refreshTimer = setTimeout(() => {
    refreshTimer = undefined
    void refresh()
  }, 150)
  cleanup(cancelRefresh)
})

function archiveRows(list: SessionSummary[], waitingForTitles = false) {
  const ids = new Set(list.map(x => x.logicalId))
  const extra = daemon.live.filter(l => l.hidden && l.logicalId && !ids.has(l.logicalId)
    && (!waitingForTitles || knownSummaryTitle(l)))
  return threadRows([...list, ...extra], initialLive.value === null ? null : daemon.live, true)
}

const serverSearch = computed(() => !!query.value)
const searching = computed(() => serverSearch.value && pending.value)
const rows = computed(() => {
  const list = backend.value ? all.value.filter(s => s.source === backend.value) : all.value
  const result = archived.value && !serverSearch.value ? archiveRows(list, waiting.value)
    : threadRows(list, initialLive.value === null ? null : daemon.live, archived.value)
  const visible = result.filter(row => !deletionPending(row.summary))
  const { ordered, owners } = groupDelegates(visible, row => row.summary)
  return ordered.map(row => ({ ...row, indented: owners.has(row) }))
})

// No matches are not proof of an empty archive. Only a successful deletion
// of the complete selection can establish that, until history changes.
const clearedVersion = ref<number>()
const needSnapshot = computed(() => serverSearch.value || !!next.value || (total.value != null && all.value.length !== total.value))
const canClear = computed(() => archived.value && !loading.value && !error.value && !busy.value &&
  !restoring.value && !clearing.value && !preparing.value &&
  ((needSnapshot.value && clearedVersion.value !== daemon.historyVersion) || rows.value.some(row => row.summary.logicalId && canDelete(rowTarget(row, true)))))

async function askClear() {
  if (!canClear.value) return
  const generation = connection.generation
  const current = () => !closed && generation === connection.generation && archived.value
  let snapshot: HistoryRow[] = rows.value
  if (needSnapshot.value) {
    preparing.value = true
    try {
      const sessions = await archiveSnapshot(current)
      if (!sessions || !current()) return
      snapshot = archiveRows(sessions).filter(row => !deletionPending(row.summary))
    } catch {
      if (current()) toast('error', t('Could not load the complete archive. Try again.', '无法完整加载归档，请重试。'))
      return
    } finally {
      preparing.value = false
    }
  }
  // Freeze deduplicated IDs and deletion hints before confirmation.
  const targets = snapshot.map(row => rowTarget(row, true))
  if (!targets.some(target => target.logicalId && canDelete(target))) {
    toast('warning', t('No archived sessions can be deleted.', '暂无可删除的归档会话。'))
    return
  }
  const count = targets.length
  openLayer(ConfirmDialog, {
    title: t('Clear archived sessions?', '清空已归档会话？'),
    message: t(
      `Permanently delete all ${count} archived sessions across all projects, including those outside the current search? This deletes native histories and all spawned subthreads. Unsupported sessions are skipped. This cannot be undone.`,
      `永久删除所有项目的 ${count} 个归档会话，包括未匹配当前搜索的会话？将删除原生历史及派生的所有子线程。不支持删除的会话会跳过。此操作不可撤销。`,
    ),
    confirm: t('Delete all', '全部删除'),
    run: async () => {
      if (closed || clearing.value || generation !== connection.generation) return
      clearing.value = true
      try {
        if (await clearArchive(targets, generation)) clearedVersion.value = daemon.historyVersion
      } finally {
        clearing.value = false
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
  }
}

// ListBox rerenders its slots on cursor moves; derive actions only when their inputs change.
const rowProps = computed(() => rows.value.map(row => {
  const target = rowTarget(row, archived.value)
  const backendId = ownerBackendOf(row.summary)
  const identity = backendIdentityOf(daemon.info, backendId)
  const logo = identity?.logo && resolveBrandMark(identity.logo) ? identity.logo : ''
  return {
    title: target.title,
    logo,
    brandTooltip: logo ? backendTooltipOf(backendId, identity) : '',
    cwd: scope.value === 'current' && row.summary.cwd === props.cwd ? '' : oneLine(row.summary.cwd),
    entries: sessionMenu(target, archived.value ? () => restore(row) : undefined),
  }
}))
const hasRowBrand = computed(() => rowProps.value.some(r => !!r.logo))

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
      v-model="filter"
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
        <template #default="{ item, index }">
          <div class="group flex items-center gap-2" :style="item.indented ? { paddingLeft: '16px' } : undefined">
            <span
              v-if="hasRowBrand"
              class="flex size-4 shrink-0 items-center justify-center text-muted"
              :title="rowProps[index].brandTooltip || undefined"
              data-testid="session-brand"
            >
              <BrandIcon v-if="rowProps[index].logo" :logo="rowProps[index].logo" :size="15" />
            </span>
            <span v-if="item.state === 'waiting'" class="font-semibold text-warning">?</span>
            <span class="min-w-0 flex-1 truncate" :class="item.state === 'working' && 'mg-sweep'">{{ rowProps[index].title }} {{ availability(item.summary.availability) }}</span>
            <span v-if="rowProps[index].cwd" class="max-w-[35%] truncate text-meta text-muted" :title="rowProps[index].cwd">{{ rowProps[index].cwd }}</span>
            <span class="shrink-0 text-[11px] text-dim">{{ relativeTime(item.summary.modified, now) }}</span>
            <ActionMenu
              :key="item.summary.logicalId || item.summary.file"
              class="shrink-0 max-md:[&>button]:p-2"
              :entries="rowProps[index].entries" :label="t('Session actions', '会话操作') + ' (Shift+F10)'"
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
