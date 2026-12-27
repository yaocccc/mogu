<script setup lang="ts">
import { availability } from './list'
import { useSidebarHistory, type HistoryPages } from './sidebarHistory'
import type { Project } from '@/protocol/types'
import HistoryPager from './HistoryPager.vue'
import { useClock } from '@/ui/timing'
import { computed, ref, watch } from 'vue'
import { usePref } from '@/stores/prefs'
import { activeHosts, activity, workKey, workStatus } from '@/stores/active'
import { cancelChatSwitch, chatId, daemons, inWorkspace, profileById, switchTo } from '@/stores/daemons'
import { backendIdentityOf, backendTooltipOf, daemon, ownerBackendOf, pluginFooterOf, sameDaemonInstance } from '@/stores/daemon'
import { activate, activeTab, discardRecoveredDraft, getTab, hasWorkspaceDraft, isBusy, isDraft, onHome, showHome, startDraft, openSession, recoveredDrafts, sessions, tabLive, tabProjectCwd, tabTime, tabTitle, knownTabTitle, liveTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { browsing, pinned, projectName, workspace } from '@/stores/workspace'
import { closeDrawer, openLayer } from '@/stores/ui'
import { findCommand, runCommand } from '@/ext'
import { narrow, useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import { baseName, oneLine, knownSummaryTitle, trimDir } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { type MenuEntry, ConfirmDialog, Icon, IconButton, resolveBrandMark } from '@/ui'
import DaemonSwitcher from '@/features/daemons/DaemonSwitcher.vue'
import { inboxEntry, onInbox } from '@/features/inbox/navigation'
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
import { RECENT_PREVIEW as recentPreview, mergeRecents, savedLive, stateOf, summaryTitle, threadRows, visibleBars, type HistoryRow, type RowState } from './history'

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
const hiddenIds = computed(() => new Set(daemon.live.filter(s => s.hidden).map(s => s.logicalId || s.session)))
const tabFile = (x: Tab) => x.snapshot?.meta?.file || x.file
const visible = (tab: Tab) => !hiddenIds.value.has(tab.logicalId || tab.session) && !tab.snapshot?.meta?.hidden
  && !deletionPending({ logicalId: tab.logicalId, file: tabFile(tab), session: tab.session })
const now = useClock(30_000)

const rows = computed(() => {
  const live = browsing.value.loaded ? browsing.value.live : null
  // Keep saved, working sessions reachable even when their history page
  // hasn't been loaded. threadRows deduplicates by logical ID or file.
  const active = live ? live
    .filter(s => {
      const page = pageFor(s)
      return (page.next.value || page.waiting.value) && !s.hidden && savedLive(s) && stateOf(s.status)
    })
    .map(s => ({ ...s, name: liveTitle(s) }))
    .filter(s => !pageFor(s).waiting.value || knownSummaryTitle(s)) : []
  return threadRows([...history.value, ...active], live)
})
const fresh = computed(() => browsing.value.live.filter(s => !s.hidden && !savedLive(s) && s.session))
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

const liveOrder = computed(() => new Map(browsing.value.live.map((s, i) => [s.session, i])))
const recentShown = computed(() => entries.value.map(({ key, tab: id, row, live }) => {
  const tab = id ? getTab(id) : undefined
  const state = (tab && tabState(tab)) || row?.state || (tab ? '' : stateOf(live?.status))
  const title = tab && (knownTabTitle(tab) || !row) ? oneLine(tabTitle(tab))
    : row ? summaryTitle(row.summary) : oneLine(liveTitle(live)) || t('New session', '新会话')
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
  const session = live?.session || row?.session
  return {
    key, tabId: id, logicalId: info?.logicalId, file: info?.file, session,
    liveIndex: session ? liveOrder.value.get(session) : undefined,
    projectCwd, cwd: info?.cwd || '', project: projectName(projectCwd, browsing.value.projects),
    state, title, hint, logo, brandTooltip, open, menu: entryMenu(tab, row, title),
    depth: row?.depth ?? 0, at: activity(info), saved: !!row, availability: availability(info?.availability),
    current: !onInbox.value && !!tab && tab.id === sessions.activeId, unread: false, host: '',
  }
}))

// ---- Runtime view state ----

function tabCwd(tab: Tab): string {
  return tab.snapshot?.meta?.cwd || tab.cwd || ''
}
/** Titles survive a background release (which drops the snapshot). */
const titles = new Map<string, string>()
watch([entries, () => sessions.tabs.map(t => t.id).join('\0')], ([recent]) => {
  for (const id of titles.keys()) if (!getTab(id)) titles.delete(id)
  // Keep discovery evidence on the matched tab even when its page unloads.
  for (const { tab: id, row } of recent) {
    const tab = id && getTab(id)
    if (tab && row && (!tab.logicalId || !row.summary.logicalId || tab.logicalId === row.summary.logicalId)) {
      tab.at = activity(row.summary, tab.at)
    }
  }
}, { immediate: true })
const historyTitles = computed(() => new Map(history.value.map((h) => [h.logicalId || h.file, knownSummaryTitle(h)])))
function viewTitle(tab: Tab): string {
  const known = oneLine(knownTabTitle(tab)) || (!pinned.value && historyTitles.value.get(tab.logicalId || tabFile(tab)))
  if (known) titles.set(tab.id, known)
  return known || titles.get(tab.id) || oneLine(tabTitle(tab))
}
// Render each host in first-use order, not focus order. Only local rows
// may consult workspace lookups: different daemons routinely reuse IDs.
const runtimeViews = computed(() => {
  const front = chatId()
  const tabs = views.value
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
  const localOrder = pinned.value ? new Map(daemon.live.map((s, i) => [s.session, i])) : liveOrder.value
  const local = tabs.map(tab => {
    const session = tab.session || tab.summary?.session || ''
    const current = !onInbox.value && tab.id === sessions.activeId
    const state = tabState(tab)
    const cwd = tabCwd(tab)
    const projectCwd = tabProjectCwd(tab)
    const { logo, brandTooltip } = rowBrand(daemon.info, tabBackend(tab))
    return {
      key: tab.id, current, state, unread: tab.unread && !current && !state,
      hostId: front, session, logicalId: tab.logicalId, at: tabTime(tab), projectCwd,
      liveIndex: localOrder.get(session),
      file: tabFile(tab), cwd, project: projectName(projectCwd), title: viewTitle(tab), host: hostName(front),
      lastViewed: false,
      logo, brandTooltip,
      open: () => { cancelChatSwitch(); activate(tab.id) },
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
      const { logo, brandTooltip } = rowBrand(list.info, ownerBackendOf(item.live) || ownerBackendOf({ source: item.source }))
      rows.push({
        key: id + ':' + workKey(item), current: false, state, unread: item.unread && !state,
        hostId: id, session: item.session, logicalId: item.logicalId, at: item.at || 0, projectCwd: item.projectCwd || item.cwd,
        file: item.file, cwd: item.cwd, project: projectName(item.projectCwd || item.cwd, list.projects), host,
        title: (!state && id === daemons.current && historyTitles.value.get(item.logicalId || item.file))
          || oneLine(item.title) || oneLine(baseName(item.file)) || t('Untitled session', '未命名会话'),
        logo, brandTooltip,
        open: () => { void switchTo(id, item).catch(() => {}) },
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

// A parked host must never inherit another daemon's actions.
function displayRow({ active, recent }: typeof projection.value.idle[number]): SessionRow {
  const source = active ?? recent!
  const tab = !recent && active?.hostId === daemons.current && !pinned.value ? getTab(active.key) : undefined
  const projectCwd = trimDir(source.projectCwd)
  const worktree = source.cwd && trimDir(source.cwd) !== projectCwd ? oneLine(source.cwd) : ''
  return {
    ...source, key: recent?.key ?? 'active:' + active!.key,
    prefix: !!source.host || projectCwd !== trimDir(workspace.cwd),
    worktree, depth: recent?.depth ?? 0, saved: !!recent?.saved, at: Math.max(source.at || 0, recent?.at || 0),
    hint: active ? active.file || active.logicalId || active.cwd : recent!.hint, availability: recent?.availability,
    menu: recent?.menu ?? (tab ? entryMenu(tab, null, source.title) : []), attached: !!active,
  }
}
const working = computed(() => projection.value.working.map(displayRow))
const idle = computed(() => projection.value.idle.map(displayRow))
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
    const rows = visible.map(displayRow)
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
        v-for="row in [
          { id: 'new-session', icon: 'plus' as const, title: t('New session', '新会话'), selected: !onInbox && draftViewed, run: startDraft },
          { id: 'open-home', icon: 'home' as const, title: t('Home', '首页'), selected: onHome, run: showHome },
          inboxEntry,
        ]" :key="row.id"
        class="flex min-h-9 w-full items-center gap-3 rounded-control px-3 text-control hover:bg-hover max-md:min-h-11"
        :class="row.selected && ('count' in row ? 'bg-accent-soft font-medium text-accent' : 'bg-hover')" :aria-current="row.selected ? 'page' : undefined"
        :data-active="row.selected" :data-testid="row.id" @click="pick(() => row.id === 'open-inbox' ? row.run() : inWorkspace(row.run))"
      >
        <Icon :name="row.icon" :size="20" aria-hidden="true" />
        <span :data-testid="row.id + '-label'">{{ row.title }}</span>
        <span v-if="'count' in row && row.count" data-testid="inbox-count" :title="row.hint"
          class="min-w-5 rounded-full border border-accent/20 bg-accent-soft px-1.5 text-meta font-medium tabular-nums text-accent">{{ row.count }}</span>
        <span v-if="row.id === 'new-session' && hasWorkspaceDraft" data-testid="draft-dot"
          class="size-1.5 shrink-0 rounded-full bg-accent" :title="t('Unsent draft', '有未发送的草稿')">
          <span class="sr-only">{{ t('Unsent draft', '有未发送的草稿') }}</span>
        </span>
      </button>
    </nav>

    <div class="flex min-h-0 flex-1 flex-col overflow-y-auto px-1 max-md:px-2" data-testid="sidebar-list" data-scroll-indicator="long">
      <ul v-if="!pinned && recoveredDrafts.length" class="shrink-0">
        <li v-for="tab in recoveredDrafts" :key="tab.id" class="flex items-center rounded-control hover:bg-hover"
          :class="!onInbox && tab === activeTab && 'bg-selected'">
          <button class="flex min-h-9 min-w-0 flex-1 items-center gap-2 px-3 text-sm max-md:min-h-11"
            data-testid="recover-draft" :title="oneLine(tab.cwd)" :aria-current="!onInbox && tab === activeTab ? 'page' : undefined"
            @click="pick(() => { cancelChatSwitch(); activate(tab.id) })">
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
            @toggle="groupBy === 'project' ? projectsFolded = !projectsFolded : fold(section)"
          >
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
              <section v-for="group in projects" :key="group.key" class="not-first:mt-2">
                <ProjectHeading :project="group.project" :name="group.name" :cwd="group.cwd"
                  :folded="!openProjects.has(group.key)" @toggle="setProjectOpen(group.key)" @draft="setProjectOpen(group.key, true)" />
                <template v-if="openProjects.has(group.key)">
                  <SessionRows :rows="group.rows" :now="now" grouped />
                  <HistoryPager v-if="group.page" :page="group.page" :previewing="group.more" :expanded="group.expanded" grouped
                    @expand="expandedHistory.add(group.key)" @more="loadMore(group.page)" @collapse="group.collapseGroup" />
                </template>
              </section>
              <SidebarRowsSkeleton v-if="!projects.length && all.loading.value" kind="recent" data-testid="history-skeleton" />
            </template>
            <p v-if="!all.loading.value && !all.error.value && !idle.length && !working.length && (groupBy === 'status' || !projects.length)"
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
