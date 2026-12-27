<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { connection, retryNow } from '@/stores/connection'
import { openDaemonPanel } from '@/stores/daemons'
import { activeTab, isEmptyTab, onHome } from '@/stores/sessions'
import { PANE, backInspector, closeLayer, resetPaneWidth, setPaneWidth, ui } from '@/stores/ui'
import { compact, narrow, useSize } from '@/lib/media'
import { t } from '@/lib/i18n'
import Composer from '@/features/composer/Composer.vue'
import EmptyMain from '@/features/dashboard/EmptyMain.vue'
import PendingHint from '@/features/dialogs/PendingHint.vue'
import Inbox from '@/features/inbox/Inbox.vue'
import { onInbox } from '@/features/inbox/navigation'
import InspectorFrame from '@/features/inspector/InspectorFrame.vue'
import ExtensionStrip from '@/features/notices/ExtensionStrip.vue'
import Toasts from '@/features/notices/Toasts.vue'
import EmptySession from '@/features/sidebar/EmptySession.vue'
import Sidebar from '@/features/sidebar/Sidebar.vue'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import WorkingLine from '@/features/transcript/WorkingLine.vue'
import { useDrawerSwipe } from './useDrawerSwipe'
import PaneResizer from './PaneResizer.vue'
import MainHeader from './MainHeader.vue'
import TranscriptSkeleton from './TranscriptSkeleton.vue'


const tab = computed(() => onInbox.value ? null : activeTab.value)
const empty = computed(() => isEmptyTab(tab.value))
// Never cover a usable snapshot (including during reconnect), or an optimistic first turn.
const loading = computed(() => {
  const view = tab.value
  return view && !view.snapshot && !view.pending && !view.echoes?.size &&
    (view.phase === 'opening' || view.phase === 'subscribing')
})
const items = computed(() => tab.value?.snapshot?.items ?? [])
const showInspector = computed(() => ui.inspector.length > 0)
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
  <div class="relative flex h-full overflow-hidden bg-bg text-fg" @touchstart.capture.passive="startSwipe">
    <!-- Sidebar: a column on wide screens, a drawer in narrow windows. -->
    <template v-if="!narrow && !ui.sidebarHidden">
      <aside class="h-full shrink-0 overflow-hidden border-r border-line bg-panel" :style="{ width: ui.sidebarWidth + 'px' }">
        <Sidebar />
      </aside>
      <PaneResizer
        :width="ui.sidebarWidth"
        :min="PANE.sidebar.min"
        :max="PANE.sidebar.max"
        edge="right"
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
        class="absolute inset-y-0 left-0 z-40 w-[80%] max-w-[20rem] overflow-hidden rounded-r-2xl bg-panel transition-[translate,visibility] duration-200"
        :class="drawerVisible ? 'visible translate-x-0 shadow-pop' : 'invisible -translate-x-full'"
        :style="progress !== null ? { translate: `${-(1 - progress) * 100}%`, transition: 'none' } : undefined"
        :aria-hidden="!ui.drawerOpen"
      >
        <Sidebar />
      </aside>
    </template>

    <!-- Main column -->
    <main ref="main" class="relative flex min-w-0 flex-1 flex-col overflow-y-auto">
      <MainHeader v-if="!onInbox" />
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
      <PendingHint v-if="!onInbox" />
      <div class="mg-message-area relative min-h-0 flex-1">
        <Inbox v-if="onInbox" />
        <EmptyMain v-else-if="onHome" />
        <TranscriptSkeleton v-else-if="!tab || loading" />
        <EmptySession v-else-if="empty" :tab="tab" />
        <TranscriptView v-else :items="items" :session="tab?.session ?? ''" :readonly="false" />
      </div>
      <!-- Under the transcript: centred on the same width as the messages. -->
      <div v-if="tab" ref="bottom" class="shrink-0" data-testid="under-transcript">
        <ExtensionStrip :tab="tab" />
        <WorkingLine :tab="tab" />
        <Composer :tab="tab" />
      </div>
    </main>

    <!-- Details pane -->
    <template v-if="showInspector">
      <template v-if="!compact">
        <PaneResizer
          :width="ui.inspectorWidth"
          :min="PANE.inspector.min"
          :max="PANE.inspector.max"
          edge="left"
          :label="t('Details width', '详情面板宽度')"
          data-pane="inspector"
          @resize="(w) => setPaneWidth('inspector', w)"
          @reset="resetPaneWidth('inspector')"
        />
        <aside class="h-full shrink-0 overflow-hidden border-l border-line bg-surface" :style="{ width: ui.inspectorWidth + 'px' }">
          <InspectorFrame />
        </aside>
      </template>
      <aside v-else class="absolute inset-0 z-40 bg-surface">
        <InspectorFrame />
      </aside>
    </template>

    <Toasts />
    <component :is="layer.component" v-for="layer in ui.layers" :key="layer.id" v-bind="layer.props" @close="closeLayer(layer.id)" />
  </div>
</template>
