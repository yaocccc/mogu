<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { narrow, useSize } from '@/lib/media'
import { daemon } from '@/stores/daemon'
import { toggleSidebar, ui } from '@/stores/ui'
import { BrandIcon, Icon, IconButton, Spinner } from '@/ui'
import { useClock } from '@/ui/timing'
import { inboxTitle } from './navigation'
import { hosts, type Task } from './tasks'
import { board, useBoard } from './board'
import InboxPreview from './InboxPreview.vue'

const { groups, statuses, current, nextTask, marking, select, toggle, toggleRead } = useBoard()
const now = useClock(30_000)
const root = ref<HTMLElement | null>(null)
const list = ref<HTMLElement>()
const width = useSize(root, 'clientWidth', 900)
const single = computed(() => narrow.value || width.value < 720)
const detail = ref(false)
const previewing = computed(() => !!current.value && (!single.value || detail.value))
const sidebarShown = computed(() => narrow.value ? ui.drawerOpen : !ui.sidebarHidden)
const searchLabel = computed(() => t('Search sessions, projects or hosts', '搜索会话、项目或主机'))
const nextLabel = computed(() => t('Next task · Ctrl / ⌘ + ↓', '下一条 · Ctrl / ⌘ + ↓'))
// A press can outlive the selected row. Retire its DOM and never resolve
// a delayed click against a different host or a replacement result.
const target = computed(() => JSON.stringify([current.value?.key, current.value?.session, current.value?.version]))
let cancelOpen: (() => void) | undefined
function retireOpen() {
  cancelOpen?.()
  cancelOpen = undefined
}
watch([target, previewing], retireOpen)
function headerAction(event: MouseEvent, action: 'open' | 'mark') {
  const header = (event.currentTarget as HTMLElement).closest('header')
  const task = current.value
  if (!task || task.offline || !header || !root.value?.contains(header) || header.dataset.target !== target.value) return
  if (action === 'open') cancelOpen = task.open() || undefined
  else void toggleRead()
}
const markLabel = computed(() => current.value?.read ? t('Mark unread', '标记未读') : t('Mark read', '标记已读'))
const colors = { waiting: 'bg-warning', error: 'bg-danger', unread: 'bg-success', working: 'bg-accent' }

function age(task: Task) {
  const minutes = Math.max(0, Math.floor((now.value - task.at) / 60000))
  const duration = minutes < 60 ? minutes + 'm' : minutes < 1440 ? Math.floor(minutes / 60) + 'h' : Math.floor(minutes / 1440) + 'd'
  if (task.kind === 'working' || task.kind === 'waiting') return minutes ? duration : '<1m'
  return minutes ? duration + t(' ago', ' 前') : t('just now', '刚刚')
}
function choose(task: Task) {
  select(task)
  if (single.value) detail.value = true
}
function reveal(focus = false) {
  nextTick(() => {
    const row = list.value?.querySelector<HTMLElement>('[aria-current="true"]')
    if (focus) row?.focus({ preventScroll: true })
    row?.scrollIntoView({ block: 'nearest' })
  })
}
function next() {
  if (!nextTask.value) return
  choose(nextTask.value)
  reveal()
}
function onKey(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || ui.layers.length || ui.drawerOpen) return
  if ((event.metaKey || event.ctrlKey) && event.key === 'ArrowDown') {
    event.preventDefault()
    next()
  } else if (single.value && detail.value && event.key === 'Escape') {
    event.preventDefault()
    detail.value = false
  }
}
// Moving between groups remounts the row. Restore focus only when that
// row owned it, never while someone is typing in the preview or search.
watch([() => current.value?.key, () => current.value?.kind], () => {
  if (!current.value) detail.value = false
  else if (list.value?.querySelector('[aria-current="true"]') === document.activeElement) reveal(true)
})
watch(single, () => { detail.value = false })
watch(() => [board.query, board.host, board.group], () => { if (list.value) list.value.scrollTop = 0 })
onMounted(() => {
  if (list.value) list.value.scrollTop = board.scroll
  window.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  retireOpen()
  if (list.value && !(single.value && previewing.value)) board.scroll = list.value.scrollTop
  window.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="root" class="absolute inset-0 flex overflow-hidden" data-testid="inbox">
    <IconButton :icon="narrow ? 'menu' : 'sidebar'" :size="narrow ? 20 : 17"
      class="inbox-action absolute top-3.5 left-3 z-10 max-md:top-2.5 max-md:left-1"
      :label="sidebarShown ? t('Hide the sidebar', '隐藏侧栏') : t('Show the sidebar', '显示侧栏')"
      :aria-pressed="sidebarShown" :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'" @click="toggleSidebar" />
    <section v-show="!single || !previewing" class="flex min-w-0 flex-col" :class="single ? 'flex-1' : 'w-[45%] max-w-[42rem] shrink-0 border-r border-line'">
      <div class="flex min-h-15 shrink-0 items-center gap-2 pr-3 pl-12 sm:pr-4">
        <h1 class="mr-auto shrink-0 text-lg font-semibold sm:text-xl" data-testid="tab-title">{{ inboxTitle }}</h1>
        <label class="inbox-filter">
          <select v-model="board.host" :aria-label="t('Filter by host', '按主机筛选')" data-testid="inbox-host">
            <option :value="null">{{ t('All hosts', '全部主机') }}</option>
            <option v-for="host in hosts" :key="host.id" :value="host.id">{{ host.label }}{{ host.offline ? t(' (offline)', '（离线）') : '' }}</option>
          </select>
          <Icon name="chevron-down" :size="14" />
        </label>
        <label class="inbox-filter">
          <select v-model="board.group" :aria-label="t('Group by', '分组方式')" data-testid="inbox-group">
            <option value="status">{{ t('By status', '按状态') }}</option>
            <option value="project">{{ t('By project', '按项目') }}</option>
            <option value="host">{{ t('By host', '按主机') }}</option>
          </select>
          <Icon name="chevron-down" :size="14" />
        </label>
      </div>
      <label class="mx-3 mb-2 flex shrink-0 items-center gap-2 rounded-control border border-line bg-surface px-3 text-muted focus-within:border-accent sm:mx-4">
        <Icon name="search" :size="17" />
        <input v-model="board.query" type="search" autocomplete="off" :spellcheck="false" :placeholder="searchLabel" :aria-label="searchLabel"
          data-testid="inbox-search" class="min-h-9 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted max-md:min-h-11 max-md:text-base" />
      </label>
      <div ref="list" data-testid="inbox-list" @scroll="board.scroll = list?.scrollTop ?? 0" class="min-h-0 flex-1 divide-y divide-line overflow-y-auto overscroll-contain px-3 pb-6 sm:px-4">
        <div v-if="!groups.length" role="status" class="flex flex-col items-center gap-2 py-16 text-center text-control text-muted">
          <Spinner v-if="daemon.loadingLive" class="size-5" />
          <template v-else-if="board.query.trim() || board.host !== null">{{ t('No matching tasks', '没有匹配的任务') }}</template>
          <template v-else>
            <Icon name="inbox" :size="32" class="mb-1 text-dim" />
            <p class="font-medium text-fg">{{ t('Inbox is empty', '收件箱为空') }}</p>
            <p>{{ t('Pending requests, failures, new results and running tasks appear here.', '待处理请求、异常、新结果和进行中的任务会显示在这里。') }}</p>
          </template>
        </div>
        <section v-for="group in groups" :key="group.key" class="py-2">
          <h2>
            <button class="flex min-h-9 w-full items-center gap-2 rounded-control px-1 text-control font-semibold hover:bg-hover max-md:min-h-11"
              :aria-expanded="!board.folded.has(group.key)" data-testid="inbox-section" @click="toggle(group.key)">
              <Icon :name="board.folded.has(group.key) ? 'chevron-right' : 'chevron-down'" :size="16" />
              <Spinner v-if="group.status === 'working'" class="size-4" />
              <span v-else-if="group.status" class="grid size-4 place-items-center rounded-full text-meta text-white" :class="colors[group.status]" aria-hidden="true">
                <Icon v-if="group.status === 'unread'" name="check" :size="12" :stroke="3" />
                <template v-else>{{ group.status === 'waiting' ? '?' : '!' }}</template>
              </span>
              <span class="truncate">{{ group.title }}</span>
              <span class="min-w-5 rounded-full bg-hover px-1.5 text-meta tabular-nums">{{ group.rows.length }}</span>
            </button>
          </h2>
          <ul v-if="!board.folded.has(group.key)">
            <li v-for="task in group.rows" :key="task.key">
              <button class="relative flex w-full items-start gap-2 overflow-hidden rounded-control px-3 py-1.5 text-left text-control max-md:min-h-11 max-md:py-2"
                :class="current?.key === task.key ? 'bg-accent-soft' : 'hover:bg-hover'" :aria-current="current?.key === task.key ? 'true' : undefined"
                :title="task.title + '\n' + task.cwd" data-testid="inbox-task" :data-kind="task.kind" @click="choose(task)">
                <span v-if="current?.key === task.key" class="absolute inset-y-0 left-0 w-1 bg-accent" />
                <span class="grid h-[22px] w-5 shrink-0 place-items-center" :title="task.backend">
                  <BrandIcon v-if="task.logo" :logo="task.logo" :size="16" />
                  <Icon v-else name="terminal" :size="16" class="text-muted" />
                </span>
                <span class="min-w-0 flex-1">
                  <span class="flex items-center gap-2">
                    <span v-if="!group.status" class="size-2 shrink-0 rounded-full" :class="colors[task.kind]" :title="statuses[task.kind]" />
                    <span class="sr-only">{{ statuses[task.kind] }}</span>
                    <bdi class="min-w-0 truncate font-medium">{{ task.title }}</bdi>
                    <bdi class="max-w-[44%] shrink-[2] truncate text-ui text-muted">{{ [task.project, task.host].filter(Boolean).join(' · ') }}</bdi>
                    <span v-if="task.offline" class="ml-auto shrink-0 text-meta text-muted">{{ t('Offline', '离线') }}</span>
                    <span v-else-if="task.at" class="ml-auto shrink-0 text-meta tabular-nums text-muted">{{ age(task) }}</span>
                  </span>
                  <span v-if="task.summary && task.kind !== 'working'" class="block truncate text-ui text-muted">{{ task.summary }}</span>
                </span>
              </button>
            </li>
          </ul>
        </section>
      </div>
    </section>
    <section v-if="previewing && current" class="flex min-h-0 min-w-0 flex-1 flex-col" data-testid="inbox-detail">
      <header :key="target" :data-target="target" class="@container flex h-15 shrink-0 items-center gap-1 pr-3 whitespace-nowrap sm:gap-2 sm:pr-4" :class="single ? 'pl-11' : 'pl-4'">
        <IconButton v-if="single" icon="back" :label="t('Back to the list', '返回列表')" data-testid="inbox-back" class="inbox-action" @click="detail = false" />
        <BrandIcon v-if="!single && current.logo" :logo="current.logo" :size="18" />
        <Icon v-else-if="!single" name="terminal" :size="18" />
        <div class="flex min-w-0 flex-1 items-center gap-3">
          <h2 class="min-w-0 truncate font-semibold" :title="current.title">{{ current.title }}</h2>
          <span class="hidden max-w-1/2 shrink-[2] truncate text-ui text-muted @lg:block" :title="current.cwd">{{ [current.project, current.host, current.backend].filter(Boolean).join(' · ') }}</span>
        </div>
        <IconButton v-if="current.logicalId && current.version" :icon="current.read ? 'unread' : 'check'" :label="markLabel" data-testid="inbox-mark"
          class="inbox-action" :disabled="marking || current.offline" @click="headerAction($event, 'mark')" />
        <IconButton icon="chevron-down" :label="nextLabel" class="inbox-action" data-testid="inbox-next" :disabled="!nextTask" @click="next" />
        <button class="flex min-h-9 shrink-0 items-center gap-1 rounded-control px-1 text-control font-medium text-accent hover:bg-hover disabled:opacity-50 max-md:min-h-11"
          data-testid="inbox-open" :disabled="current.offline" :aria-label="t('Open session', '打开会话')" @click="headerAction($event, 'open')">
          <span class="hidden @md:inline">{{ t('Open session', '打开会话') }}</span><Icon name="external" :size="16" />
        </button>
      </header>
      <InboxPreview :task="current" @next="next" />
    </section>
    <div v-else-if="!single" class="grid flex-1 place-items-center text-control text-muted">{{ t('Select a task to preview it', '选择任务以预览会话') }}</div>
  </div>
</template>

<style scoped>
@reference '../../styles/main.css';
.inbox-filter {
  @apply relative min-w-0 max-w-[32%];
}
.inbox-filter select {
  @apply block min-h-8 max-w-full appearance-none truncate rounded-control border border-line bg-bg pr-7 pl-2 text-ui hover:bg-hover max-md:min-h-10;
  field-sizing: content;
}
.inbox-filter :deep(svg) {
  @apply pointer-events-none absolute top-1/2 right-2 -translate-y-1/2;
}
.inbox-action {
  @apply grid size-8 shrink-0 place-items-center rounded-control text-muted hover:bg-hover hover:text-fg disabled:opacity-40 max-md:size-10;
}
</style>
