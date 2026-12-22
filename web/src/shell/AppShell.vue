<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { connection, retryNow } from '@/stores/connection'
import { openDaemonPanel } from '@/stores/daemons'
import { useWorktreeDiscovery } from '@/stores/worktrees'
import { activeTab, isEmptyTab, onHome } from '@/stores/sessions'
import { PANE, backInspector, closeLayer, resetPaneWidth, setPaneWidth, ui } from '@/stores/ui'
import { compact, narrow, useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import { Region } from '@/ui'
import { useDrawerSwipe } from './useDrawerSwipe'
import PaneResizer from './PaneResizer.vue'
import MainHeader from './MainHeader.vue'
import TranscriptSkeleton from './TranscriptSkeleton.vue'

useWorktreeDiscovery()

const tab = activeTab
const empty = computed(() => isEmptyTab(tab.value))
// Never cover a usable snapshot (including during reconnect), or an optimistic first turn.
const loading = computed(() => {
  const view = tab.value
  return view && !view.snapshot && !view.pending && !view.firstEcho &&
    (view.phase === 'opening' || view.phase === 'subscribing')
})
const items = computed(() => tab.value?.snapshot?.items ?? [])
const showInspector = computed(() => ui.inspector.length > 0)
const sidebarRight = computed(() => ui.sidebarSide === 'right')
const drawer = ref<HTMLElement | null>(null)
const { progress, start: startSwipe } = useDrawerSwipe(drawer)
const drawerVisible = computed(() => ui.drawerOpen || progress.value !== null)

// A landscape keyboard can leave less room than the header and composer
// alone. Keep the focused composer in reach without moving the transcript.
const main = ref<HTMLElement | null>(null)
const bottom = ref<HTMLElement | null>(null)
watch([useSize(main, 'clientHeight'), useSize(bottom, 'clientHeight')], () => {
  const el = main.value
  if (el && bottom.value?.contains(document.activeElement) && el.scrollHeight > el.clientHeight) {
    el.scrollTop = el.scrollHeight
  }
})

watch(narrow, drawer => {
  if (!drawer) ui.drawerOpen = false
})

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.defaultPrevented) return
  if (ui.layers.length) {
    closeLayer()
    e.preventDefault()
  } else if (narrow.value && ui.drawerOpen) {
    ui.drawerOpen = false
    e.preventDefault()
  } else if (ui.inspector.length) {
    backInspector()
    e.preventDefault()
  }
}
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
</script>

<template>
  <div class="relative flex h-full overflow-hidden bg-bg text-fg" :class="sidebarRight && 'flex-row-reverse'" @touchstart.capture.passive="startSwipe">
    <!-- Sidebar: a column on wide screens, a drawer in narrow windows. -->
    <template v-if="!narrow && !ui.sidebarHidden">
      <aside class="h-full shrink-0 overflow-hidden border-line bg-panel" :class="sidebarRight ? 'border-l' : 'border-r'" :style="{ width: ui.sidebarWidth + 'px' }">
        <Region id="sidebar" single />
      </aside>
      <PaneResizer
        :width="ui.sidebarWidth"
        :min="PANE.sidebar.min"
        :max="PANE.sidebar.max"
        :edge="sidebarRight ? 'left' : 'right'"
        :label="t('Sidebar width', '侧栏宽度')"
        data-pane="sidebar"
        @resize="(w) => setPaneWidth('sidebar', w)"
        @reset="resetPaneWidth('sidebar')"
      />
    </template>
    <template v-else-if="narrow">
      <div
        class="absolute inset-0 z-30 bg-black/40 backdrop-blur-[3px] transition-[opacity,visibility] duration-200"
        :class="[!drawerVisible && 'invisible opacity-0', !ui.drawerOpen && 'pointer-events-none']"
        :style="progress !== null ? { opacity: progress, transition: 'none' } : undefined"
        @click="ui.drawerOpen = false"
      />
      <aside
        ref="drawer"
        class="absolute inset-y-0 z-40 w-[80%] max-w-[20rem] overflow-hidden bg-panel transition-[translate,visibility] duration-200"
        :class="[
          sidebarRight ? 'right-0 rounded-l-2xl' : 'left-0 rounded-r-2xl',
          drawerVisible ? 'visible translate-x-0 shadow-pop' : sidebarRight ? 'invisible translate-x-full' : 'invisible -translate-x-full',
        ]"
        :style="progress !== null ? { translate: `${(sidebarRight ? 1 : -1) * (1 - progress) * 100}%`, transition: 'none' } : undefined"
        :aria-hidden="!ui.drawerOpen"
      >
        <Region id="sidebar" single />
      </aside>
    </template>

    <!-- Main column -->
    <main ref="main" class="relative flex min-w-0 flex-1 flex-col overflow-y-auto">
      <MainHeader />
      <div
        v-if="connection.state === 'reconnecting'"
        data-testid="reconnecting"
        class="flex items-center justify-center gap-2 border-b border-line bg-warning-soft px-3 py-1.5 text-xs text-warning"
        role="status"
      >
        {{ t('Connection lost · reconnecting…', '连接已断开 · 正在重连…') }}
        <button class="underline" @click="retryNow">{{ t('Retry now', '立即重试') }}</button>
        <button class="underline" data-testid="reconnecting-switch" @click="openDaemonPanel">{{ t('Switch daemon', '切换 daemon') }}</button>
      </div>
      <Region id="main.header" />
      <div class="mg-message-area relative min-h-0 flex-1">
        <Region v-if="onHome" id="main.home" single />
        <TranscriptSkeleton v-else-if="!tab || loading" />
        <Region v-else-if="empty" id="main.empty" single :tab="tab" />
        <Region v-else id="transcript" single :items="items" :session="tab?.session ?? ''" :readonly="false" />
      </div>
      <!-- Under the transcript: centred on the same width as the messages. -->
      <div v-if="tab" ref="bottom" class="shrink-0" data-testid="under-transcript">
        <Region id="composer.above" :tab="tab" />
        <Region id="composer" single :tab="tab" />
      </div>
    </main>

    <!-- Details pane -->
    <template v-if="showInspector">
      <template v-if="!compact">
        <PaneResizer
          :width="ui.inspectorWidth"
          :min="PANE.inspector.min"
          :max="PANE.inspector.max"
          :edge="sidebarRight ? 'right' : 'left'"
          :label="t('Details width', '详情面板宽度')"
          data-pane="inspector"
          @resize="(w) => setPaneWidth('inspector', w)"
          @reset="resetPaneWidth('inspector')"
        />
        <aside class="h-full shrink-0 overflow-hidden border-line bg-surface" :class="sidebarRight ? 'border-r' : 'border-l'" :style="{ width: ui.inspectorWidth + 'px' }">
          <Region id="inspector" single />
        </aside>
      </template>
      <aside v-else class="absolute inset-0 z-40 bg-surface">
        <Region id="inspector" single />
      </aside>
    </template>

    <Region id="overlay" />
    <Region id="toasts" single />
    <component :is="layer.component" v-for="layer in ui.layers" :key="layer.id" v-bind="layer.props" @close="closeLayer(layer.id)" />
  </div>
</template>
