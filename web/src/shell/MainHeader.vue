<script setup lang="ts">
import { computed } from 'vue'
import { activeTab, isBusy, tabMeta, tabTitle } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { setSidebarHidden, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'

const tab = activeTab
const title = computed(() => (tab.value ? tabTitle(tab.value) : ''))
const meta = computed(() => tabMeta(tab.value))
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
</script>

<template>
  <header class="flex h-12 shrink-0 items-center gap-2 border-b border-line px-3 sm:px-4">
    <button
      v-if="narrow || ui.sidebarHidden"
      class="-ml-1 rounded-md p-1.5 text-muted hover:bg-hover hover:text-fg"
      :class="!narrow && ui.sidebarSide === 'right' && 'order-last -mr-1 ml-0'"
      :title="t('Show the sidebar', '显示侧栏')"
      :aria-label="t('Show the sidebar', '显示侧栏')"
      data-testid="show-sidebar"
      @click="narrow ? (ui.drawerOpen = true) : setSidebarHidden(false)"
    >
      <Icon name="menu" :size="18" />
    </button>
    <h1 class="min-w-0 flex-1 truncate text-[15px] font-medium" data-testid="tab-title">{{ title }}</h1>
    <span v-if="state" class="flex items-center gap-1.5 text-xs text-muted" data-testid="tab-state">
      <Spinner v-if="tab?.phase === 'opening' || tab?.phase === 'subscribing' || isBusy(tab)" />
      {{ state }}
    </span>
    <span
      data-testid="connection-dot"
      :data-state="connection.state"
      class="h-2 w-2 shrink-0 rounded-full"
      :class="connection.state === 'open' ? 'bg-success' : connection.state === 'reconnecting' ? 'bg-warning animate-pulse-soft' : 'bg-dim'"
      :title="(daemon.info ? daemon.info.hostname + ' · ' : '') + connection.state"
    />
  </header>
</template>
