<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { dashPrefs, welcomeText } from './layout'
import { setVisible } from './state'
import { displayWidgets, tickNow } from './view'
import WidgetCard from './WidgetCard.vue'
import OverviewWidget from './OverviewWidget.vue'
import MeterWidget from './MeterWidget.vue'
import ShortcutsWidget from './ShortcutsWidget.vue'
import PluginCardBody from '../plugins/PluginCardBody.vue'

const welcome = computed(() => welcomeText(dashPrefs.welcome))

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  tickNow()
  setVisible(true)
  timer = setInterval(tickNow, 10_000)
  window.addEventListener('focus', tickNow)
})
onBeforeUnmount(() => {
  setVisible(false)
  clearInterval(timer)
  window.removeEventListener('focus', tickNow)
})
</script>

<template>
  <div class="@container absolute inset-0 overflow-y-auto scroll-pt-(--mg-header-inset) pt-(--mg-header-inset)" data-testid="home">
    <div class="mx-auto w-full max-w-6xl px-4 pb-8 sm:px-6 md:py-10" data-testid="dashboard">
      <h2 v-if="welcome" class="mb-6 text-2xl font-semibold tracking-tight whitespace-pre-line text-fg sm:text-[28px]" data-testid="dashboard-welcome">{{ welcome }}</h2>
      <p v-if="!displayWidgets.length" class="rounded-card border border-dashed border-line px-4 py-6 text-center text-sm text-muted">
        {{ t('All widgets are hidden. Choose widgets in Settings → Dashboard.', '所有组件都已隐藏。请在「设置 → 首页」选择要显示的组件。') }}
      </p>
      <div v-else class="grid grid-cols-1 gap-4 @2xl:grid-cols-2 @5xl:grid-cols-3" data-testid="dashboard-grid">
        <template v-for="w in displayWidgets" :key="w.id">
          <WidgetCard v-if="w.kind === 'card'" :id="w.id" :title="oneLine(w.card.title)" :scope="w.progress">
            <template v-if="w.progress" #icon>
              <span aria-hidden="true" class="w-4 shrink-0 text-center font-mono text-lg leading-none text-accent">☑</span>
            </template>
            <PluginCardBody :card="w.card">
              <p class="whitespace-pre-wrap [overflow-wrap:anywhere]">{{ plainLines(w.card.text) }}</p>
            </PluginCardBody>
          </WidgetCard>
          <MeterWidget v-else-if="w.kind === 'meter'" :card="w.card" />
          <OverviewWidget v-else-if="w.id === 'overview'" class="col-span-full" />
          <ShortcutsWidget v-else />
        </template>
      </div>
    </div>
  </div>
</template>
