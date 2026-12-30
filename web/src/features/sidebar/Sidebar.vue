<script setup lang="ts">
import { availability } from './list'
import { useOffPageParents, useSidebarHistory, type HistoryPages } from './sidebarHistory'
import type { Project, SessionInfo } from '@/protocol/types'
import HistoryPager from './HistoryPager.vue'
import { useClock } from '@/ui/timing'
import { computed, ref, watch } from 'vue'
import { usePref } from '@/stores/prefs'
import { activeHosts, activity, childWork, workKey, workStatus } from '@/stores/active'
import { cancelChatSwitch, chatId, daemons, inWorkspace, profileById, switchTo } from '@/stores/daemons'
import { backendIdentityOf, backendTooltipOf, daemon, liveByLogicalId, ownerBackendOf, pluginFooterOf, sameDaemonInstance } from '@/stores/daemon'
import { activate, activeTab, discardRecoveredDraft, getTab, hasWorkspaceDraft, isBusy, isDraft, startDraft, openSession, recoveredDrafts, rememberHistoryRow, sessions, tabLive, tabProjectCwd, tabTime, tabTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { browsing, pinned, projectName } from '@/stores/workspace'
import { closeDrawer, openLayer } from '@/stores/ui'
import { findCommand, runCommand } from '@/ext'
import { narrow, useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import { baseName, oneLine, knownSummaryTitle, pickTitle } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { type MenuEntry, ConfirmDialog, Icon, IconButton, resolveBrandMark } from '@/ui'
import DaemonSwitcher from '@/features/daemons/DaemonSwitcher.vue'
import PluginFooter from './PluginFooter.vue'
import ProjectPicker from './ProjectPicker.vue'
import SectionHeading from './SectionHeading.vue'
import SidebarRowsSkeleton from './SidebarRowsSkeleton.vue'
import { cachedActiveRows, foldedSections as folded, rememberSidebarShape, sections } from './sections'
import PluginPanel from './PluginPanel.vue'
import ProjectHeading from './ProjectHeading.vue'
import SessionRows, { type SessionRow } from './SessionRows.vue'
import { previewRows, projectDir, projectSessions } from './projection'
import { deletionPending, openProjectForm, openResume, rowTarget, sessionMenu, tabTarget } from './actions'
import { RECENT_PREVIEW as recentPreview, keyOf, mergeRecents, savedLive, stateOf, summaryTitle, threadRows, unsavedLive, visibleBars, type HistoryRow, type RowState } from './history'

const groupBy = usePref<'status' | 'project'>('sidebar.groupBy', 'status', v => v === 'status' || v === 'project')
const openProjectKeys = usePref<string[]>('sidebar.openProjects', [], v =>
  Array.isArray(v) && v.every(key => typeof key === 'string'))
const openProjects = computed(() => new Set(openProjectKeys.value))
function setProjectOpen(key: string, open = !openProjects.value.has(key)) {
  const next = new Set(openProjects.value)
  if (open) next.add(key)
  else next.delete(key)
  // Only the current workspace has a complete list of saved projects.
  // Leave other hosts and the transient No project group alone.
  if (browsing.value.projectsLoaded) {
    const present = new Set(projects.value.map(group => group.key))
    for (const id of next) {
      const [host, , name] = id.split('\0')
      if (host === daemons.current && name && !present.has(id)) next.delete(id)
    }
  }
  openProjectKeys.value = [...next]
}

// Loading more history is independent of opening a group and isn't persisted.
const expanded = ref(false)
const expandedHistory = ref(new Set<string>())
watch(groupBy, () => expandedHistory.value.clear())
const recentLists = ref<HTMLElement[]>([])
const { all, projects: registered, scoped, history, pageFor, collapse, loadMore } = useSidebarHistory(groupBy, () => {
  expanded.value = false
  expandedHistory.value.clear()
  if (recentLists.value[0]) recentLists.value[0].scrollTop = 0
})
const hiddenIds = computed(() => new Set(daemon.live.filter(s => s.hidden || s.delegatedBy).map(s => s.logicalId || s.session)))
const tabFile = (x: Tab) => x.snapshot?.meta?.file || x.file
const visible = (tab: Tab) => !tab.delegatedBy && !hiddenIds.value.has(tab.logicalId || tab.session) && !tab.snapshot?.meta?.hidden
  && !deletionPending({ logicalId: tab.logicalId, file: tabFile(tab), session: tab.session })
const now = useClock(30_000)

const historyByKey = computed(() => new Map(history.value.map(h => [keyOf(h), h])))
const rows = computed(() => {
  const live = browsing.value.loaded ? browsing.value.live : null
  const list = history.value.filter(s => !s.delegatedBy)
  for (const s of live ?? []) {
    if (s.hidden || s.delegatedBy || !savedLive(s) || !stateOf(s.status) || historyByKey.value.has(keyOf(s))) continue
    const page = pageFor(s)
    if (page.waiting.value && !knownSummaryTitle(s)) continue
    // A first send can gain a native identity before the next history refresh.
    // Insert only missing work by activity within its own cursor chain. Never
    // move a published row based on a live update or the selected tab.
    const before = list.findIndex(row => row.modified < s.modified && pageFor(row) === page)
    list.splice(before < 0 ? list.length : before, 0, s)
  }
  return threadRows(list, live)
})
const fresh = computed(() => unsavedLive(browsing.value.live))
const views = computed(() => sessions.tabs.filter(tab => !isDraft(tab) && visible(tab)))
const entries = computed(() =>
  mergeRecents(
    pinned.value ? [] : views.value.map(tab => ({
      id: tab.id, logicalId: tab.logicalId, session: tab.session || tab.summary?.session || '', file: tabFile(tab),
    })),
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

/** pick runs a navigation and closes the drawer on phones. */
function pick(after: () => void) {
  after()
  closeDrawer()
}

function tabState(tab: Tab): RowState {
  const m = tab.snapshot?.meta
  const live = tab.summary ?? tabLive(tab)
  // The submit reply may release the editor before the first working patch.
  const op = tab.receipt
  const firstSend = !m?.messageCount && op && tab.echoes.has(op.operationId)
    && (op.state === 'send_attempting' || (op.state === 'accepted' && op.reason !== 'terminal_unknown'))
  return stateOf(m?.status ?? workStatus(live), m?.dialogs?.length ?? 0) || (isBusy(tab) || tab.sending || firstSend ? 'working' : '')
}

// ---- RECENTS entries ----

function entryMenu(tab: Tab | undefined, row: HistoryRow | null, title: string): MenuEntry[] {
  let target = tab && tabTarget(tab, title, row?.summary)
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

function collapseRecents() {
  expanded.value = false
  collapse(all)
  if (recentLists.value[0]) recentLists.value[0].scrollTop = 0
}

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

const children = computed(() => childWork(daemon.live))
const missingParents = computed(() => {
  const ids = new Set(children.value.keys())
  if (!pinned.value) for (const row of rows.value) ids.delete(row.summary.logicalId || '')
  for (const tab of views.value) ids.delete(tab.logicalId || '')
  return [...ids].filter(id => (!hiddenIds.value.has(id) || children.value.get(id)?.status === 'waiting')
    && !deletionPending({ logicalId: id, file: '' }))
})
const parents = useOffPageParents(missingParents)

function projected(state: RowState, child?: SessionInfo, open = () => { cancelChatSwitch(); if (child) openSession(child) }) {
  const waiting = child?.status === 'waiting'
  return {
    state: waiting ? 'waiting' as const : state || stateOf(workStatus(child)),
    openWaiting: waiting ? open : undefined,
  }
}

const liveOrder = computed(() => new Map(browsing.value.live.map((s, i) => [s.session, i])))
const recentShown = computed(() => entries.value.map(({ key, tab: id, row, live }) => {
  const tab = id ? getTab(id) : undefined
  const state = (tab && tabState(tab)) || row?.state || (tab ? '' : stateOf(live?.status))
  const title = tab ? tabTitle(tab)
    : row ? summaryTitle(row.summary) : knownSummaryTitle(live) || t('New session', '新会话')
  const hint = row ? row.summary.file || row.summary.logicalId || '' : t('Running, not saved yet', '运行中，尚未保存')
  const info = row?.summary ?? live
  const projectCwd = info?.projectCwd || info?.cwd || ''
  const owner = browsing.value.info
  const backendId = ownerBackendOf(row?.summary) || ownerBackendOf(live) || (tab ? tabBackend(tab) : '')
  const { logo, brandTooltip } = rowBrand(owner, backendId)
  const open = () => inWorkspace(() => {
    const same = owner === daemon.info || sameDaemonInstance(owner, daemon.info)
    if (id) activate(id)
    else if (row) openSession({ ...row.summary, session: same ? row.session || undefined : undefined })
    else if (live && same) openSession(live)
  })
  const child = !pinned.value && info?.logicalId ? children.value.get(info.logicalId) : undefined
  const session = live?.session || row?.session
  return {
    key, tabId: id, logicalId: info?.logicalId, file: info?.file, session,
    liveIndex: liveOrder.value.get(session || child?.session || ''),
    projectCwd, cwd: info?.cwd || '', project: projectName(projectCwd, browsing.value.projects),
    ...projected(state, child), title, hint, logo, brandTooltip, open, menu: entryMenu(tab, row, title),
    at: activity(info), saved: !!row, availability: availability(info?.availability),
    current: !!tab && tab.id === sessions.activeId, unread: false, host: '',
  }
}))

// ---- Runtime view state ----

function tabCwd(tab: Tab): string {
  return tab.snapshot?.meta?.cwd || tab.cwd || ''
}
watch(entries, (recent, previous) => {
  if (pinned.value) return
  const retained = new Set(previous?.map(entry => entry.row?.summary))
  for (const { tab, row } of recent) {
    if (row) rememberHistoryRow(row.summary, tab ? getTab(tab) : undefined, !retained.has(row.summary))
  }
}, { immediate: true })
// Render each host in first-use order, not focus order. Only local rows
// may consult workspace lookups: different daemons routinely reuse IDs.
const runtimeViews = computed(() => {
  const front = chatId()
  const tabs = views.value
  const labels = new Map<string, string>()
  for (const [id, feed] of activeHosts) {
    if (!(id === front ? tabs.length || missingParents.value.length : feed.list?.rows.length)) continue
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
  const localOrder = pinned.value ? new Map(daemon.live.map((s, i) => [s.session, i])) : liveOrder.value
  const local = tabs.map(tab => {
    const session = tab.session || tab.summary?.session || ''
    const current = tab.id === sessions.activeId
    const child = children.value.get(tab.logicalId || '')
    const status = projected(tabState(tab), child)
    const cwd = tabCwd(tab)
    const projectCwd = tabProjectCwd(tab)
    // A restored tab initially knows only its cwd, which may be a checkout.
    const pendingOwner = tab.phase === 'opening' && !tab.sessionProjectCwd && projectCwd === cwd
    const { logo, brandTooltip } = rowBrand(daemon.info, tabBackend(tab))
    return {
      key: tab.id, current, ...status, unread: tab.unread && !current && !status.state,
      hostId: front, session, logicalId: tab.logicalId, at: tabTime(tab), projectCwd,
      liveIndex: localOrder.get(session || child?.session || ''),
      file: tabFile(tab), cwd, project: pendingOwner ? '' : projectName(projectCwd), title: tabTitle(tab), host: hostName(front),
      lastViewed: false,
      logo, brandTooltip,
      open: () => { cancelChatSwitch(); activate(tab.id) },
    }
  })
  for (const logicalId of missingParents.value) {
    const child = children.value.get(logicalId)!
    const live = liveByLogicalId(logicalId)
    const indexed = live?.hidden ? undefined : parents.get(logicalId)
    const parent = indexed ?? (live?.hidden ? undefined : live)
    const parentTitle = !live?.hidden && pickTitle(live, indexed)?.title
    const status = projected(stateOf(workStatus(live)), child)
    const answer = !parent && status.openWaiting
    const cwd = parent?.cwd || ''
    const projectCwd = parent?.projectCwd || cwd
    local.push({
      key: 'parent:' + logicalId, logicalId, hostId: front, host: hostName(front), session: live?.session || '',
      current: false, lastViewed: false, unread: false, at: activity(parent), file: parent?.file || '',
      cwd, projectCwd, project: projectName(projectCwd), liveIndex: localOrder.get(child.session),
      ...status, ...rowBrand(daemon.info, ownerBackendOf(parent)),
      title: parentTitle || (parent ? summaryTitle(parent) : answer ? t('Subtask waiting', '子任务待应答') : t('Untitled session', '未命名会话')),
      open: answer || (() => { cancelChatSwitch(); openSession({ ...parent, logicalId, session: live?.session }) }),
    })
  }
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
      if (item.delegatedBy) continue
      const online = feed.status === 'online'
      const status = projected(online ? stateOf(item.status) : '', online ? item.child : undefined, () => {
        const target = list.rows.find(row => row.session === item.child?.session)
        if (target) void switchTo(id, target).catch(() => {})
      })
      const answer = !item.session && !item.title && status.openWaiting
      const listed = id === daemons.current ? historyByKey.value.get(keyOf(item)) : undefined
      const parkedTitle = !status.state && listed?.indexName ? knownSummaryTitle(listed) : pickTitle(item, listed)?.title
      const { logo, brandTooltip } = rowBrand(list.info, ownerBackendOf(item.live) || ownerBackendOf({ source: item.source }))
      rows.push({
        key: id + ':' + workKey(item), current: false, ...status, unread: item.unread && !status.state,
        hostId: id, session: item.session, logicalId: item.logicalId, at: item.at || 0, projectCwd: item.projectCwd || item.cwd,
        file: item.file, cwd: item.cwd, project: projectName(item.projectCwd || item.cwd, list.projects), host,
        title: answer ? t('Subtask waiting', '子任务待应答')
          : parkedTitle || (!item.logicalId && oneLine(baseName(item.file))) || t('Untitled session', '未命名会话'),
        logo, brandTooltip,
        open: answer || (() => { void switchTo(id, item).catch(() => {}) }),
        lastViewed: list.viewed === workKey(item), liveIndex: undefined,
      })
    }
  }
  return rows
})

function remoteProject(host: string, dir: string) {
  const roots = host === chatId() ? daemon.projects : activeHosts.get(host)?.list?.projects
  return roots?.find(p => projectDir(p.cwd) === dir)
}
function isRegistered(host: string, dir: string) {
  return host === daemons.current ? registered.value.has(dir) : !!remoteProject(host, dir)
}
const projection = computed(() => projectSessions(runtimeViews.value, recentShown.value, daemons.current,
  groupBy.value === 'project' || expanded.value ? Infinity : recentPreview, isRegistered))

function displayRows(rows: typeof projection.value.idle): SessionRow[] {
  return rows.map(({ active, recent }) => {
    const source = active ?? recent!
    // A parked tab loses its snapshot, but its history row can still identify the backend.
    const brand = !source.logo && recent ? recent : source
    // A parked host must never inherit another daemon's actions.
    const tab = !recent && active?.hostId === daemons.current && !pinned.value ? getTab(active.key) : undefined
    return {
      ...source, key: recent?.key ?? 'active:' + active!.key,
      logo: brand.logo, brandTooltip: brand.brandTooltip,
      project: active?.project || recent?.project || '',
      saved: !!recent?.saved, at: Math.max(source.at || 0, recent?.at || 0),
      hint: active ? active.file || active.logicalId || active.cwd : recent!.hint, availability: recent?.availability,
      menu: recent?.menu ?? (tab ? entryMenu(tab, null, source.title) : []), attached: !!active,
    }
  })
}
const working = computed(() => displayRows(projection.value.working))
const idle = computed(() => displayRows(projection.value.idle))
const projects = computed(() => {
  const host = daemons.current
  const groups = new Map(projection.value.projects.map(group => [group.key, group]))
  type Group = typeof projection.value.projects[number]
  function display(group: Group, project?: Project, page?: HistoryPages) {
    // Expansion follows a project between hosts' roles; actions stay workspace-only.
    const owner = group.host === host ? project : remoteProject(group.host, group.cwd)
    const key = owner ? group.key + '\0' + owner.name : group.key
    const expanded = expandedHistory.value.has(key)
    const { visible, more } = previewRows(group.rows, expanded ? Infinity : recentPreview)
    const rows = displayRows(visible)
    const label = rows[0]?.host
    const name = group.cwd ? oneLine(project?.name) || rows[0]?.project || oneLine(baseName(group.cwd)) : t('No project', '无项目')
    const collapseGroup = () => {
      expandedHistory.value.delete(key)
      if (page) collapse(page)
    }
    return { key, cwd: project?.cwd || group.cwd, project, rows, name: label ? label + ' · ' + name : name,
      page, expanded, more, collapseGroup }
  }
  function take(dir: string): Group {
    const key = host + '\0' + dir
    const group = groups.get(key) ?? { key, host, cwd: dir, rows: [] }
    groups.delete(key)
    return group
  }
  // Projects are identified by name and directory, but sessions record only
  // the directory. Keep every alias's controls and show its history once.
  const seen = new Set<string>()
  const ordered = browsing.value.projects.map(project => {
    const dir = projectDir(project.cwd)
    const page = seen.has(dir) ? undefined : scoped.get(dir)
    seen.add(dir)
    return display(take(dir), project, page)
  })
  // Only the workspace cursor can find unassigned sessions on later pages.
  if (groups.has(host + '\0') || all.next.value || all.error.value) ordered.push(display(take(''), undefined, all))
  for (const group of groups.values()) ordered.push(display(group))
  return ordered
})
const projectsFolded = ref(false)
const hasWaiting = (rows: SessionRow[]) => rows.some(row => row.state === 'waiting')

rememberSidebarShape(() => working.value.length)
const activePlaceholders = computed(() => daemon.loadingLive ? Math.max(0, cachedActiveRows() - working.value.length) : 0)

const firstSection = computed(() => sections.value.find(s => s.id === 'active' || s.id === 'recent')?.id)
const canSettings = computed(() => !!findCommand('setting'))

// Extra meters stay available in the details popover.
const footer = ref<HTMLElement | null>(null)
const footerWidth = useSize(footer, 'clientWidth', 288)
const barMax = computed(() => visibleBars(pluginFooterOf(browsing.value.info)?.meters.length ?? 0, footerWidth.value))
</script>

<template>
  <div class="mg-sidebar flex h-full flex-col" data-testid="sidebar">
    <div class="mx-1 flex h-bar shrink-0 max-md:mx-2 items-center gap-1 max-md:h-14" data-testid="sidebar-top">
      <div class="min-w-0 flex-1" data-testid="daemon-info"><DaemonSwitcher /></div>
      <IconButton
        icon="search" :size="narrow ? 20 : 17" :label="t('Resume a session', '恢复会话')"
        class="grid size-8 place-items-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:size-10"
        data-testid="open-resume" @click="openResume"
      />
    </div>
    <nav class="shrink-0 px-1 pb-4 pt-1 max-md:px-2">
      <button
        class="flex min-h-9 w-full items-center gap-3 rounded-control px-3 text-control hover:bg-hover max-md:min-h-11"
        :class="draftViewed && 'bg-hover'" :aria-current="draftViewed ? 'page' : undefined"
        :data-active="draftViewed" data-testid="new-session" @click="pick(() => inWorkspace(startDraft))"
      >
        <Icon name="plus" :size="20" aria-hidden="true" />
        <span data-testid="new-session-label">{{ t('New session', '新会话') }}</span>
        <span v-if="hasWorkspaceDraft" data-testid="draft-dot"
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
      <template v-if="section === 'active' || section === 'recent'">
        <template v-if="groupBy === 'status' || section === firstSection">
          <SectionHeading
            :id="groupBy === 'project' ? 'projects' : section" class="mg-sidebar-part"
            :label="groupBy === 'project' ? t('Projects', '项目') : section === 'active' ? t('In progress', '进行中') : t('Idle', '空闲')"
            :count="groupBy === 'status' && section === 'active' && folded.active ? working.length : undefined"
            :folded="groupBy === 'project' ? projectsFolded : folded[section]"
            :hide-chevron="groupBy === 'status'"
            @toggle="groupBy === 'project' ? projectsFolded = !projectsFolded : fold(section)"
          >
            <span v-if="(groupBy === 'project' ? projectsFolded : section === 'active' && folded.active) && hasWaiting(working)"
              class="size-2 shrink-0 rounded-full bg-warning" role="img" :aria-label="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark" />
            <IconButton v-if="groupBy === 'project'" icon="folder-plus" :size="17" :label="t('Add project', '添加项目')"
              class="grid size-8 place-items-center rounded-control text-muted opacity-0 hover:bg-hover hover:text-fg group-hover/heading:opacity-100 group-focus-within/heading:opacity-100 pointer-coarse:opacity-100 max-md:size-10 max-md:opacity-100"
              data-testid="projects-add" @click="inWorkspace(() => openProjectForm())" />
            <ProjectPicker v-if="section === firstSection" v-model="groupBy" />
          </SectionHeading>
          <template v-if="groupBy === 'status' && section === 'active'">
            <SessionRows v-if="!folded.active && working.length" :rows="working" :now="now" class="min-h-row overflow-y-auto overscroll-contain"
              data-testid="active" data-scroll-indicator="long" />
            <SidebarRowsSkeleton v-if="!folded.active && activePlaceholders" kind="active" :rows="activePlaceholders" data-testid="active-skeleton" />
          </template>
          <div v-else-if="groupBy === 'project' ? !projectsFolded : !folded.recent" ref="recentLists" data-testid="recent-list" data-scroll-indicator="long"
            class="max-h-max min-h-row flex-1 overflow-y-auto overscroll-contain max-md:min-h-10">
            <template v-if="groupBy === 'status'">
              <SessionRows :rows="idle" :now="now" data-testid="history" />
              <HistoryPager :page="all" :previewing="projection.more" :expanded="expanded"
                @expand="expanded = true" @more="all.more()" @collapse="collapseRecents" />
            </template>
            <template v-else>
              <section v-for="group in projects" :key="group.key" :class="openProjects.has(group.key) && 'pb-2'">
                <ProjectHeading :project="group.project" :name="group.name" :cwd="group.cwd"
                  :folded="!openProjects.has(group.key)" :waiting="hasWaiting(group.rows)" @toggle="setProjectOpen(group.key)" @draft="setProjectOpen(group.key, true)" />
                <template v-if="openProjects.has(group.key)">
                  <SessionRows :rows="group.rows" :now="now" grouped />
                  <HistoryPager v-if="group.page" :page="group.page" :previewing="group.more" :expanded="group.expanded" grouped
                    @expand="expandedHistory.add(group.key)" @more="loadMore(group.page)" @collapse="group.collapseGroup" />
                </template>
              </section>
              <SidebarRowsSkeleton v-if="!projects.length && all.loading.value" kind="recent" data-testid="history-skeleton" />
            </template>
            <p v-if="!all.loading.value && !all.waiting.value && !all.error.value && !idle.length && !working.length && (groupBy === 'status' || !projects.length)"
              class="pl-3 pr-5 py-1.5 text-meta text-dim">{{ t('No sessions found', '暂未找到会话') }}</p>
          </div>
        </template>
      </template>
      <!-- Recent grows into leftover space up to its content height; only then does the divider take the rest. -->
      <div v-else-if="section === 'divider'" class="mt-auto" aria-hidden="true" data-testid="sidebar-spacer" />
      <PluginPanel v-else :section="section" />
      </template>
    </div>

    <footer ref="footer" class="@container mx-1 flex shrink-0 items-center gap-2 py-2 max-md:mx-2 max-md:pb-2" data-testid="sidebar-footer">
      <button
        v-if="canSettings" class="flex h-9 min-w-0 items-center gap-2 rounded-control px-3 text-control hover:bg-hover max-md:h-11"
        data-testid="open-settings" :aria-label="t('Settings', '设置')" @click="runCommand('/setting', null)"
      >
        <Icon name="settings" :size="19" class="shrink-0" />
        <span class="truncate">{{ t('Settings', '设置') }}</span>
      </button>
      <PluginFooter :max="barMax" class="mr-1 ml-auto" />
    </footer>
  </div>
</template>
