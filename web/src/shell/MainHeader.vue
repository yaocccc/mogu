<script setup lang="ts">
import { computed } from 'vue'
import { activeTab, isBusy, resubscribe, tabMeta, tabTitle } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { currentProfile, openDaemonPanel, profileLabel } from '@/stores/daemons'
import { setSidebarHidden, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { displayPath } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import HeaderMenu from './HeaderMenu.vue'

/**
 * The top bar: the sidebar toggle, the viewed session's title and working
 * directory on the left; its run state, the daemon connection and the ⋯
 * session menu on the right. Same height as the sidebar's project head.
 */
const tab = activeTab
const title = computed(() => (tab.value ? tabTitle(tab.value) : ''))
const meta = computed(() => tabMeta(tab.value))
const cwd = computed(() => tab.value?.cwd || meta.value?.cwd || '')
const where = computed(() => displayPath(cwd.value, daemon.info?.home))
const state = computed(() => {
  const tb = tab.value
  if (!tb) return ''
  if (tb.phase === 'opening') return t('Opening…', '正在打开…')
  if (tb.phase === 'subscribing') return t('Syncing…', '正在同步…')
  if (meta.value?.readOnly) return t('Read-only', '只读')
  if (meta.value?.phase === 'cold') return ''
  if (isBusy(tb)) return t('Working', '运行中')
  return ''
})
const spinning = computed(() => tab.value?.phase === 'opening' || tab.value?.phase === 'subscribing' || isBusy(tab.value))

const sidebarShown = computed(() => (narrow.value ? ui.drawerOpen : !ui.sidebarHidden))
function toggleSidebar() {
  if (narrow.value) ui.drawerOpen = !ui.drawerOpen
  else setSidebarHidden(!ui.sidebarHidden)
}

/** What the connection dot means, in words (never the token). */
const daemonName = computed(() => {
  const p = currentProfile()
  return p ? profileLabel(p) : daemon.info?.hostname || hostPort(connection.url)
})
const connectionText = computed(() => {
  const where = daemonName.value + (connection.url ? ' (' + hostPort(connection.url) + ')' : '')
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
const dotClass = computed(() =>
  connection.state === 'open'
    ? 'bg-success'
    : connection.state === 'reconnecting' || connection.state === 'connecting'
      ? 'bg-warning animate-pulse-soft'
      : connection.state === 'failed'
        ? 'bg-danger'
        : 'bg-dim',
)
</script>

<template>
  <header class="flex h-bar shrink-0 items-center gap-2 border-b border-line px-2 sm:px-3" data-testid="main-header">
    <button
      class="flex h-7 w-7 shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg"
      :class="!narrow && ui.sidebarSide === 'right' && 'order-last'"
      :title="(sidebarShown ? t('Hide the sidebar', '隐藏侧栏') : t('Show the sidebar', '显示侧栏')) + ' (/sidebar)'"
      :aria-label="sidebarShown ? t('Hide the sidebar', '隐藏侧栏') : t('Show the sidebar', '显示侧栏')"
      :aria-pressed="sidebarShown"
      :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'"
      @click="toggleSidebar"
    >
      <Icon :name="narrow ? 'menu' : 'sidebar'" :size="16" />
    </button>
    <div class="flex min-w-0 flex-1 items-baseline gap-2.5">
      <h1 class="min-w-0 shrink truncate text-control font-medium" data-testid="tab-title">{{ title }}</h1>
      <!-- The directory loses its start first, keeping its own folder visible. -->
      <span
        v-if="where"
        class="hidden min-w-0 max-w-[45%] shrink-[2] truncate text-left font-mono text-meta text-dim [direction:rtl] sm:block"
        :title="cwd"
        data-testid="header-cwd"
        ><bdi>{{ where }}</bdi></span
      >
    </div>
    <button v-if="tab?.phase === 'sync-failed' && connection.state === 'open'" class="text-meta underline" @click="resubscribe(tab)">{{ t('Retry sync', '重新同步') }}</button>
    <span v-else-if="state" class="flex shrink-0 items-center gap-1.5 text-meta text-muted" data-testid="tab-state">
      <Spinner v-if="spinning" />
      {{ state }}
    </span>
    <button
      class="flex h-7 w-7 shrink-0 items-center justify-center rounded-control hover:bg-hover"
      :title="connectionText"
      :aria-label="connectionText"
      data-testid="connection-status"
      @click="openDaemonPanel"
    >
      <span data-testid="connection-dot" :data-state="connection.state" class="h-2 w-2 rounded-full" :class="dotClass" />
    </button>
    <HeaderMenu />
  </header>
</template>
