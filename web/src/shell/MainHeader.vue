<script setup lang="ts">
import { computed } from 'vue'
import { activeTab, isBusy, isDraft, newDraft, resubscribe, tabMeta, tabTitle } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { chatId, currentProfile, daemons, inWorkspace, openDaemonPanel, profileById, profileLabel, statusDot } from '@/stores/daemons'
import { toggleSidebar, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { displayPath } from '@/lib/format'
import { hostPort } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { Icon, IconButton, Spinner } from '@/ui'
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
const workspaceName = computed(() => {
  const p = currentProfile()
  return p ? profileLabel(p) : ''
})
/** What the connection dot means, in words (never the token). */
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
const dotClass = computed(() => statusDot(connection.state, 'bg-dim'))

// Phones reach a new session without opening the drawer: the sidebar's action.
const draftViewed = computed(() => isDraft(tab.value))
const newLabel = computed(() => t('New session', '新会话'))
function startNew() {
  inWorkspace(() => newDraft())
}
// Phone touch targets: 40px; the desktop keeps its compact 28px controls.
const touch = 'max-md:h-10 max-md:w-10'
</script>

<template>
  <header class="flex h-bar shrink-0 items-center gap-2 border-b border-line px-2 max-md:gap-0.5 max-md:px-1 sm:px-3" data-testid="main-header">
    <IconButton
      :icon="narrow ? 'menu' : 'sidebar'"
      class="flex h-7 w-7 shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg"
      :class="[touch, !narrow && ui.sidebarSide === 'right' && 'order-last']"
      :title="sidebarLabel + ' (/sidebar)'" :aria-label="sidebarLabel"
      :aria-pressed="sidebarShown"
      :data-testid="sidebarShown ? 'hide-sidebar' : 'show-sidebar'"
      @click="toggleSidebar"
    />
    <div class="flex min-w-0 flex-1 items-baseline gap-2.5 max-md:pl-1">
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
    <span v-else-if="state" class="flex shrink-0 items-center gap-1.5 text-meta text-muted max-md:px-1" :title="state" data-testid="tab-state">
      <Spinner v-if="spinning" />
      <!-- On phones the spinner alone says "working"; words that do not spin stay. -->
      <span :class="spinning && 'max-sm:sr-only'">{{ state }}</span>
    </span>
    <IconButton
      v-if="narrow"
      icon="plus" :size="18" :label="newLabel"
      class="flex shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg"
      :class="[touch, draftViewed && 'text-accent']"
      :aria-current="draftViewed ? 'page' : undefined"
      data-testid="header-new-session"
      @click="startNew"
    />
    <!-- Phones name the daemon beside its dot: which machine this is matters
         more than on a desk, where the tooltip says it. -->
    <button
      class="flex shrink-0 items-center justify-center rounded-control hover:bg-hover"
      :class="narrow ? 'h-10 max-w-[38vw] gap-1.5 px-2' : 'h-7 w-7'"
      :title="connectionText"
      :aria-label="connectionText"
      :data-elsewhere="elsewhere || undefined"
      data-testid="connection-status"
      @click="openDaemonPanel"
    >
      <span data-testid="connection-dot" :data-state="connection.state" class="h-2 w-2 shrink-0 rounded-full" :class="dotClass" />
      <template v-if="narrow">
        <Icon v-if="elsewhere" name="external" :size="12" class="shrink-0 text-accent" data-testid="connection-elsewhere" />
        <span class="min-w-0 truncate text-meta text-muted" data-testid="connection-name">{{ daemonName }}</span>
      </template>
    </button>
    <HeaderMenu class="max-md:[&>button]:h-10 max-md:[&>button]:w-10" />
  </header>
</template>
