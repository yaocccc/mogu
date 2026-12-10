<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon, liveSession } from '@/stores/daemon'
import { activate, closeTab, isBusy, newDraft, openSession, sessions, tabMeta, tabTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { workspace } from '@/stores/workspace'
import { ui } from '@/stores/ui'
import { findCommand, runCommand } from '@/ext'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import { oneLine, relativeTime } from '@/lib/format'
import { knownQuotas } from '@/lib/quota'
import { Icon, Region, Spinner } from '@/ui'
import PlanUsage from './PlanUsage.vue'
import ProjectPicker from './ProjectPicker.vue'
import RowMenu from './RowMenu.vue'
import TodoPanel from './TodoPanel.vue'
import { askDelete, askRename, openResume, tabTarget, type SessionTarget } from './actions'
import { dirName, mergeRecents, stateOf, summaryTitle, threadRows, unsavedLive, visibleRings, type HistoryRow, type MenuEntry, type RecentEntry, type RowState } from './history'

/**
 * The sidebar: project, New session, one RECENTS list (open tabs, drafts and
 * the project's history, threaded by fork), Todo and plan usage. On phones it
 * is a drawer that closes once a session is chosen.
 */
const history = ref<SessionSummary[]>([])
const historyState = ref<'loading' | 'ready' | 'failed'>('loading')
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const rows = computed<HistoryRow[]>(() => threadRows(history.value, daemon.live))
const fresh = computed<SessionInfo[]>(() => unsavedLive(daemon.live, workspace.cwd).filter((l) => !sessions.tabs.some((x) => x.session === l.session)))
const tabFile = (x: Tab) => x.snapshot?.meta.file || x.file
const entries = computed<RecentEntry[]>(() =>
  mergeRecents(
    sessions.tabs.map((x) => ({ id: x.id, session: x.session, file: tabFile(x) })),
    rows.value,
    fresh.value,
  ),
)
const tabsById = computed(() => new Map(sessions.tabs.map((x) => [x.id, x])))

// ---- RECENTS: reload on project change, sessions.changed and reconnects (debounced) ----
let loadSeq = 0
async function loadHistory() {
  const cwd = workspace.cwd
  if (!cwd || connection.state !== 'open') return
  const seq = ++loadSeq
  try {
    const v = await call(Methods.SessionsList, { cwd, limit: 200 })
    if (seq !== loadSeq || cwd !== workspace.cwd) return
    history.value = v.sessions ?? []
    historyState.value = 'ready'
  } catch {
    if (seq === loadSeq) historyState.value = 'failed'
  }
}
let debounce: ReturnType<typeof setTimeout> | undefined
watch(
  () => workspace.cwd,
  () => {
    history.value = []
    historyState.value = 'loading'
  },
)
watch(
  () => [workspace.cwd, daemon.historyVersion, connection.generation, connection.state],
  () => {
    clearTimeout(debounce)
    debounce = setTimeout(loadHistory, 150)
  },
  { immediate: true },
)
onBeforeUnmount(() => clearTimeout(debounce))

/** pick runs a navigation and closes the drawer on phones. */
function pick(after: () => void) {
  after()
  if (narrow.value) ui.drawerOpen = false
}

function tabState(tab: Tab): RowState {
  const m = tabMeta(tab)
  const live = liveSession(tab.session)
  const st = stateOf(m?.status ?? live?.status, m?.dialogs?.length ?? 0)
  if (st) return st
  return isBusy(tab) || tab.sending ? 'working' : ''
}

function tabMenu(tab: Tab): MenuEntry[] {
  const target = tabTarget(tab, tabTitle(tab))
  const entries: MenuEntry[] = []
  if (target?.file) {
    entries.push({ id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => askRename(target) })
    entries.push({ id: 'delete', label: t('Delete…', '删除…'), icon: 'trash', run: () => askDelete(target) })
  }
  entries.push({ id: 'close', label: t('Close tab', '关闭标签'), icon: 'x', run: () => closeTab(tab.id) })
  return entries
}

// ---- RECENTS entries ----

function tabOf(e: RecentEntry): Tab | undefined {
  return e.tab ? tabsById.value.get(e.tab) : undefined
}
function isActive(e: RecentEntry): boolean {
  return !!e.tab && e.tab === sessions.activeId
}
function entryState(e: RecentEntry): RowState {
  const tab = tabOf(e)
  if (tab) return tabState(tab) || e.row?.state || ''
  if (e.row) return e.row.state
  return e.live ? stateOf(e.live.status) : ''
}
function opening(e: RecentEntry): boolean {
  const tab = tabOf(e)
  return !!tab && (tab.phase === 'opening' || tab.phase === 'subscribing')
}
function entryTitle(e: RecentEntry): string {
  const tab = tabOf(e)
  if (tab && (tab.snapshot || !e.row)) return oneLine(tabTitle(tab))
  if (e.row) return summaryTitle(e.row.summary)
  return oneLine(e.live?.name || e.live?.title || '') || t('New session', '新会话')
}
function entryCwd(e: RecentEntry): string {
  const tab = tabOf(e)
  if (tab) return tabMeta(tab)?.cwd || tab.cwd || ''
  return e.row?.summary.cwd || e.live?.cwd || ''
}
const trimDir = (d: string) => d.replace(/\/+$/, '')
/** An open tab of another project: its directory is named on the row. */
function elsewhere(e: RecentEntry): boolean {
  const cwd = entryCwd(e)
  return !!e.tab && !e.row && !!cwd && !!workspace.cwd && trimDir(cwd) !== trimDir(workspace.cwd)
}
function entryHint(e: RecentEntry): string {
  if (e.row) return e.row.summary.file
  if (e.live) return t('Running, not saved yet', '运行中，尚未保存')
  const tab = tabOf(e)
  return (tab && tabFile(tab)) || entryCwd(e)
}
function entryMenu(e: RecentEntry): MenuEntry[] {
  const tab = tabOf(e)
  if (tab) {
    const entries = tabMenu(tab)
    // A saved session listed in history but not loaded yet: rename and delete by its file.
    if (e.row && !entries.some((m) => m.id === 'rename')) return [...rowMenu(e.row), ...entries]
    return entries
  }
  return e.row ? rowMenu(e.row) : []
}
function openEntry(e: RecentEntry) {
  if (e.tab) return pick(() => activate(e.tab))
  if (e.row) return openRow(e.row)
  if (e.live) {
    const l = e.live
    pick(() => openSession({ session: l.session, cwd: l.cwd }))
  }
}

function rowTarget(row: HistoryRow): SessionTarget {
  return { file: row.summary.file, session: row.session, title: summaryTitle(row.summary) }
}
function rowMenu(row: HistoryRow): MenuEntry[] {
  const target = rowTarget(row)
  return [
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => askRename(target) },
    { id: 'delete', label: t('Delete…', '删除…'), icon: 'trash', run: () => askDelete(target) },
  ]
}

function openRow(row: HistoryRow) {
  pick(() => openSession({ session: row.session || undefined, file: row.summary.file, cwd: row.summary.cwd }))
}

const canSettings = computed(() => !!findCommand('setting'))

// The footer gives the daemon name room first; plans that do not fit fold into "+N".
const footer = ref<HTMLElement | null>(null)
const footerWidth = ref(288)
let footerObserver: ResizeObserver | null = null
watch(footer, (el) => {
  footerObserver?.disconnect()
  footerObserver = null
  if (!el) return
  footerWidth.value = el.clientWidth || footerWidth.value
  if (typeof ResizeObserver !== 'undefined') {
    footerObserver = new ResizeObserver(() => (footerWidth.value = el.clientWidth || footerWidth.value))
    footerObserver.observe(el)
  }
})
onBeforeUnmount(() => footerObserver?.disconnect())
const ringMax = computed(() => visibleRings(knownQuotas(daemon.usage).length, footerWidth.value))

/** Child threads are indented in steps; the first level starts at the title column. */
function indent(e: RecentEntry): number {
  const d = e.row?.depth ?? 0
  return d > 0 ? (d - 1) * 12 : 0
}
</script>

<!--
  Layout: every row is inset 8px from the sidebar's edges and keeps a 20px
  gutter on its left, so headings, the project name, "New session", session
  titles, Todo steps and the daemon name all start on one line (28px).
  Leading markers (+, ?, the opening spinner, Todo status, the connection
  dot) sit inside the gutter and never push the text.
-->
<template>
  <div class="flex h-full flex-col" data-testid="sidebar">
    <ProjectPicker />

    <div class="flex items-center gap-1 px-2 pt-2">
      <button
        class="relative flex h-8 min-w-0 flex-1 items-center rounded-lg pl-5 pr-2 text-left text-[13px] font-medium text-fg hover:bg-hover max-md:h-10"
        data-testid="new-session"
        @click="pick(() => newDraft())"
      >
        <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center text-accent" aria-hidden="true"><Icon name="plus" :size="14" /></span>
        <span class="truncate" data-testid="new-session-label">{{ t('New session', '新会话') }}</span>
      </button>
      <button
        class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-hover hover:text-fg max-md:h-10 max-md:w-10"
        :title="t('Resume a session', '恢复会话')"
        :aria-label="t('Resume a session', '恢复会话')"
        data-testid="open-resume"
        @click="openResume"
      >
        <Icon name="search" :size="15" />
      </button>
    </div>

    <div class="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
      <!-- RECENTS: open tabs, drafts and the project's history in one list -->
      <h2 class="px-5 pb-1 pt-4 text-[11px] font-semibold uppercase tracking-wider text-dim" data-testid="recent-heading">{{ t('Recent', '最近') }}</h2>
      <ul class="space-y-px" data-testid="history">
        <li
          v-for="e in entries"
          :key="e.key"
          class="group relative rounded-lg"
          :class="isActive(e) ? 'bg-selected' : 'hover:bg-hover'"
          :data-testid="e.row ? 'history-row' : e.live ? 'history-live' : 'pinned-row'"
          :data-state="entryState(e)"
          :data-depth="e.row?.depth ?? 0"
          :data-open="e.tab ? 'true' : undefined"
        >
          <button
            class="relative flex h-8 w-full min-w-0 items-center gap-1.5 pr-2.5 text-left text-[13px] max-md:h-10"
            :class="entryMenu(e).length ? 'max-md:pr-10' : ''"
            :style="{ paddingLeft: 20 + indent(e) + 'px' }"
            :title="entryHint(e)"
            :data-testid="e.tab ? 'open-tab' : undefined"
            :data-active="e.tab ? isActive(e) : undefined"
            :data-state="e.tab ? entryState(e) : undefined"
            @click="openEntry(e)"
          >
            <span class="absolute inset-y-0 flex w-5 items-center justify-center" :style="{ left: indent(e) + 'px' }" aria-hidden="true">
              <span v-if="entryState(e) === 'waiting'" class="text-[13px] font-semibold leading-none text-warning" :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark">?</span>
              <Spinner v-else-if="opening(e)" class="h-3 w-3" />
            </span>
            <span v-if="e.row?.depth" class="w-3 shrink-0 text-dim" aria-hidden="true">↳</span>
            <span
              class="min-w-0 flex-1 truncate"
              :class="[entryState(e) === 'working' && 'mg-sweep', isActive(e) ? 'font-medium text-fg' : 'text-fg']"
              :data-testid="e.row ? 'history-title' : 'entry-title'"
              >{{ entryTitle(e) }}</span
            >
            <!-- Trailing details (other project, time, open dot) give way, as one
                 block, to the row actions while hovered, focused or its menu is
                 open; they keep their width so the title never moves. On phones
                 the actions always show and the button's right padding keeps
                 the details clear of them. -->
            <span
              v-if="elsewhere(e) || e.row || (e.tab && !isActive(e))"
              class="flex min-w-0 shrink-0 items-center gap-1.5 md:group-focus-within:invisible md:group-hover:invisible md:group-has-[[aria-expanded=true]]:invisible"
              data-testid="row-meta"
            >
              <span v-if="elsewhere(e)" class="max-w-[6rem] truncate text-[11px] text-dim" :title="entryCwd(e)" data-testid="row-project">{{ dirName(entryCwd(e)) }}</span>
              <span v-if="e.row" class="shrink-0 text-[11px] tabular-nums text-dim max-md:hidden" data-testid="history-time">{{
                relativeTime(e.row.summary.modified, now)
              }}</span>
              <span
                v-if="e.tab && !isActive(e)"
                class="mx-0.5 shrink-0 rounded-full"
                :class="tabOf(e)?.unread ? 'h-2 w-2 bg-accent' : 'h-1.5 w-1.5 bg-accent/50'"
                :title="tabOf(e)?.unread ? t('Finished in the background', '已在后台完成') : t('Open in a tab', '已在标签中打开')"
                :data-testid="tabOf(e)?.unread ? 'unread-dot' : 'open-dot'"
              />
            </span>
          </button>
          <!-- Actions float over the row's end while it is hovered or focused:
               the title keeps its place and width (no jump). -->
          <span
            v-if="e.tab || entryMenu(e).length"
            class="pointer-events-none absolute inset-y-0 right-0 flex items-center gap-0.5 pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 has-[[aria-expanded=true]]:pointer-events-auto has-[[aria-expanded=true]]:opacity-100 max-md:pointer-events-auto max-md:opacity-100"
            data-testid="row-actions"
          >
            <!-- The row's color is translucent over the panel: paint both, opaque,
                 and fade them in over the title's end. -->
            <span class="absolute inset-y-0 -left-6 right-0 rounded-r-lg bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
              <span class="absolute inset-0 rounded-r-lg" :class="isActive(e) ? 'bg-selected' : 'bg-hover'" />
            </span>
            <button
              v-if="e.tab"
              class="relative rounded-md p-1 text-dim hover:bg-line hover:text-fg max-md:hidden"
              :title="t('Close tab', '关闭标签')"
              :aria-label="t('Close tab', '关闭标签')"
              data-testid="tab-close"
              @click.stop="closeTab(e.tab)"
            >
              <Icon name="x" :size="13" />
            </button>
            <RowMenu
              v-if="entryMenu(e).length"
              class="relative"
              :entries="entryMenu(e)"
              :label="t('Session actions', '会话操作')"
              :testid="e.row ? 'history-more' : 'tab-more'"
            />
          </span>
        </li>
      </ul>
      <p v-if="historyState === 'failed'" class="px-5 py-1.5 text-xs text-dim">{{ t('History unavailable', '历史不可用') }}</p>
      <p v-else-if="historyState === 'loading' && !rows.length" class="px-5 py-1.5 text-xs text-dim">{{ t('Loading…', '正在加载…') }}</p>
      <p v-else-if="!rows.length && !fresh.length" class="px-5 py-1.5 text-xs text-dim">{{ t('No sessions in this project yet', '此项目还没有会话') }}</p>
    </div>

    <TodoPanel />

    <footer ref="footer" class="flex h-12 shrink-0 items-center gap-1 border-t border-line px-2" data-testid="sidebar-footer">
      <!-- The daemon switcher (features/daemons). -->
      <Region id="sidebar.daemon" single />
      <PlanUsage :max="ringMax" />
      <button
        v-if="canSettings"
        class="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-hover hover:text-fg"
        :title="t('Settings', '设置')"
        :aria-label="t('Settings', '设置')"
        data-testid="open-settings"
        @click="runCommand('/setting', null)"
      >
        <Icon name="settings" :size="15" />
      </button>
    </footer>
  </div>
</template>
