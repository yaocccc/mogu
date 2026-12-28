<script setup lang="ts">
import { computed } from 'vue'
import { activeTab, isDraft, openSession, resubscribe, tabProjectCwd, tabTitle } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { projectName } from '@/stores/workspace'
import { activeHosts } from '@/stores/active'
import { daemon } from '@/stores/daemon'
import { chatId, currentProfile, daemons, profileById, profileLabel } from '@/stores/daemons'
import { toggleSidebar, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { hostPort } from '@/lib/daemonurl'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon, IconButton } from '@/ui'
import HeaderStatus from '@/features/composer/HeaderStatus.vue'
import SessionSummary from '@/features/plugins/SessionSummary.vue'
import HeaderMenu from './HeaderMenu.vue'

/**
 * The session title opens the menu on both layouts. Git status
 * and sync controls are desktop-only.
 */
const tab = activeTab
const title = computed(() => tab.value ? tabTitle(tab.value) : t('Loading…', '加载中…'))
const showSession = computed(() => !narrow.value || !ui.drawerOpen)
const meta = computed(() => tab.value?.snapshot?.meta)
const cwd = computed(() => tab.value?.cwd || meta.value?.cwd || '')
const project = computed(() => tab.value && !isDraft(tab.value) ? projectName(tabProjectCwd(tab.value)) : '')
const state = computed(() => meta.value?.readOnly ? t('Read-only', '只读') : '')

const sidebarShown = computed(() => (narrow.value ? ui.drawerOpen : !ui.sidebarHidden))
const waiting = computed(() => !sidebarShown.value && (daemon.live.some(s => s.delegatedBy && !s.hidden && s.status === 'waiting')
  || [...activeHosts.values()].some(host => host.status === 'online' && host.list?.rows.some(r => r.child?.status === 'waiting'))))
const sidebarLabel = computed(() => sidebarShown.value ? t('Hide the sidebar', '隐藏侧栏')
  : waiting.value ? t('Show the sidebar · Subtask waiting for an answer', '显示侧栏 · 子任务等待应答') : t('Show the sidebar', '显示侧栏'))

/**
 * The connection belongs to the viewed session's daemon. While a session of
 * another daemon is viewed (from Active), that is not the workspace's
 * daemon: name the connected one and mark it, never the workspace's.
 */
const elsewhere = computed(() => !!chatId() && chatId() !== daemons.current)
const daemonName = computed(() => {
  const p = elsewhere.value ? profileById(chatId()) : currentProfile()
  return p ? profileLabel(p) : oneLine(daemon.info?.hostname) || hostPort(connection.url)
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
  const address = hostPort(connection.url)
  const where = daemonName.value + (address && address !== daemonName.value ? ' (' + address + ')' : '') +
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
      :class="[narrow ? 'size-10 text-fg' : 'size-7 text-muted', waiting && 'relative after:absolute after:top-1 after:right-1 after:size-2 after:rounded-full after:bg-warning']"
      :title="sidebarLabel" :aria-label="sidebarLabel"
      :aria-pressed="sidebarShown"
      :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'"
      @click="toggleSidebar"
    />
    <IconButton v-if="showSession && tab?.delegatedBy" icon="back" :label="t('Back to parent session', '返回主会话')"
      data-testid="back-to-parent" class="pointer-events-auto grid size-8 shrink-0 place-items-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:size-10"
      @click="openSession({ logicalId: tab.delegatedBy })" />
    <h1 v-if="showSession" class="pointer-events-auto mr-auto min-w-0 max-md:-ml-1 md:-ml-2" :aria-label="title">
      <HeaderMenu>
        <span class="min-w-0 truncate text-control font-medium" data-testid="tab-title">{{ title }}</span>
        <span
          v-if="project"
          class="max-w-64 shrink-[2] truncate text-meta text-muted max-md:max-w-[40%] max-md:shrink-0"
          :title="cwd"
          data-testid="header-project"
        ><bdi>{{ project }}</bdi></span>
        <span
          v-if="hostTag"
          class="min-w-0 max-w-[40%] shrink-[2] truncate rounded-control bg-line/30 px-1.5 text-caption text-muted"
          :title="hostTitle"
          data-testid="header-host"
        ><bdi>{{ hostTag }}</bdi></span>
        <Icon name="chevron-down" :size="14" class="shrink-0 text-muted" />
      </HeaderMenu>
    </h1>
    <button v-if="!narrow && retry && tab" class="text-meta underline" @click="resubscribe(tab)">{{ t('Retry sync', '重新同步') }}</button>
    <span v-else-if="!narrow && state" class="shrink-0 text-meta text-muted" :title="state" data-testid="tab-state">{{ state }}</span>
    <HeaderStatus v-if="showSession" :tab="tab" />
    <SessionSummary :obscured="!showSession" />
  </header>
</template>
