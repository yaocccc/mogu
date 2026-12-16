<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, watch } from 'vue'
import { connection } from '@/stores/connection'
import { chatCwd } from '@/stores/workspace'
import type { Tab } from '@/stores/sessions'
import { oneLine, plainLines } from '@/lib/format'
import { language, t } from '@/lib/i18n'
import { Spinner } from '@/ui'
import { dashPrefs, enabled, welcomeText } from './layout'
import { parseDay, windowToday, zonedDay, formatDay } from './calendar'
import { refreshGit, setVisible } from './state'
import { activityWindow, displayWidgets, now, stats, tickNow } from './view'
import WidgetCard from './WidgetCard.vue'
import ActivityWidget from './ActivityWidget.vue'
import StatsWidget from './StatsWidget.vue'
import WorktreeWidget from './WorktreeWidget.vue'
import MeterWidget from './MeterWidget.vue'
import ShortcutsWidget from './ShortcutsWidget.vue'
import PluginCardBody from '../plugins/PluginCardBody.vue'

/**
 * The home view of an empty tab (a draft, or a session without messages):
 * the dashboard. It disappears as soon as the conversation has content.
 */
const props = defineProps<{ tab: Tab | null }>()

const loading = computed(() => props.tab?.phase === 'opening' || props.tab?.phase === 'subscribing')
const showing = computed(() => !loading.value)
const cwd = computed(() => props.tab?.cwd || chatCwd())
const welcome = computed(() => welcomeText(dashPrefs.welcome))

/** The heading date: the daemon's calendar day. */
const today = computed(() => {
  const w = activityWindow.value
  if (w && stats.value) return windowToday(w)
  const zoned = zonedDay(now.value, w?.zone)
  if (zoned) return zoned
  const d = new Date(now.value)
  return formatDay(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()))
})
const dateText = computed(() => {
  const ms = parseDay(today.value)
  if (Number.isNaN(ms)) return ''
  const d = new Date(ms)
  if (language.value === 'zh') return `${d.getUTCMonth() + 1}月${d.getUTCDate()}日 星期${'日一二三四五六'[d.getUTCDay()]}`
  return new Intl.DateTimeFormat('en-US', { weekday: 'long', month: 'long', day: 'numeric', timeZone: 'UTC' }).format(d)
})

// Subscription: counted only while the dashboard itself is on screen.
let counted = false
function sync(on: boolean) {
  if (on === counted) return
  counted = on
  setVisible(on)
}
function git(force: boolean) {
  if (showing.value && enabled('worktree') && cwd.value) refreshGit(cwd.value, force)
}
let timer: ReturnType<typeof setInterval> | undefined
function onFocus() {
  tickNow()
  git(false)
}
onMounted(() => {
  tickNow()
  sync(showing.value)
  git(true)
  timer = setInterval(() => {
    tickNow()
    if (document.visibilityState !== 'hidden') git(false)
  }, 10_000)
  window.addEventListener('focus', onFocus)
})
onBeforeUnmount(() => {
  sync(false)
  clearInterval(timer)
  window.removeEventListener('focus', onFocus)
})
watch(showing, (on) => {
  sync(on)
  git(true)
})
watch([cwd, () => connection.generation, () => enabled('worktree')], () => git(true))
</script>

<template>
  <div class="@container absolute inset-0 overflow-y-auto scroll-pt-(--mg-header-inset) pt-(--mg-header-inset)" data-testid="home">
    <div v-if="loading" class="flex h-full items-center justify-center gap-2 text-sm text-muted">
      <Spinner /> {{ t('Loading the session…', '正在加载会话…') }}
    </div>
    <div v-else class="mx-auto w-full max-w-6xl px-4 pb-8 sm:px-6 md:py-10" data-testid="dashboard">
      <header class="mb-6">
        <div class="min-w-0">
          <h2 v-if="welcome" class="text-2xl font-semibold tracking-tight whitespace-pre-line text-fg sm:text-[28px]" data-testid="dashboard-welcome">{{ welcome }}</h2>
          <p v-if="dateText" class="mt-1 text-sm text-muted" data-testid="dashboard-date">{{ dateText }}</p>
        </div>
      </header>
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
          <ActivityWidget v-else-if="w.id === 'activity'" class="@2xl:col-span-2" />
          <WorktreeWidget v-else-if="w.id === 'worktree'" :cwd="cwd" />
          <ShortcutsWidget v-else-if="w.id === 'keyboard-shortcuts'" />
          <StatsWidget v-else :id="w.id" />
        </template>
      </div>
    </div>
  </div>
</template>
