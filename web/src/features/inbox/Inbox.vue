<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { errorMessage } from '@/protocol/errors'
import { daemon } from '@/stores/daemon'
import { toast, toggleSidebar, ui } from '@/stores/ui'
import { Icon, IconButton, Spinner } from '@/ui'
import { useClock } from '@/ui/timing'
import { filters, inboxTitle } from './navigation'
import { canMarkUnread, hosts, marking, markTask, markUnread, tasks, type Task } from './tasks'

const list = ref<HTMLElement>()
const now = useClock(30_000)
const sidebarShown = computed(() => narrow.value ? ui.drawerOpen : !ui.sidebarHidden)
const searchLabel = computed(() => t('Search sessions, projects or hosts', '搜索会话、项目或主机'))
const results = computed(() => {
  const q = filters.query.trim().toLowerCase()
  return tasks.value.filter(row => (filters.host === null || row.hostId === filters.host) &&
    (!q || [row.title, row.project, row.host, row.cwd, row.summary].some(s => s?.toLowerCase().includes(q))))
})
const lanes = computed(() => [
  { kind: 'waiting', label: t('Waiting', '待处理'), color: 'text-warning' },
  { kind: 'error', label: t('Alert', '异常'), color: 'text-danger' },
  { kind: 'unread', label: t('Unread', '未读'), color: 'text-accent' },
  { kind: 'working', label: t('Running', '进行中'), color: 'text-muted' },
].map(lane => ({ ...lane, rows: results.value.filter(task => task.kind === lane.kind) })))

watch(hosts, all => {
  if (!all.some(h => h.id === filters.host)) filters.host = null
}, { immediate: true })
watch(() => [filters.host, filters.query], () => { if (list.value) list.value.scrollTop = 0 })
onMounted(() => {
  if (!list.value) return
  list.value.scrollTop = filters.scroll
  const i = results.value.findIndex(row => row.key === filters.selected)
  taskButtons(list.value)[i]?.focus({ preventScroll: true })
})
function open(task?: Task) {
  if (!task) return
  filters.selected = task.key
  task.open()
}
onBeforeUnmount(() => { filters.scroll = list.value?.scrollTop ?? 0 })

function taskButtons(root: Element) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('button[data-kind]'))
}

function adjacentCard(button: HTMLButtonElement, step: number) {
  const lane = button.closest<HTMLElement>('section[data-kind]')
  if (!lane || !list.value) return
  const columns = Array.from(list.value.querySelectorAll<HTMLElement>('section[data-kind]'))
  const row = taskButtons(lane).indexOf(button)
  for (let i = columns.indexOf(lane) + step; columns[i]; i += step) {
    const cards = taskButtons(columns[i])
    let nearest = -1
    cards.forEach((card, j) => {
      if (!card.disabled && (nearest < 0 || Math.abs(j - row) < Math.abs(nearest - row))) nearest = j
    })
    if (nearest < 0) continue
    // Follow the actual container layout, including sidebar changes, without a second breakpoint.
    if (columns[i].offsetLeft !== lane.offsetLeft) return cards[nearest]
    return
  }
}

// Let native buttons handle Enter and Space, including the separate read action.
function move(e: KeyboardEvent) {
  if (e.isComposing || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Enter' && e.target instanceof HTMLInputElement) {
    e.preventDefault()
    open(results.value.find(task => !task.offline))
    return
  }
  if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    if (!(e.target instanceof HTMLButtonElement) || !e.target.dataset.kind) return
    const next = adjacentCard(e.target, e.key === 'ArrowLeft' ? -1 : 1)
    if (next) {
      e.preventDefault()
      next.focus()
    }
    return
  }
  if (!list.value || (e.key !== 'ArrowDown' && e.key !== 'ArrowUp')) return
  const rows = taskButtons(list.value).filter(button => !button.disabled)
  const index = rows.indexOf(e.target as HTMLButtonElement)
  if (index < 0 && !(e.target instanceof HTMLInputElement)) return
  e.preventDefault()
  rows[index + (e.key === 'ArrowDown' ? 1 : -1)]?.focus()
}

async function undo() {
  try {
    await markUnread()
  } catch (e) {
    toast('warning', t('Could not mark as unread: ', '无法标为未读：') + errorMessage(e))
  }
}

function canMark(task: Task) {
  return (task.kind === 'unread' || task.kind === 'error') && task.logicalId && task.version
}

async function mark(task: Task) {
  try {
    await markTask(task)
  } catch (e) {
    toast('warning', t('Could not mark as read: ', '无法标为已读：') + errorMessage(e))
  }
}
</script>

<template>
  <section class="absolute inset-0 flex flex-col" data-testid="inbox" @keydown="move">
    <header class="flex min-h-14 shrink-0 items-center gap-2 px-3 sm:px-4">
      <IconButton :icon="narrow ? 'menu' : 'sidebar'" :size="narrow ? 20 : 17"
        class="grid size-9 shrink-0 place-items-center rounded-control text-muted hover:bg-hover hover:text-fg"
        :label="sidebarShown ? t('Hide the sidebar', '隐藏侧栏') : t('Show the sidebar', '显示侧栏')"
        :aria-pressed="sidebarShown" :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'" @click="toggleSidebar" />
      <h1 class="mr-auto shrink-0 text-lg font-semibold sm:text-xl" data-testid="tab-title">{{ inboxTitle }}</h1>
      <button v-if="canMarkUnread" type="button" data-testid="inbox-unread" @click="undo"
        class="min-h-9 shrink-0 rounded-control px-2 text-control text-accent hover:bg-hover max-md:min-h-11">
        {{ t('Mark unread', '标为未读') }}
      </button>
      <select v-model="filters.host" :aria-label="t('Filter by host', '按主机筛选')" data-testid="inbox-host"
        class="min-h-9 min-w-0 max-w-[50%] truncate rounded-control border border-line bg-surface px-2 text-control max-md:text-base">
        <option :value="null">{{ t('All hosts', '全部主机') }}</option>
        <option v-for="host in hosts" :key="host.id" :value="host.id">{{ host.label }}{{ host.offline ? t(' (offline)', '（离线）') : '' }}</option>
      </select>
    </header>
    <div class="flex min-h-0 w-full flex-1 flex-col px-3 sm:px-4">
      <label class="mb-3 flex shrink-0 items-center gap-2 rounded-control border border-line bg-surface px-3 text-muted focus-within:ring-2 focus-within:ring-focus">
        <Icon name="search" :size="17" />
        <input v-model="filters.query" type="search" autocomplete="off" :spellcheck="false" :placeholder="searchLabel" :aria-label="searchLabel"
          data-testid="inbox-search" class="min-h-9 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted focus-visible:outline-none max-md:min-h-11 max-md:text-base" />
      </label>
      <div ref="list" data-testid="inbox-list" class="@container min-h-0 flex-1 scroll-pt-10 overflow-y-auto overscroll-contain pb-6">
        <div v-if="!results.length" role="status" class="flex flex-col items-center gap-2 py-16 text-center text-control text-muted">
          <Spinner v-if="daemon.loadingLive" class="size-5" />
          <template v-else-if="filters.query.trim() || filters.host !== null">{{ t('No matching tasks', '没有匹配的任务') }}</template>
          <template v-else><Icon name="inbox" :size="32" />{{ t('Inbox is empty', '收件箱为空') }}</template>
        </div>
        <div v-else class="grid grid-cols-1 items-start gap-3 @4xl:grid-cols-4">
          <section v-for="lane in lanes" :key="lane.kind" data-testid="inbox-lane" :data-kind="lane.kind" :aria-label="lane.label"
            class="min-w-0 rounded-card bg-panel p-2" :class="{ 'hidden @4xl:block': !lane.rows.length }">
            <h2 class="sticky top-0 z-10 flex h-row items-center gap-2 bg-panel px-1.5 text-ui font-medium" :class="lane.color">
              <span aria-hidden="true" class="size-2 rounded-full bg-current" />
              {{ lane.label }}
              <span data-testid="inbox-lane-count" class="rounded-full bg-surface px-1.5 text-caption tabular-nums text-muted">{{ lane.rows.length }}</span>
            </h2>
            <ul v-if="lane.rows.length" class="mt-1 space-y-2">
              <li v-for="task in lane.rows" :key="task.key" class="relative rounded-card border border-line bg-bg">
                <button data-testid="inbox-task" :data-kind="task.kind" :disabled="task.offline" @click="open(task)"
                  class="block w-full rounded-card px-3 py-2 text-left text-control enabled:hover:bg-hover disabled:opacity-70 @4xl:py-2.5"
                  :class="{ '@max-4xl:pr-12': canMark(task) }">
                  <span class="line-clamp-2 font-medium wrap-anywhere">{{ task.title }}</span>
                  <span v-if="task.summary" class="mt-1 line-clamp-2 text-ui wrap-anywhere text-muted">{{ task.summary }}</span>
                  <span class="mt-1.5 flex flex-wrap items-baseline gap-x-2 text-meta text-muted @4xl:mt-2 @4xl:block"
                    :class="{ '@4xl:pr-10': canMark(task) }">
                    <span class="flex min-w-0 max-w-full items-baseline gap-2">
                      <span class="truncate" :title="task.project">{{ task.project }}</span>
                      <span v-if="task.offline" class="shrink-0 text-caption">{{ t('Offline', '离线') }}</span>
                    </span>
                    <span class="flex min-w-0 flex-auto items-baseline justify-between gap-2">
                      <span class="truncate" :title="task.host">{{ task.host }}</span>
                      <span class="shrink-0 text-caption tabular-nums">{{ relativeTime(task.at, now) }}</span>
                    </span>
                  </span>
                </button>
                <IconButton v-if="canMark(task)" :key="task.version" icon="check"
                  :label="t('Mark as read', '标为已读') + ' · ' + task.title" data-testid="inbox-mark"
                  class="absolute right-1 bottom-2 grid size-10 place-items-center rounded-control text-muted enabled:hover:bg-hover enabled:hover:text-accent disabled:opacity-50 max-md:size-11"
                  :disabled="task.offline || marking(task)" @click="mark(task)" />
              </li>
            </ul>
          </section>
        </div>
      </div>
    </div>
  </section>
</template>
