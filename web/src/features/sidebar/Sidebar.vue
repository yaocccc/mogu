<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon, liveSession } from '@/stores/daemon'
import { activate, activeTab, activeTabs, closeSession, isBusy, isDraft, newDraft, openSession, sessions, tabMeta, tabTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { workspace } from '@/stores/workspace'
import { usePref } from '@/stores/prefs'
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
import { dirName, mergeRecents, recentLimit, stateOf, summaryTitle, threadRows, unsavedLive, visibleRings, type HistoryRow, type MenuEntry, type RecentEntry, type RowState } from './history'

/**
 * The sidebar: project, New session, RECENTS (the project's history,
 * threaded by fork, with its running sessions not saved yet), ACTIVE (the
 * sessions viewed or created in this page, any project, memory only), Todo
 * and plan usage. A click views a session; an Active row's × takes it off
 * the list at once. On phones it is a drawer that closes once one is chosen.
 */
const history = ref<SessionSummary[]>([])
const historyState = ref<'loading' | 'ready' | 'failed'>('loading')
const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 30_000)
onBeforeUnmount(() => clearInterval(clock))

const rows = computed<HistoryRow[]>(() => threadRows(history.value, daemon.live))
const fresh = computed<SessionInfo[]>(() => unsavedLive(daemon.live, workspace.cwd))
const tabFile = (x: Tab) => x.snapshot?.meta.file || x.file
const trimDir = (d: string) => d.replace(/\/+$/, '')
const entries = computed<RecentEntry[]>(() =>
  mergeRecents(
    sessions.tabs.filter((x) => !isDraft(x)).map((x) => ({ id: x.id, session: x.session, file: tabFile(x) })),
    rows.value,
    fresh.value,
  ),
)
const draftViewed = computed(() => isDraft(activeTab.value))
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
  return entries
}

// ---- RECENTS entries ----

function tabOf(e: RecentEntry): Tab | undefined {
  return e.tab ? tabsById.value.get(e.tab) : undefined
}
function entryState(e: RecentEntry): RowState {
  const tab = tabOf(e)
  if (tab) return tabState(tab) || e.row?.state || ''
  if (e.row) return e.row.state
  return e.live ? stateOf(e.live.status) : ''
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
/** The saved project of a directory, else the directory's own name. */
function projectName(cwd: string): string {
  return daemon.projects.find((p) => trimDir(p.cwd) === trimDir(cwd))?.name || dirName(cwd)
}
/** Both sections fold from their headings; the choice is remembered. */
const folded = usePref<{ recent: boolean; active: boolean }>('sidebar.folded', { recent: false, active: false }, (v) => !!v && typeof v === 'object')
function fold(id: 'recent' | 'active') {
  folded.value = { ...folded.value, [id]: !folded.value[id] }
}
/** RECENTS shows this many rows until "Show more" is used. */
// A short window shows fewer (see recentLimit): the list area is measured.
const listEl = ref<HTMLElement | null>(null)
const listHeight = ref(0)
let listObserver: ResizeObserver | null = null
watch(listEl, (el) => {
  listObserver?.disconnect()
  listObserver = null
  if (!el) return
  listHeight.value = el.clientHeight
  if (typeof ResizeObserver !== 'undefined') {
    listObserver = new ResizeObserver(() => (listHeight.value = el.clientHeight))
    listObserver.observe(el)
  }
})
onBeforeUnmount(() => listObserver?.disconnect())
const limit = computed(() => recentLimit(listHeight.value, narrow.value ? 41 : 33))
const showAll = ref(false)
watch(
  () => workspace.cwd,
  () => (showAll.value = false),
)
/** The first rows; running or waiting ones stay visible beyond them. */
const recentShown = computed(() => {
  const all = entries.value
  if (showAll.value || all.length <= limit.value) return all
  return all.filter((e, i) => i < limit.value || entryState(e) !== '')
})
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
// ---- ACTIVE ----

/**
 * The only marks of an Active row are temporary: "?" while the session waits
 * for an answer, and a green dot once a run ended while you looked elsewhere
 * (until you view it). A running session only sweeps its title.
 */
function finishedUnseen(tab: Tab): boolean {
  return tab.unread && tab.id !== sessions.activeId && tabState(tab) === ''
}
function tabCwd(tab: Tab): string {
  return tabMeta(tab)?.cwd || tab.cwd || ''
}
/** A session of another project: its project leads the title. */
function otherProject(tab: Tab): boolean {
  const cwd = tabCwd(tab)
  return !!cwd && !!workspace.cwd && trimDir(cwd) !== trimDir(workspace.cwd)
}
/** Titles survive a background release (which drops the snapshot). */
const titles = new Map<string, string>()
const historyTitles = computed(() => new Map(history.value.map((h) => [h.file, summaryTitle(h)])))
function activeTitle(tab: Tab): string {
  const known = tab.snapshot ? oneLine(tabTitle(tab)) : historyTitles.value.get(tabFile(tab))
  if (known) titles.set(tab.id, known)
  return known || titles.get(tab.id) || oneLine(tabTitle(tab))
}
function tabOpening(tab: Tab): boolean {
  return tab.phase === 'opening' || tab.phase === 'subscribing'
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
        class="relative flex h-8 min-w-0 flex-1 items-center rounded-lg pl-5 pr-2 text-left text-[13px] font-medium text-fg max-md:h-10"
        :class="draftViewed ? 'bg-selected' : 'hover:bg-hover'"
        :aria-current="draftViewed ? 'page' : undefined"
        :data-active="draftViewed"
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

    <div ref="listEl" class="min-h-0 flex-1 overflow-y-auto px-2 pb-3" data-testid="sidebar-list">
      <!-- RECENTS: the project's history (and its running sessions not saved yet). -->
      <h2 class="pt-3" data-testid="recent-heading">
        <button
          class="group/h flex h-7 w-full items-center gap-1 rounded-lg pl-5 pr-2 text-left text-[11px] font-semibold uppercase tracking-wider text-dim hover:text-muted"
          :aria-expanded="!folded.recent"
          :title="folded.recent ? t('Expand', '展开') : t('Collapse', '收起')"
          data-testid="recent-fold"
          @click="fold('recent')"
        >
          <span>{{ t('Recent', '最近') }}</span>
          <span v-if="folded.recent && entries.length" class="font-normal tabular-nums normal-case tracking-normal">{{ entries.length }}</span>
          <Icon
            :name="folded.recent ? 'chevron-right' : 'chevron-down'"
            :size="12"
            class="ml-auto transition-opacity max-md:opacity-100"
            :class="folded.recent ? 'opacity-100' : 'opacity-0 group-hover/h:opacity-100 group-focus-visible/h:opacity-100'"
          />
        </button>
      </h2>
      <template v-if="!folded.recent">
      <ul class="space-y-px" data-testid="history">
        <li
          v-for="e in recentShown"
          :key="e.key"
          class="group relative rounded-lg hover:bg-hover"
          :data-testid="e.row ? 'history-row' : 'history-live'"
          :data-state="entryState(e)"
          :data-depth="e.row?.depth ?? 0"
        >
          <button
            class="relative flex h-8 w-full min-w-0 items-center gap-1.5 pr-2.5 text-left text-[13px] max-md:h-10"
            :class="entryMenu(e).length ? 'max-md:pr-10' : ''"
            :style="{ paddingLeft: 20 + indent(e) + 'px' }"
            :title="entryHint(e)"
            data-testid="session-entry"
            :data-state="entryState(e)"
            @click="openEntry(e)"
          >
            <span class="absolute inset-y-0 flex w-5 items-center justify-center" :style="{ left: indent(e) + 'px' }" aria-hidden="true">
              <span v-if="entryState(e) === 'waiting'" class="text-[13px] font-semibold leading-none text-warning" :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark">?</span>
            </span>
            <span v-if="e.row?.depth" class="w-3 shrink-0 text-dim" aria-hidden="true">↳</span>
            <span
              class="min-w-0 flex-1 truncate"
              :class="entryState(e) === 'working' && 'mg-sweep'"
              :data-testid="e.row ? 'history-title' : 'entry-title'"
              >{{ entryTitle(e) }}</span
            >
            <!-- The time gives way to the row actions while hovered, focused or
                 its menu is open; it keeps its width so the title never moves.
                 On phones the actions always show and the button's right
                 padding keeps the time clear of them. -->
            <span
              v-if="e.row"
              class="flex min-w-0 shrink-0 items-center gap-1.5 md:group-focus-within:invisible md:group-hover:invisible md:group-has-[[aria-expanded=true]]:invisible"
              data-testid="row-meta"
            >
              <span class="shrink-0 text-[11px] tabular-nums text-dim max-md:hidden" data-testid="history-time">{{ relativeTime(e.row.summary.modified, now) }}</span>
            </span>
          </button>
          <!-- Actions float over the row's end while it is hovered or focused:
               the title keeps its place and width (no jump). -->
          <span
            v-if="entryMenu(e).length"
            class="pointer-events-none absolute inset-y-0 right-0 flex items-center gap-0.5 pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 has-[[aria-expanded=true]]:pointer-events-auto has-[[aria-expanded=true]]:opacity-100 max-md:pointer-events-auto max-md:opacity-100"
            data-testid="row-actions"
          >
            <!-- The row's color is translucent over the panel: paint both, opaque,
                 and fade them in over the title's end. -->
            <span class="absolute inset-y-0 -left-6 right-0 rounded-r-lg bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
              <span class="absolute inset-0 rounded-r-lg bg-hover" />
            </span>
            <RowMenu class="relative" :entries="entryMenu(e)" :label="t('Session actions', '会话操作')" testid="history-more" />
          </span>
        </li>
      </ul>
      <button
        v-if="entries.length > limit"
        class="flex h-8 w-full items-center rounded-lg pl-5 pr-2.5 text-left text-[13px] text-dim hover:bg-hover hover:text-fg max-md:h-10"
        :aria-expanded="showAll"
        data-testid="recent-more"
        @click="showAll = !showAll"
      >
        {{ showAll ? t('Show less', '收起') : t('Show more', '展开显示') }}
      </button>
      <p v-if="historyState === 'failed'" class="px-5 py-1.5 text-xs text-dim">{{ t('History unavailable', '历史不可用') }}</p>
      <p v-else-if="historyState === 'loading' && !rows.length" class="px-5 py-1.5 text-xs text-dim">{{ t('Loading…', '正在加载…') }}</p>
      <p v-else-if="!rows.length && !fresh.length" class="px-5 py-1.5 text-xs text-dim">{{ t('No sessions in this project yet', '此项目还没有会话') }}</p>
      </template>

      <!-- ACTIVE: sessions viewed or created in this page (any project; memory only). -->
      <template v-if="activeTabs.length">
        <h2 class="pt-3" data-testid="active-heading">
          <button
            class="group/h flex h-7 w-full items-center gap-1 rounded-lg pl-5 pr-2 text-left text-[11px] font-semibold uppercase tracking-wider text-dim hover:text-muted"
            :aria-expanded="!folded.active"
            :title="folded.active ? t('Expand', '展开') : t('Collapse', '收起')"
            data-testid="active-fold"
            @click="fold('active')"
          >
            <span>{{ t('Active', '活跃') }}</span>
            <span v-if="folded.active" class="font-normal tabular-nums normal-case tracking-normal">{{ activeTabs.length }}</span>
            <Icon
              :name="folded.active ? 'chevron-right' : 'chevron-down'"
              :size="12"
              class="ml-auto transition-opacity max-md:opacity-100"
              :class="folded.active ? 'opacity-100' : 'opacity-0 group-hover/h:opacity-100 group-focus-visible/h:opacity-100'"
            />
          </button>
        </h2>
        <ul v-if="!folded.active" class="space-y-px" data-testid="active">
          <li
            v-for="tab in activeTabs"
            :key="tab.id"
            class="group relative rounded-lg"
            :class="tab.id === sessions.activeId ? 'bg-selected' : 'hover:bg-hover'"
            data-testid="active-row"
            :data-state="tabState(tab)"
          >
            <button
              class="relative flex h-8 w-full min-w-0 items-center gap-1.5 pl-5 pr-2.5 text-left text-[13px] max-md:h-10 max-md:pr-10"
              :title="tabFile(tab) || tabCwd(tab)"
              :aria-current="tab.id === sessions.activeId ? 'page' : undefined"
              data-testid="active-entry"
              :data-active="tab.id === sessions.activeId"
              @click="pick(() => activate(tab.id))"
            >
              <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center" aria-hidden="true">
                <span v-if="tabState(tab) === 'waiting'" class="text-[13px] font-semibold leading-none text-warning" :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark">?</span>
                <Spinner v-else-if="tabOpening(tab)" class="h-3 w-3" />
                <span
                  v-else-if="finishedUnseen(tab)"
                  class="h-2 w-2 rounded-full bg-status-done"
                  :title="t('Finished while you were away', '在你离开时已完成')"
                  data-testid="state-dot"
                  data-dot="done"
                />
              </span>
              <!-- Another project's session: its project leads the title. -->
              <span v-if="otherProject(tab)" class="flex max-w-[45%] shrink-0 items-center gap-1 text-dim" :title="tabCwd(tab)">
                <span class="truncate" data-testid="row-project">{{ projectName(tabCwd(tab)) }}</span>
                <span aria-hidden="true">/</span>
              </span>
              <span
                class="min-w-0 flex-1 truncate"
                :class="[tabState(tab) === 'working' && 'mg-sweep', tab.id === sessions.activeId ? 'font-medium text-fg' : 'text-fg']"
                data-testid="active-title"
                >{{ activeTitle(tab) }}</span
              >
            </button>
            <!-- Close floats over the row's end while hovered or focused (always on phones). -->
            <span
              class="pointer-events-none absolute inset-y-0 right-0 flex items-center pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 max-md:pointer-events-auto max-md:opacity-100"
              data-testid="active-actions"
            >
              <span class="absolute inset-y-0 -left-6 right-0 rounded-r-lg bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
                <span class="absolute inset-0 rounded-r-lg" :class="tab.id === sessions.activeId ? 'bg-selected' : 'bg-hover'" />
              </span>
              <button
                class="relative flex h-6 w-6 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg max-md:h-8 max-md:w-8"
                :title="t('Close', '关闭')"
                :aria-label="t('Close', '关闭') + ' · ' + activeTitle(tab)"
                data-testid="active-close"
                @click.stop="closeSession(tab.id)"
              >
                <Icon name="x" :size="13" />
              </button>
            </span>
          </li>
        </ul>
      </template>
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
