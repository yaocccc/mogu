<script setup lang="ts">
import { useSessionPages, availability } from './list'
import { useClock } from '@/ui/timing'
import { computed, ref, watch } from 'vue'
import { connection } from '@/stores/connection'
import { activeHosts, closeParked, workKey, workStatus } from '@/stores/active'
import { cancelChatSwitch, chatId, daemons, inWorkspace, profileById, switchTo } from '@/stores/daemons'
import { backendIdentityOf, backendTooltipOf, daemon, liveSession, ownerBackendOf, pluginFooterOf, sameDaemonInstance } from '@/stores/daemon'
import { activate, activeTab, activeTabs, closeSession, discardRecoveredDraft, getTab, hasWorkspaceDraft, isBusy, isDraft, onHome, showHome, startDraft, openSession, recoveredDrafts, sessions, tabLive, tabTitle, knownTabTitle, liveTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { browsing, pinned, projectName, workspace } from '@/stores/workspace'
import { closeDrawer, openLayer } from '@/stores/ui'
import { findCommand, runCommand } from '@/ext'
import { narrow, useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import { baseName, oneLine, relativeTime, knownSummaryTitle, trimDir } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { type MenuEntry, BrandIcon, ConfirmDialog, Icon, IconButton, Spinner, resolveBrandMark } from '@/ui'
import DaemonSwitcher from '@/features/daemons/DaemonSwitcher.vue'
import PluginFooter from './PluginFooter.vue'
import ProjectPicker from './ProjectPicker.vue'
import SectionHeading from './SectionHeading.vue'
import SidebarRowsSkeleton from './SidebarRowsSkeleton.vue'
import { cachedActiveRows, foldedSections as folded, rememberSidebarShape, sections } from './sections'
import PluginPanel from './PluginPanel.vue'
import SidebarRowAction from './SidebarRowAction.vue'
import { useHoldMenu } from './holdMenu'
import { deletionPending, openResume, rowTarget, sessionMenu, tabTarget } from './actions'
import { RECENT_PREVIEW as recentPreview, inProject, mergeRecents, savedLive, stateOf, summaryTitle, threadRows, unsavedLive, visibleBars, type HistoryRow, type RowState } from './history'

/**
 * RECENTS lists the project's threaded history (including unsaved sessions).
 * A click views a session; an Active row's × takes it off
 * the list at once. On phones it is a drawer that closes once one is chosen.
 */
const expanded = ref(false)
const { pages, sessions: history, next, waiting, busy, loading, error, reset, detach, attach, refresh, more } = useSessionPages()
const hiddenIds = computed(() => new Set(daemon.live.filter(s => s.hidden).map(s => s.logicalId || s.session)))
const tabFile = (x: Tab) => x.snapshot?.meta?.file || x.file
const visible = (tab: Tab) => !hiddenIds.value.has(tab.logicalId || tab.session) && !tab.snapshot?.meta?.hidden
  && !deletionPending({ logicalId: tab.logicalId, file: tabFile(tab), session: tab.session })
const now = useClock(30_000)

const rows = computed(() => {
  const live = browsing.value.loaded ? browsing.value.live : null
  // Keep saved, working sessions reachable even when their history page
  // hasn't been loaded. threadRows deduplicates by logical ID or file.
  const active = (next.value || waiting.value) && live ? live
    .filter(s => !s.hidden && savedLive(s) && stateOf(s.status)
      && inProject(s, workspace.cwd))
    .map(s => ({ ...s, name: liveTitle(s) }))
    .filter(s => !waiting.value || knownSummaryTitle(s)) : []
  return threadRows([...history.value, ...active], live)
})
const fresh = computed(() => unsavedLive(browsing.value.live, workspace.cwd))
const entries = computed(() =>
  mergeRecents(
    pinned.value ? [] : sessions.tabs.filter((x) => !isDraft(x) && visible(x)).map((x) => ({ id: x.id, logicalId: x.logicalId, session: x.session, file: tabFile(x) })),
    pinned.value ? rows.value : rows.value.filter(row => !deletionPending(row.summary)),
    pinned.value ? fresh.value : fresh.value.filter(live => !deletionPending(live)),
  ),
)
const draftViewed = computed(() => isDraft(activeTab.value) && !activeTab.value?.isolated)

function askDiscard(tab: Tab) {
  openLayer(ConfirmDialog, {
    title: t('Discard unsent draft?', '丢弃未发送的草稿？'),
    message: oneLine(tab.cwd), confirm: t('Discard', '丢弃'),
    run: () => discardRecoveredDraft(tab),
  })
}

// Only changing workspace or daemon process invalidates the displayed list.
// A guest chat can move the same workspace between foreground and background.
// Recent occurs at most once inside the ordered sections.
const recentLists = ref<HTMLElement[]>([])
const recentList = computed(() => recentLists.value[0])
const historyScope = [
  () => workspace.cwd, () => daemons.current, () => pinned.value?.url ?? connection.url,
  () => browsing.value.info?.startedAt, () => browsing.value.info?.pid,
] as const
watch(historyScope, () => {
  reset()
  expanded.value = false
  if (recentList.value) recentList.value.scrollTop = 0
})
let attached = false
watch(
  [...historyScope, () => pinned.value, () => pinned.value?.call, () => pinned.value ? null : connection.generation,
    () => pinned.value ? null : connection.state],
  (_, __, cleanup) => {
    attached = false
    detach()
    const cwd = workspace.cwd
    const pin = pinned.value
    if (!cwd || (pin ? !pin.call : connection.state !== 'open')) return
    const timer = setTimeout(() => {
      attached = true
      void attach({ projectCwd: cwd }, pin?.call)
    }, 150)
    cleanup(() => clearTimeout(timer))
  },
  { immediate: true },
)
watch(() => browsing.value.historyVersion, (_, __, cleanup) => {
  // The next attach covers hints up to dispatch, but not hints while its reply is pending.
  if (!attached) return
  const timer = setTimeout(refresh, 150)
  cleanup(() => clearTimeout(timer))
})

/** pick runs a navigation and closes the drawer on phones. */
function pick(after: () => void) {
  after()
  closeDrawer()
}

function tabState(tab: Tab): RowState {
  const m = tab.snapshot?.meta
  const live = tab.summary ?? liveSession(tab.session)
  return stateOf(m?.status ?? workStatus(live), m?.dialogs?.length ?? 0) || (isBusy(tab) || tab.sending ? 'working' : '')
}

// ---- RECENTS entries ----

function entryMenu(tab: Tab | undefined, row: HistoryRow | null, title: string): MenuEntry[] {
  let target = tab && tabTarget(tab, tabTitle(tab), row?.summary)
  if (!target?.file && row) {
    target = rowTarget(row)
    if (!target.file && target.logicalId) target.title = title
    if (pinned.value) target.session = undefined
  }
  return target ? sessionMenu(target) : []
}

function fold(id: 'recent' | 'active') {
  folded.value = { ...folded.value, [id]: !folded.value[id] }
}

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
  collapseRecents()
}

function collapseRecents() {
  expanded.value = false
  pages.value = pages.value.slice(0, 1)
  if (recentList.value) recentList.value.scrollTop = 0
}

/** Compute the title, state and actions once per row. A running or waiting
 * session the loaded pages lack is listed from sessions.live. */
const holdMenu = useHoldMenu()
function tabBackend(tab: Tab): string {
  return ownerBackendOf(tab.snapshot?.meta)
    || ownerBackendOf(tab.summary)
    || ownerBackendOf(tabLive(tab))
    || ownerBackendOf({ source: tab.source })
}

function rowBrand(info: typeof daemon.info, backendId: string) {
  const identity = backendIdentityOf(info, backendId)
  const logo = identity?.logo && resolveBrandMark(identity.logo) ? identity.logo : ''
  return { logo, brandTooltip: logo ? backendTooltipOf(backendId, identity) : '' }
}

const recentShown = computed(() => visibleRecents.value.flatMap(({ key, tab: id, row, live }) => {
  const tab = id ? getTab(id) : undefined
  const state = (tab && tabState(tab)) || row?.state || (tab ? '' : stateOf(live?.status))
  const title = tab && (knownTabTitle(tab) || !row) ? oneLine(tabTitle(tab))
    : row ? summaryTitle(row.summary) : oneLine(liveTitle(live)) || t('New session', '新会话')
  const hint = row ? row.summary.file || row.summary.logicalId || '' : t('Running, not saved yet', '运行中，尚未保存')
  const info = row?.summary ?? live
  const worktree = info?.cwd && inProject(info, workspace.cwd) && trimDir(info.cwd) !== trimDir(workspace.cwd)
    ? oneLine(info.cwd) : ''
  const indent = Math.max(0, (row?.depth ?? 0) - 1) * 12
  const owner = browsing.value.info
  const backendId = ownerBackendOf(row?.summary) || ownerBackendOf(live) || (tab ? tabBackend(tab) : '')
  const { logo, brandTooltip } = rowBrand(owner, backendId)
  const open = () => inWorkspace(() => {
    const same = owner === daemon.info || sameDaemonInstance(owner, daemon.info)
    if (id) activate(id)
    else if (row) openSession({ ...row.summary, session: same ? row.session || undefined : undefined })
    else if (live && same) openSession(live)
  })
  // Avoid a second question mark in the drawer when Active already shows it.
  const showWaiting = state === 'waiting' && (!narrow.value || folded.value.active || !id || !shownActive.value.some(r => r.key === id))
  return [{ key, row, live, state, showWaiting, title, hint, worktree, indent, logo, brandTooltip, open, menu: entryMenu(tab, row, title) }]
}))
const hasRecentBrand = computed(() => recentShown.value.some(e => !!e.logo))

// ---- ACTIVE ----

function tabCwd(tab: Tab): string {
  return tab.snapshot?.meta?.cwd || tab.cwd || ''
}
/** Titles survive a background release (which drops the snapshot). */
const titles = new Map<string, string>()
watch(() => sessions.tabs.map(t => t.id).join('\0'), () => {
  for (const id of titles.keys()) if (!getTab(id)) titles.delete(id)
})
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
    const { logo, brandTooltip } = rowBrand(daemon.info, tabBackend(tab))
    return {
      key: tab.id, current, state, unread: tab.unread && !current && !state,
      opening: tab.phase === 'opening' || tab.phase === 'subscribing',
      file: tabFile(tab), cwd, project: projectName(cwd), title: activeTitle(tab), host: hostName(front),
      logo, brandTooltip,
      open: () => { cancelChatSwitch(); activate(tab.id) },
      close: () => closeSession(tab.id),
    }
  })
  if (!activeHosts.has(front)) return withSources(local)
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
      const { logo, brandTooltip } = rowBrand(list.info, ownerBackendOf(item.live) || ownerBackendOf({ source: item.source }))
      rows.push({
        key: id + ':' + workKey(item), current: false, state, unread: item.unread && !state,
        opening: false, file: item.file, cwd: item.cwd, project: projectName(item.cwd, list.projects), host,
        title: oneLine(item.title) || oneLine(baseName(item.file)) || t('Untitled session', '未命名会话'),
        logo, brandTooltip,
        open: () => { void switchTo(id, item).catch(() => {}) },
        close: () => closeParked(list, item),
      })
    }
  }
  return withSources(rows)
})
const hasActiveBrand = computed(() => shownActive.value.some(r => !!r.logo))
// Name the project only when ACTIVE mixes sources: rows that all belong to
// this workspace on one daemon would repeat it on every line.
function withSources<T extends { host: string; cwd: string }>(rows: T[]): (T & { prefixed: boolean })[] {
  const here = trimDir(workspace.cwd)
  const mixed = rows.some(r => r.host || trimDir(r.cwd) !== here)
  return rows.map(r => ({ ...r, prefixed: mixed }))
}

rememberSidebarShape(() => shownActive.value.length)
const activePlaceholders = computed(() => daemon.loadingLive ? Math.max(0, cachedActiveRows() - shownActive.value.length) : 0)

const canSettings = computed(() => !!findCommand('setting'))

// Extra meters stay available in the details popover.
const footer = ref<HTMLElement | null>(null)
const footerWidth = useSize(footer, 'clientWidth', 288)
const barMax = computed(() => visibleBars(pluginFooterOf(browsing.value.info)?.meters.length ?? 0, footerWidth.value))
</script>

<template>
  <div class="mg-sidebar flex h-full flex-col" data-testid="sidebar">
    <ProjectPicker>
      <div class="flex shrink-0">
        <IconButton
          icon="search" :size="narrow ? 20 : 18" :stroke="2"
          :label="t('Resume a session', '恢复会话')"
          class="flex size-9 items-center justify-center rounded-control hover:bg-hover max-md:size-10"
          data-testid="open-resume" @click="openResume"
        />
      </div>
    </ProjectPicker>
    <nav class="shrink-0 px-1 pb-2 max-md:px-2">
      <button
        v-for="row in [
          { id: 'new-session', icon: 'plus' as const, title: t('New session', '新会话'), selected: draftViewed, run: startDraft },
          { id: 'open-home', icon: 'home' as const, title: t('Home', '首页'), selected: onHome, run: showHome },
        ]" :key="row.id"
        class="flex min-h-9 w-full items-center gap-2 rounded-control px-3 text-sm hover:bg-hover max-md:min-h-11"
        :class="row.selected && 'bg-hover'" :aria-current="row.selected ? 'page' : undefined"
        :data-active="row.selected" :data-testid="row.id" @click="pick(() => inWorkspace(row.run))"
      >
        <Icon :name="row.icon" :size="20" aria-hidden="true" />
        <span :data-testid="row.id + '-label'">{{ row.title }}</span>
        <span v-if="row.id === 'new-session' && hasWorkspaceDraft" data-testid="draft-dot"
          class="size-1.5 shrink-0 rounded-full bg-accent" :title="t('Unsent draft', '有未发送的草稿')">
          <span class="sr-only">{{ t('Unsent draft', '有未发送的草稿') }}</span>
        </span>
      </button>
    </nav>

    <div class="flex min-h-0 flex-1 flex-col overflow-y-auto px-1 max-md:px-2" data-testid="sidebar-list" data-scroll-indicator="long">
      <ul v-if="!pinned && recoveredDrafts.length" class="shrink-0">
        <li v-for="tab in recoveredDrafts" :key="tab.id" class="flex items-center rounded-control hover:bg-hover"
          :class="tab === activeTab && 'bg-selected'">
          <button class="flex min-h-9 min-w-0 flex-1 items-center gap-2 px-3 text-sm max-md:min-h-11"
            data-testid="recover-draft" :title="oneLine(tab.cwd)" :aria-current="tab === activeTab ? 'page' : undefined"
            @click="pick(() => activate(tab.id))">
            <span class="shrink-0">{{ t('Unsent draft', '未发送草稿') }}</span>
            <bdi class="truncate text-muted">{{ oneLine(baseName(tab.cwd)) }}</bdi>
          </button>
          <IconButton icon="trash" :size="16" :label="t('Discard draft', '丢弃草稿')"
            class="flex size-9 shrink-0 items-center justify-center rounded-control text-muted hover:text-danger max-md:size-11"
            data-testid="discard-draft" @click="askDiscard(tab)" />
        </li>
      </ul>
      <template v-for="{ id: section } in sections" :key="section">
      <!-- ACTIVE: viewed or created sessions plus background work across projects. -->
      <template v-if="section === 'active' && (shownActive.length || activePlaceholders)">
        <SectionHeading id="active" class="mg-sidebar-part" :label="t('Active', '活跃会话')" :count="shownActive.length" :folded="folded.active" @toggle="fold('active')" />
        <ul v-if="!folded.active" class="min-h-row space-y-px overflow-y-auto overscroll-contain max-md:min-h-10" data-testid="active" data-scroll-indicator="long">
          <li
            v-for="row in shownActive"
            :key="row.key"
            class="group relative rounded-control"
            :class="row.current ? 'bg-selected' : 'hover:bg-hover'"
            data-testid="active-row"
            :data-state="row.state"
          >
            <button
              class="mg-sidebar-entry max-md:h-10 max-md:pr-12"
              :title="row.file || row.cwd"
              :aria-current="row.current ? 'page' : undefined"
              data-testid="active-entry"
              :data-active="row.current"
              @click="pick(row.open)"
            >
              <span
                class="flex min-w-0 flex-1 items-center"
                :title="(row.host ? row.host + ' ' : '') + (row.project ? row.project + '/' : '') + row.title"
                data-testid="active-row-label"
              >
                <span
                  v-if="hasActiveBrand"
                  class="mr-1.5 flex size-4 shrink-0 items-center justify-center"
                  :class="row.current ? 'text-selected-fg/80' : 'text-muted'"
                  :title="row.brandTooltip || undefined"
                  data-testid="session-brand"
                >
                  <BrandIcon v-if="row.logo" :logo="row.logo" :size="15" />
                </span>
                <span v-if="row.host" class="mr-1 shrink-0 truncate text-caption text-muted" :class="hasActiveBrand ? 'max-w-[19%]' : 'max-w-[24%]'" data-testid="row-daemon">{{ row.host }}</span>
                <template v-if="row.prefixed && row.project">
                  <span class="shrink-0 truncate text-dim" :class="hasActiveBrand && row.host ? 'max-w-[24%]' : 'max-w-[30%]'" data-testid="row-project">{{ row.project }}</span>
                  <span class="shrink-0 text-dim" aria-hidden="true">/</span>
                </template>
                <span
                  class="min-w-0 flex-1 truncate"
                  :class="row.current ? 'text-selected-fg' : 'text-fg'"
                  data-testid="active-title"
                  >{{ row.title }}</span
                >
                <span
                  v-if="row.state === 'waiting'"
                  class="ml-1.5 w-3.5 shrink-0 text-center font-semibold leading-none text-warning md:group-hover:invisible md:group-focus-within:invisible"
                  :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark" aria-hidden="true"
                >?</span>
                <Spinner
                  v-else-if="row.state === 'working' || row.opening"
                  class="ml-1.5 shrink-0 md:group-hover:invisible md:group-focus-within:invisible"
                  data-testid="active-spinner"
                />
                <span
                  v-else-if="row.unread"
                  class="ml-1.5 flex shrink-0 text-status-done md:group-hover:invisible md:group-focus-within:invisible"
                  :title="t('Finished while you were away', '在你离开时已完成')"
                  data-testid="state-dot"
                  data-dot="done"
                ><Icon name="check" :size="14" :stroke="3" aria-hidden="true" /></span>
              </span>
            </button>
            <SidebarRowAction
              :current="row.current" :title="t('Close', '关闭')"
              :aria-label="t('Close', '关闭') + ' · ' + row.title"
              actions-testid="active-actions" data-testid="active-close" @click.stop="row.close()"
            />
          </li>
          <li v-if="activePlaceholders">
            <SidebarRowsSkeleton kind="active" :rows="activePlaceholders" data-testid="active-skeleton" />
          </li>
        </ul>
      </template>

      <!-- RECENTS: the project's history (and its running sessions not saved yet). -->
      <template v-else-if="section === 'recent'">
      <SectionHeading id="recent" class="mg-sidebar-part" :label="t('Recent', '最近会话')" :folded="folded.recent" @toggle="fold('recent')" />
      <div
        v-if="!folded.recent" ref="recentLists" data-testid="recent-list" data-scroll-indicator="long"
        class="max-h-max min-h-row flex-1 overflow-y-auto overscroll-contain max-md:min-h-10"
      >
        <ul class="space-y-px" data-testid="history">
          <li
            v-for="e in recentShown"
            :key="e.key"
            v-bind="narrow && e.menu.length ? holdMenu : {}"
            class="group relative rounded-control hover:bg-hover"
            :data-testid="e.row ? 'history-row' : 'history-live'"
            :data-state="e.state"
            :data-depth="e.row?.depth ?? 0"
          >
            <button
              class="mg-sidebar-entry gap-2 text-fg max-md:h-10"
              :style="{ paddingLeft: 12 + e.indent + 'px' }"
              :title="e.hint"
              data-testid="session-entry"
              :data-state="e.state"
              @click="pick(e.open)"
            >
              <span v-if="e.row?.depth" class="w-3 shrink-0 text-muted" aria-hidden="true">↳</span>
              <span class="flex min-w-0 flex-1 items-center">
                <span
                  v-if="hasRecentBrand"
                  class="mr-1.5 flex size-4 shrink-0 items-center justify-center text-muted"
                  :title="e.brandTooltip || undefined"
                  data-testid="session-brand"
                >
                  <BrandIcon v-if="e.logo" :logo="e.logo" :size="15" />
                </span>
                <template v-if="e.worktree">
                  <span class="max-w-[40%] shrink-0 truncate text-dim" :title="e.worktree" data-testid="recent-worktree">{{ baseName(e.worktree) }}</span>
                  <span class="shrink-0 text-dim" aria-hidden="true">/</span>
                </template>
                <span
                  class="min-w-0 flex-1 truncate"
                  :class="e.state === 'working' && 'mg-sweep'"
                  :data-testid="e.row ? 'history-title' : 'entry-title'"
                >{{ e.title }} {{ availability(e.row?.summary.availability || e.live?.availability) }}</span>
              </span>
              <span
                v-if="e.showWaiting" class="w-3.5 shrink-0 text-center font-semibold text-warning"
                :title="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark" aria-hidden="true"
              >?</span>
              <!-- On desktop the time gives way to the row actions while hovered,
                   focused or its menu is open; it keeps its width so the title
                   never moves. Phones open the menu by long press and keep it. -->
              <span
                v-if="e.row"
                class="shrink-0"
                :class="e.menu.length > 0 && 'md:group-focus-within:invisible md:group-hover:invisible md:group-has-[[aria-expanded=true]]:invisible'"
                data-testid="row-meta"
              >
                <span class="text-meta tabular-nums text-dim" data-testid="history-time">{{ relativeTime(e.row.summary.modified, now) }}</span>
              </span>
            </button>
            <SidebarRowAction
              v-if="e.menu.length" actions-testid="row-actions"
              :menu="{ entries: e.menu, label: t('Session actions', '会话操作'), testid: 'history-more' }"
            />
          </li>
        </ul>
        <div v-if="next || entries.length > recentPreview" class="flex h-row text-ui text-muted max-md:h-10">
          <button
            class="flex flex-1 items-center rounded-control pl-3 hover:bg-hover hover:text-fg disabled:opacity-50"
            data-testid="recent-load-more" :disabled="busy || waiting" @click="pageRecents"
          >
            {{ previewing || next ? t('Load more', '加载更多') : t('Show less', '收起') }}
            <Icon name="chevron-down" :size="14" class="ml-1" :class="!previewing && !next && 'rotate-180'" />
          </button>
          <button
            v-if="expanded && next && entries.length > recentPreview"
            class="shrink-0 rounded-control px-3 hover:bg-hover hover:text-fg disabled:opacity-50"
            data-testid="recent-collapse" :disabled="busy" @click="collapseRecents"
          >{{ t('Show less', '收起') }}</button>
        </div>
        <p v-if="error" class="pl-3 pr-5 py-1.5 text-meta text-dim">{{ t('History unavailable', '历史不可用') }}</p>
        <!-- Row-shaped placeholders while this daemon's history loads (refresh,
             switch, project change), so no empty state flashes first. -->
        <SidebarRowsSkeleton
          v-else-if="loading && !rows.length && (workspace.cwd || !browsing.projectsLoaded)"
          kind="recent" data-testid="history-skeleton"
        />
        <p v-else-if="!rows.length && !fresh.length" class="pl-3 pr-5 py-1.5 text-meta text-dim">{{ t('No sessions found', '暂未找到会话') }}</p>
      </div>

      </template>
      <!-- Recent grows into leftover space up to its content height; only then does the divider take the rest. -->
      <div v-else-if="section === 'divider'" class="mt-auto" aria-hidden="true" data-testid="sidebar-spacer" />
      <PluginPanel v-else :section="section" />
      </template>
    </div>

    <footer ref="footer" class="@container mx-1 mt-1 flex shrink-0 items-center gap-1 border-t border-line py-1 max-md:mx-2 max-md:pb-2" data-testid="sidebar-footer">
      <DaemonSwitcher />
      <PluginFooter :max="barMax" class="mr-1" />
      <IconButton
        v-if="canSettings" icon="settings" :size="19" :label="t('Settings', '设置')"
        class="flex size-9 shrink-0 items-center justify-center rounded-full text-muted hover:text-fg max-md:size-10"
        data-testid="open-settings" @click="runCommand('/setting', null)"
      />
    </footer>
  </div>
</template>
