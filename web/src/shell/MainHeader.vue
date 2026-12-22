<script setup lang="ts">
import { computed } from 'vue'
import { activeTab, resubscribe, tabMeta, tabTitle } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { chatCwd, projectName } from '@/stores/workspace'
import { daemon } from '@/stores/daemon'
import { chatId, currentProfile, daemons, profileById, profileLabel } from '@/stores/daemons'
import { toggleSidebar, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { displayPath } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { Icon, IconButton, Region, Spinner } from '@/ui'
import SessionSummary from '@/features/plugins/SessionSummary.vue'
import HeaderMenu from './HeaderMenu.vue'

/**
 * The session title opens the menu on both layouts. The directory, Git
 * status and sync controls are desktop-only.
 */
const tab = activeTab
const title = computed(() => tab.value ? tabTitle(tab.value) : t('Home', '首页'))
const showSession = computed(() => !narrow.value || !ui.drawerOpen)
const meta = computed(() => tabMeta(tab.value))
const cwd = computed(() => tab.value?.cwd || meta.value?.cwd || (tab.value ? '' : chatCwd()))
const project = computed(() => projectName(cwd.value))
const where = computed(() => displayPath(cwd.value, daemon.info?.home))
const opening = computed(() => tab.value?.phase === 'opening' || !!tab.value?.creatingWorktree)
const state = computed(() => tab.value?.creatingWorktree
  ? t('Creating worktree…', '正在创建 Worktree…')
  : tab.value?.phase === 'opening'
    ? t('Opening…', '正在打开…')
    : meta.value?.readOnly
      ? t('Read-only', '只读')
      : '')
const pendingWorktree = computed(() => tab.value?.worktree?.mode === 'create' ? tab.value.worktree : null)

const sidebarShown = computed(() => (narrow.value ? ui.drawerOpen : !ui.sidebarHidden))
const sidebarLabel = computed(() => sidebarShown.value ? t('Hide the sidebar', '隐藏侧栏') : t('Show the sidebar', '显示侧栏'))

/**
 * The connection belongs to the viewed session's daemon. While a session of
 * another daemon is viewed (from Active), that is not the workspace's
 * daemon: name the connected one and mark it, never the workspace's.
 */
const elsewhere = computed(() => !!chatId() && chatId() !== daemons.current)
const daemonName = computed(() => {
  const p = elsewhere.value ? profileById(chatId()) : currentProfile()
  return p ? profileLabel(p) : daemon.info?.hostname || hostPort(connection.url)
})
/**
 * With the drawer closed on a narrow window nothing else names the host, so
 * a session from another daemon shows its short name; the workspace's own
 * sessions stay unlabeled.
 */
const hostTag = computed(() => narrow.value && elsewhere.value ? daemonName.value : '')
const hostTitle = computed(() => daemonName.value + (workspaceName.value ? t(' · workspace on ', ' · 工作区在 ') + workspaceName.value : ''))
const workspaceName = computed(() => {
  const p = currentProfile()
  return p ? profileLabel(p) : ''
})
/** Describe the viewed connection to assistive technology, never the token. */
const connectionText = computed(() => {
  const where = daemonName.value + (connection.url ? ' (' + hostPort(connection.url) + ')' : '') +
    (elsewhere.value && workspaceName.value ? t(' · workspace on ', ' · 工作区在 ') + workspaceName.value : '')
  switch (connection.state) {
    case 'open':
      return t('Connected to ', '已连接 ') + where + (daemon.info ? ' · mogud ' + daemon.info.version : '')
    case 'connecting':
      return t('Connecting to ', '正在连接 ') + where
    case 'reconnecting':
      return t('Connection lost · reconnecting to ', '连接已断开 · 正在重连 ') + where
    case 'failed':
      return t('Cannot connect to ', '无法连接 ') + where
    default:
      return t('Disconnected', '未连接')
  }
})

const retry = computed(() => tab.value?.phase === 'sync-failed' && connection.state === 'open')
</script>

<template>
  <header
    class="mg-header-glass gap-2 px-3 max-md:pointer-events-none max-md:px-2"
    :aria-description="connectionText"
    :data-state="connection.state"
    data-testid="main-header"
  >
    <IconButton
      :icon="narrow ? 'menu' : 'sidebar'"
      :size="narrow ? 20 : 16" :stroke="narrow ? 2.4 : 1.8"
      class="pointer-events-auto flex shrink-0 items-center justify-center rounded-control hover:text-fg active:text-accent"
      :class="narrow ? 'size-10 text-fg' : ['size-7 text-muted', ui.sidebarSide === 'right' && 'order-last']"
      :title="sidebarLabel" :aria-label="sidebarLabel"
      :aria-pressed="sidebarShown"
      :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'"
      @click="toggleSidebar"
    />
    <h1 v-if="showSession" class="pointer-events-auto mr-auto min-w-0 max-md:-ml-1" :class="ui.sidebarSide === 'left' && 'md:-ml-2'" :aria-label="title">
      <HeaderMenu>
        <span class="min-w-0 truncate text-control font-medium" data-testid="tab-title">{{ title }}</span>
        <span
          v-if="narrow && project"
          class="max-w-[40%] shrink-0 truncate text-meta text-muted"
          :title="cwd"
          data-testid="header-project"
        ><bdi>{{ project }}</bdi></span>
        <span
          v-if="hostTag"
          class="min-w-0 max-w-[40%] shrink-[2] truncate rounded-control bg-line/30 px-1.5 text-caption text-muted"
          :title="hostTitle"
          data-testid="header-host"
        ><bdi>{{ hostTag }}</bdi></span>
        <span
          v-if="!narrow && where"
          class="min-w-0 max-w-[45%] shrink-[2] truncate text-left font-mono text-meta text-dim [direction:rtl]"
          :title="cwd"
          data-testid="header-cwd"
        ><bdi>{{ where }}</bdi></span>
        <span
          v-if="!narrow && pendingWorktree"
          class="shrink-0 rounded-control border border-dashed border-accent/50 bg-accent-soft/40 px-1.5 font-mono text-caption text-accent"
          :title="t('New worktree will be created on first send', '发送首条消息时将自动创建 Worktree')"
          data-testid="header-worktree-pending"
        >+{{ pendingWorktree.branch || 'worktree' }}</span>
        <Icon name="chevron-down" :size="14" class="shrink-0 text-muted" />
      </HeaderMenu>
    </h1>
    <button v-if="!narrow && retry && tab" class="text-meta underline" @click="resubscribe(tab)">{{ t('Retry sync', '重新同步') }}</button>
    <span v-else-if="!narrow && state" class="flex shrink-0 items-center gap-1.5 text-meta text-muted" :title="state" data-testid="tab-state">
      <Spinner v-if="opening" />
      {{ state }}
    </span>
    <Region v-if="showSession" id="header.context" single :tab="tab" />
    <SessionSummary :obscured="!showSession" />
  </header>
</template>
