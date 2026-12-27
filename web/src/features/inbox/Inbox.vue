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
const labels = computed(() => ({
  waiting: t('Waiting', '待处理'), error: t('Alert', '异常'),
  unread: t('Unread', '未读'), working: t('Running', '运行中'),
}))
const colors = { waiting: 'text-warning', error: 'text-danger', unread: 'text-accent', working: 'text-muted' }
const results = computed(() => {
  const q = filters.query.trim().toLowerCase()
  return tasks.value.filter(row => (filters.host === null || row.hostId === filters.host) &&
    (!q || [row.title, row.project, row.host, row.cwd, row.summary].some(s => s?.toLowerCase().includes(q))))
})
watch(hosts, all => {
  if (!all.some(h => h.id === filters.host)) filters.host = null
}, { immediate: true })
watch(() => [filters.host, filters.query], () => { if (list.value) list.value.scrollTop = 0 })
onMounted(() => {
  if (!list.value) return
  list.value.scrollTop = filters.scroll
  const i = results.value.findIndex(row => row.key === filters.selected)
  list.value.querySelectorAll<HTMLButtonElement>('button[data-kind]')[i]?.focus({ preventScroll: true })
})
function open(task?: Task) {
  if (!task) return
  filters.selected = task.key
  task.open()
}
onBeforeUnmount(() => { filters.scroll = list.value?.scrollTop ?? 0 })

// Let native buttons handle Enter and Space, including the separate read action.
function move(e: KeyboardEvent) {
  if (e.isComposing || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Enter' && e.target instanceof HTMLInputElement) {
    e.preventDefault()
    open(results.value.find(task => !task.offline))
    return
  }
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  const rows = Array.from(list.value?.querySelectorAll<HTMLButtonElement>('button[data-kind]:enabled') ?? [])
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
    <div class="mx-auto flex min-h-0 w-full max-w-4xl flex-1 flex-col px-3 sm:px-5">
      <label class="mb-2 flex shrink-0 items-center gap-2 rounded-control border border-line bg-surface px-3 text-muted focus-within:border-accent">
        <Icon name="search" :size="17" />
        <input v-model="filters.query" type="search" autocomplete="off" :spellcheck="false" :placeholder="searchLabel" :aria-label="searchLabel"
          data-testid="inbox-search" class="min-h-9 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted max-md:min-h-11 max-md:text-base" />
      </label>
      <div ref="list" data-testid="inbox-list" class="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-6">
        <div v-if="!results.length" role="status" class="flex flex-col items-center gap-2 py-16 text-center text-control text-muted">
          <Spinner v-if="daemon.loadingLive" class="size-5" />
          <template v-else-if="filters.query.trim() || filters.host !== null">{{ t('No matching tasks', '没有匹配的任务') }}</template>
          <template v-else><Icon name="inbox" :size="32" />{{ t('Inbox is empty', '收件箱为空') }}</template>
        </div>
        <ul v-else class="divide-y divide-line">
          <li v-for="task in results" :key="task.key" class="flex items-center gap-1 py-1">
            <button data-testid="inbox-task" :data-kind="task.kind" :disabled="task.offline" @click="open(task)"
              class="min-w-0 flex-1 rounded-control px-2 py-2 text-left text-control enabled:hover:bg-hover disabled:opacity-70">
              <span class="flex items-baseline gap-2">
                <span class="min-w-0 flex-1 truncate font-medium">{{ task.title }}</span>
                <span v-if="task.offline" class="shrink-0 text-caption text-muted">{{ t('Offline', '离线') }}</span>
                <span class="shrink-0 text-caption tabular-nums text-muted">{{ relativeTime(task.at, now) }}</span>
              </span>
              <span class="mt-0.5 flex items-center gap-2 text-caption text-muted">
                <span class="shrink-0 font-medium" :class="colors[task.kind]">{{ labels[task.kind] }}</span>
                <span class="max-w-[40%] truncate">{{ task.project }}</span>
                <span class="truncate" :title="task.host">{{ task.host }}</span>
              </span>
              <span v-if="task.summary" class="mt-0.5 block truncate text-caption text-muted">{{ task.summary }}</span>
            </button>
            <IconButton v-if="(task.kind === 'unread' || task.kind === 'error') && task.logicalId && task.version"
              :key="task.version" icon="check" :label="t('Mark as read', '标为已读') + ' · ' + task.title" data-testid="inbox-mark"
              class="grid size-10 shrink-0 place-items-center rounded-control text-muted enabled:hover:bg-hover enabled:hover:text-accent disabled:opacity-50 max-md:size-11"
              :disabled="task.offline || marking(task)" @click="mark(task)" />
          </li>
        </ul>
      </div>
    </div>
  </section>
</template>
