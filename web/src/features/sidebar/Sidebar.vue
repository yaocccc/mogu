<script setup lang="ts">
import { useSessionPages, availability } from './list'
import { useClock } from '@/ui/timing'
import { computed, ref, watch } from 'vue'
import { connection } from '@/stores/connection'
import { activeHosts, closeParked, workKey } from '@/stores/active'
import { cancelChatSwitch, chatId, daemons, inWorkspace, profileById, switchTo } from '@/stores/daemons'
import { daemon, liveSession, pluginFooterOf } from '@/stores/daemon'
import { activate, activeTab, activeTabs, closeSession, getTab, isBusy, isDraft, newDraft, openSession, sessions, tabMeta, tabTitle, knownTabTitle, liveTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { browsing, pinned, workspace } from '@/stores/workspace'
import { usePref } from '@/stores/prefs'
import { closeDrawer } from '@/stores/ui'
import { findCommand, runCommand } from '@/ext'
import { useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import { oneLine, relativeTime, knownSummaryTitle } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { ActionMenu, type MenuEntry, Icon, IconButton, Region, Spinner } from '@/ui'
import PluginFooter from './PluginFooter.vue'
import ProjectPicker from './ProjectPicker.vue'
import SectionHeading from './SectionHeading.vue'
import PluginPanel from './PluginPanel.vue'
import { openResume, rowTarget, sessionMenu, tabTarget } from './actions'
import { dirName, mergeRecents, stateOf, summaryTitle, threadRows, unsavedLive, visibleRings, type HistoryRow, type RowState } from './history'

/**
 * RECENTS lists the project's threaded history (including unsaved sessions).
 * ACTIVE stays below it. A click views a session; an Active row's × takes it off
 * the list at once. On phones it is a drawer that closes once one is chosen.
 */
const recentPreview = 5
const expanded = ref(false)
const { pages, sessions: history, next, waiting, busy, loading, error, reset, detach, attach, refresh, more } = useSessionPages()
const hiddenIds = computed(() => new Set(daemon.live.filter(s => s.hidden).map(s => s.logicalId || s.session)))
const visible = (tab: Tab) => !hiddenIds.value.has(tab.logicalId || tab.session) && !tab.snapshot?.meta.hidden
const now = useClock(30_000)

const trimDir = (d: string) => d.replace(/\/+$/, '')
const rows = computed(() => {
  const live = browsing.value.loaded ? browsing.value.live : null
  // Keep saved, working sessions reachable even when their history page
  // hasn't been loaded. threadRows deduplicates by logical ID or file.
  const active = (next.value || waiting.value) && live ? live
    .filter(s => !s.hidden && s.file && stateOf(s.status) && trimDir(s.cwd) === trimDir(workspace.cwd))
    .map(s => ({ ...s, name: liveTitle(s) }))
    .filter(s => !waiting.value || knownSummaryTitle(s)) : []
  return threadRows([...history.value, ...active], live)
})
const fresh = computed(() => unsavedLive(browsing.value.live, workspace.cwd))
const tabFile = (x: Tab) => x.snapshot?.meta.file || x.file
const entries = computed(() =>
  mergeRecents(
    pinned.value ? [] : sessions.tabs.filter((x) => !isDraft(x) && visible(x)).map((x) => ({ id: x.id, logicalId: x.logicalId, session: x.session, file: tabFile(x) })),
    rows.value,
    fresh.value,
  ),
)
const draftViewed = computed(() => isDraft(activeTab.value))

// Only changing workspace or daemon process invalidates the displayed list.
// A guest chat can move the same workspace between foreground and background.
const historyScope = [
  () => workspace.cwd, () => daemons.current, () => pinned.value?.url ?? connection.url,
  () => browsing.value.info?.startedAt, () => browsing.value.info?.pid,
] as const
watch(historyScope, () => {
  reset()
  expanded.value = false
})
watch(
  [...historyScope, () => pinned.value, () => pinned.value?.call, () => pinned.value ? null : connection.generation,
    () => pinned.value ? null : connection.state],
  (_, __, cleanup) => {
    detach()
    const cwd = workspace.cwd
    const pin = pinned.value
    if (!cwd || (pin ? !pin.call : connection.state !== 'open')) return
    const timer = setTimeout(() => {
      const logical = browsing.value.info?.features?.includes('logicalSessionsV1') === true
      void attach({ cwd }, logical, pin?.call)
    }, 150)
    cleanup(() => clearTimeout(timer))
  },
  { immediate: true },
)
watch(() => browsing.value.historyVersion, (_, __, cleanup) => {
  if (!workspace.cwd || (pinned.value ? !pinned.value.call : connection.state !== 'open')) return
  const timer = setTimeout(refresh, 150)
  cleanup(() => clearTimeout(timer))
})

/** pick runs a navigation and closes the drawer on phones. */
function pick(after: () => void) {
  after()
  closeDrawer()
}

function tabState(tab: Tab): RowState {
  const m = tabMeta(tab)
  const live = liveSession(tab.session)
  const st = stateOf(m?.status ?? live?.status, m?.dialogs?.length ?? 0)
  if (st) return st
  return isBusy(tab) || tab.sending ? 'working' : ''
}

// ---- RECENTS entries ----

function entryMenu(tab: Tab | undefined, row: HistoryRow | null): MenuEntry[] {
  let target = tab && tabTarget(tab, tabTitle(tab))
  if (!target?.file && row) {
    target = rowTarget(row)
    if (pinned.value) target.session = undefined
  }
  return target ? sessionMenu(target, !!browsing.value.info?.features?.includes('logicalSessionsV1')) : []
}

/** The saved project of a directory, else the directory's own name. */
function projectName(cwd: string, projects = daemon.projects): string {
  return oneLine(projects.find((p) => trimDir(p.cwd) === trimDir(cwd))?.name) || oneLine(dirName(cwd))
}
const folded = usePref<{ recent: boolean; active: boolean }>('sidebar.folded', { recent: false, active: false }, (v) => !!v && typeof v === 'object')
function fold(id: 'recent' | 'active') {
  folded.value = { ...folded.value, [id]: !folded.value[id] }
}

const listEl = ref<HTMLElement | null>(null)
const previewing = computed(() => !expanded.value && entries.value.length > recentPreview)
const visibleRecents = computed(() => previewing.value ? entries.value.slice(0, recentPreview) : entries.value)
function pageRecents() {
  if (previewing.value) {
    expanded.value = true
    return
  }
  if (next.value) {
    expanded.value = true
    return more()
  }
  expanded.value = false
  pages.value = pages.value.slice(0, 1)
  if (listEl.value) listEl.value.scrollTop = 0
}

/** Compute the title, state and actions once per row. A running or waiting
 * session the loaded pages lack is listed from sessions.live. */
const recentShown = computed(() => visibleRecents.value.flatMap(({ key, tab: id, row, live }) => {
  const tab = id ? getTab(id) : undefined
  const state = (tab && tabState(tab)) || row?.state || (tab ? '' : stateOf(live?.status))
  const title = tab && (knownTabTitle(tab) || !row) ? oneLine(tabTitle(tab))
    : row ? summaryTitle(row.summary) : oneLine(liveTitle(live)) || t('New session', '新会话')
  const hint = row ? row.summary.file || row.summary.logicalId || '' : t('Running, not saved yet', '运行中，尚未保存')
  const indent = Math.max(0, (row?.depth ?? 0) - 1) * 12
  const owner = browsing.value.info
  const open = () => inWorkspace(() => {
    const same = owner === daemon.info || (owner?.startedAt && owner.startedAt === daemon.info?.startedAt && owner.pid === daemon.info.pid)
    if (id) activate(id)
    else if (row) openSession({ ...row.summary, session: same ? row.session || undefined : undefined })
    else if (live && same) openSession(live)
  })
  return [{ key, row, live, state, title, hint, indent, open, menu: entryMenu(tab, row) }]
}))

// ---- ACTIVE ----

function tabCwd(tab: Tab): string {
  return tabMeta(tab)?.cwd || tab.cwd || ''
}
/** Titles survive a background release (which drops the snapshot). */
const titles = new Map<string, string>()
const historyTitles = computed(() => new Map(history.value.map((h) => [h.logicalId || h.file, knownSummaryTitle(h)])))
function activeTitle(tab: Tab): string {
  const known = oneLine(knownTabTitle(tab)) || (!pinned.value && historyTitles.value.get(tab.logicalId || tabFile(tab)))
  if (known) titles.set(tab.id, known)
  return known || titles.get(tab.id) || oneLine(tabTitle(tab))
}
// Render each host in first-use order, not focus order. Only local rows
// may consult workspace lookups: different daemons routinely reuse IDs.
const shownActive = computed(() => {
  const front = chatId()
  const tabs = activeTabs.value.filter(visible)
  const labels = new Map<string, string>()
  for (const [id, feed] of activeHosts) {
    if (!(id === front ? tabs.length : feed.list?.rows.length)) continue
    const profile = profileById(id)
    const info = id === front ? daemon.info : feed.list?.info
    const label = oneLine(profile?.name) || oneLine(info?.hostname) || oneLine(profile?.hostname)
    labels.set(id, label || hostPort(feed.url))
  }
  const names = [...labels.values()]
  for (const [id, name] of labels) {
    if (names.indexOf(name) !== names.lastIndexOf(name)) labels.set(id, hostPort(activeHosts.get(id)!.url))
  }
  const hostName = (id: string) => labels.size > 1 ? labels.get(id) || '' : ''
  const local = tabs.map(tab => {
    const current = tab.id === sessions.activeId
    const state = tabState(tab)
    const cwd = tabCwd(tab)
    return {
      key: tab.id, current, state, unread: tab.unread && !current && !state,
      opening: tab.phase === 'opening' || tab.phase === 'subscribing',
      file: tabFile(tab), cwd, project: projectName(cwd), title: activeTitle(tab), host: hostName(front),
      open: () => { cancelChatSwitch(); activate(tab.id) },
      close: () => closeSession(tab.id),
    }
  })
  if (!activeHosts.has(front)) return local
  const rows: typeof local = []
  for (const [id, feed] of activeHosts) {
    if (id === front) {
      rows.push(...local)
      continue
    }
    const list = feed.list
    if (!list) continue
    const host = hostName(id)
    for (const item of list.rows) {
      const state = feed.status === 'online' ? stateOf(item.status) : ''
      rows.push({
        key: id + ':' + workKey(item), current: false, state, unread: item.unread && !state,
        opening: false, file: item.file, cwd: item.cwd, project: projectName(item.cwd, list.projects), host,
        title: oneLine(item.title) || oneLine(dirName(item.file)) || t('Untitled session', '未命名会话'),
        open: () => { void switchTo(id, item).catch(() => {}) },
        close: () => closeParked(list, item),
      })
    }
  }
  return rows
})

const canSettings = computed(() => !!findCommand('setting'))

// The footer gives the daemon name room first; meters that do not fit fold into "+N".
const footer = ref<HTMLElement | null>(null)
const footerWidth = useSize(footer, 'clientWidth', 288)
const ringMax = computed(() => visibleRings(pluginFooterOf(browsing.value.info)?.meters.length ?? 0, footerWidth.value))
</script>

<!--
  Layout: every row is inset 8px from the sidebar's edges and keeps a 16px
  gutter on its left, so headings, the project name, session
  titles and the daemon name all start on one line (24px).
  Leading markers (?, the opening spinner and
  connection dot) sit inside the gutter and never push the text.
  Sizes come from the design tokens: text-ui rows of h-row, text-caption
  headings and timestamps, rounded-control corners; the viewed session is
  bg-selected with text-selected-fg in medium weight. Search and "New session"
  are icon buttons at the right of the project row; "New session" is a button, never drawn as selected: a page that has just loaded sits on the
  new session and should not look as if something had been picked.
-->
<template>
  <div class="flex h-full flex-col" data-testid="sidebar">
    <ProjectPicker>
      <IconButton
        icon="search" :size="15" :label="t('Resume a session', '恢复会话')"
        class="flex h-8 w-8 shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:h-11 max-md:w-11"
        data-testid="open-resume" @click="openResume"
      />
      <button
        class="flex size-8 shrink-0 items-center justify-center rounded-control bg-fg bg-clip-padding text-bg hover:opacity-85 max-md:size-11 max-md:border-2 max-md:border-transparent"
        :title="t('New session', '新会话')"
        :aria-current="draftViewed ? 'page' : undefined"
        :data-active="draftViewed"
        data-testid="new-session"
        @click="pick(() => inWorkspace(() => newDraft()))"
      >
        <Icon name="plus" :size="16" aria-hidden="true" />
        <span class="sr-only" data-testid="new-session-label">{{ t('New session', '新会话') }}</span>
      </button>
    </ProjectPicker>

    <div ref="listEl" class="min-h-0 flex-1 overflow-y-auto px-2 pb-3" data-testid="sidebar-list">
      <!-- RECENTS: the project's history (and its running sessions not saved yet). -->
      <SectionHeading id="recent" :label="t('Recent', '最近')" :folded="folded.recent" @toggle="fold('recent')" />
      <template v-if="!folded.recent">
        <ul class="space-y-px" data-testid="history">
          <li
            v-for="e in recentShown"
            :key="e.key"
            class="group relative rounded-control hover:bg-hover"
            :data-testid="e.row ? 'history-row' : 'history-live'"
            :data-state="e.state"
            :data-depth="e.row?.depth ?? 0"
          >
            <button
              class="relative flex h-row w-full min-w-0 items-center gap-1.5 pr-2.5 text-left text-ui text-fg max-md:h-11"
              :class="e.menu.length ? 'max-md:pr-12' : ''"
              :style="{ paddingLeft: 16 + e.indent + 'px' }"
              :title="e.hint"
              data-testid="session-entry"
              :data-state="e.state"
              @click="pick(e.open)"
            >
              <span class="absolute inset-y-0 flex w-4 items-center justify-center" :style="{ left: e.indent + 'px' }" aria-hidden="true">
                <span v-if="e.state === 'waiting'" class="text-ui font-semibold leading-none text-warning" :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark">?</span>
              </span>
              <span v-if="e.row?.depth" class="w-3 shrink-0 text-dim" aria-hidden="true">↳</span>
              <span
                class="min-w-0 flex-1 truncate"
                :class="e.state === 'working' && 'mg-sweep'"
                :data-testid="e.row ? 'history-title' : 'entry-title'"
                >{{ e.title }} {{ availability(e.row?.summary.availability || e.live?.availability) }}</span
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
                <span class="shrink-0 text-caption tabular-nums text-dim/75 max-md:hidden" data-testid="history-time">{{ relativeTime(e.row.summary.modified, now) }}</span>
              </span>
            </button>
            <!-- Actions float over the row's end while it is hovered or focused:
                 the title keeps its place and width (no jump). -->
            <span
              v-if="e.menu.length"
              class="pointer-events-none absolute inset-y-0 right-0 flex items-center gap-0.5 pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 has-[[aria-expanded=true]]:pointer-events-auto has-[[aria-expanded=true]]:opacity-100 max-md:pointer-events-auto max-md:opacity-100"
              data-testid="row-actions"
            >
              <!-- The row's color is translucent over the panel: paint both, opaque,
                   and fade them in over the title's end. -->
              <span class="absolute inset-y-0 -left-6 right-0 rounded-r-control bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
                <span class="absolute inset-0 rounded-r-control bg-hover" />
              </span>
              <ActionMenu class="relative max-md:[&>button]:flex max-md:[&>button]:h-10 max-md:[&>button]:w-10 max-md:[&>button]:items-center max-md:[&>button]:justify-center" :entries="e.menu" :label="t('Session actions', '会话操作')" testid="history-more" />
            </span>
          </li>
        </ul>
        <button
          v-if="next || entries.length > recentPreview"
          class="flex h-row w-full items-center rounded-control pl-4 text-ui text-dim hover:bg-hover hover:text-fg disabled:opacity-50 max-md:h-11"
          data-testid="recent-load-more" :disabled="busy || waiting" @click="pageRecents"
        >{{ previewing || next ? t('Load more', '加载更多') : t('Show less', '收起') }}</button>
        <p v-if="error" class="pl-4 pr-5 py-1.5 text-meta text-dim">{{ t('History unavailable', '历史不可用') }}</p>
        <!-- Row-shaped placeholders while this daemon's history loads (refresh,
             switch, project change), so no empty state flashes first. -->
        <div v-else-if="loading && !rows.length && (workspace.cwd || !browsing.projectsLoaded)" class="space-y-px motion-safe:animate-pulse" role="status" data-testid="history-skeleton">
          <span class="sr-only">{{ t('Loading…', '正在加载…') }}</span>
          <div v-for="n in 4" :key="n" class="flex h-row items-center gap-3 pl-4 pr-2.5 max-md:h-11" aria-hidden="true">
            <div class="mr-auto h-2.5 rounded bg-line" :class="n % 2 ? 'w-3/5' : 'w-2/5'" />
            <div class="h-2 w-7 rounded bg-line max-md:hidden" />
          </div>
        </div>
        <p v-else-if="!rows.length && !fresh.length" class="pl-4 pr-5 py-1.5 text-meta text-dim">{{ t('No sessions found', '暂未找到会话') }}</p>
      </template>

      <!-- ACTIVE: viewed or created sessions plus background work across projects. -->
      <template v-if="shownActive.length">
        <SectionHeading id="active" :label="t('Active', '活跃')" :count="shownActive.length" :folded="folded.active" @toggle="fold('active')" />
        <ul v-if="!folded.active" class="space-y-px" data-testid="active">
          <li
            v-for="row in shownActive"
            :key="row.key"
            class="group relative rounded-control"
            :class="row.current ? 'bg-selected' : 'hover:bg-hover'"
            data-testid="active-row"
            :data-state="row.state"
          >
            <button
              class="relative flex h-row w-full min-w-0 items-center pl-4 pr-2.5 text-left text-ui max-md:h-11 max-md:pr-12"
              :title="row.file || row.cwd"
              :aria-current="row.current ? 'page' : undefined"
              data-testid="active-entry"
              :data-active="row.current"
              @click="pick(row.open)"
            >
              <span class="absolute inset-y-0 left-0 flex w-4 items-center justify-center" aria-hidden="true">
                <span v-if="row.state === 'waiting'" class="text-ui font-semibold leading-none text-warning" :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark">?</span>
                <Spinner v-else-if="row.opening && row.state !== 'working'" class="h-3 w-3" />
                <span
                  v-else-if="row.unread"
                  class="h-2 w-2 rounded-full bg-status-done"
                  :title="t('Finished while you were away', '在你离开时已完成')"
                  data-testid="state-dot"
                  data-dot="done"
                />
              </span>
              <span
                class="flex min-w-0 flex-1 items-center"
                :title="(row.host ? row.host + ' ' : '') + (row.project ? row.project + '/' : '') + row.title"
                data-testid="active-row-label"
              >
                <span v-if="row.host" class="mr-1 max-w-[24%] shrink-0 truncate text-caption text-muted" data-testid="row-daemon">{{ row.host }}</span>
                <span v-if="row.project" class="max-w-[30%] shrink-0 truncate text-dim" data-testid="row-project">{{ row.project }}</span>
                <span v-if="row.project" class="shrink-0 text-dim" aria-hidden="true">/</span>
                <span
                  class="min-w-0 flex-1 truncate"
                  :class="row.current ? 'text-selected-fg' : 'text-fg'"
                  data-testid="active-title"
                  >{{ row.title }}</span
                >
                <Spinner
                  v-if="row.state === 'working'"
                  class="ml-1.5 shrink-0 group-hover:invisible md:group-focus-within:invisible"
                  data-testid="active-spinner"
                />
              </span>
            </button>
            <!-- Close floats over the row's end while hovered or focused (always on phones). -->
            <span
              class="pointer-events-none absolute inset-y-0 right-0 flex items-center pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 max-md:pointer-events-auto max-md:opacity-100"
              data-testid="active-actions"
            >
              <span class="absolute inset-y-0 -left-6 right-0 rounded-r-control bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
                <span class="absolute inset-0 rounded-r-control" :class="row.current ? 'bg-selected' : 'bg-hover'" />
              </span>
              <IconButton
                icon="x" :size="13" :title="t('Close', '关闭')"
                class="relative flex h-6 w-6 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:h-10 max-md:w-10"
                :aria-label="t('Close', '关闭') + ' · ' + row.title"
                data-testid="active-close" @click.stop="row.close()"
              />
            </span>
          </li>
        </ul>
      </template>
    </div>

    <PluginPanel />

    <footer ref="footer" class="flex h-12 shrink-0 items-center gap-1 border-t border-line px-2" data-testid="sidebar-footer">
      <!-- The daemon switcher (features/daemons). -->
      <Region id="sidebar.daemon" single />
      <PluginFooter :max="ringMax" />
      <IconButton
        v-if="canSettings" icon="settings" :size="15" :label="t('Settings', '设置')"
        class="flex h-8 w-8 shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:h-10 max-md:w-10"
        data-testid="open-settings" @click="runCommand('/setting', null)"
      />
    </footer>
  </div>
</template>
