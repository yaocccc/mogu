<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ACTIVITY_DAYS, ACTIVITY_WEEKS } from '@/protocol/types'
import type { ActivityWindow } from '@/protocol/types'
import { language, t } from '@/lib/i18n'
import { activityGrid, addDays, dashboardNumber, formatDay, heatmapWeeks, parseDay, totalsForWeeks } from './calendar'
import type { ActivityCell } from './calendar'
import { activityWindow, cached, failed, missingText, now, staleDay, stats, waiting } from './view'
import WidgetCard from './WidgetCard.vue'

const MIN_CELL = 10
const MAX_CELL = 16
const GAP = 3
const LABELS = 28 // weekday label column

const box = ref<HTMLElement | null>(null)
const width = ref(0)
let observer: ResizeObserver | undefined
onMounted(() => {
  const el = box.value
  if (!el) return
  width.value = el.clientWidth
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(() => (width.value = el.clientWidth))
    observer.observe(el)
  }
})
onBeforeUnmount(() => observer?.disconnect())

/** A skeleton window ending today (browser calendar) while history loads. */
function skeleton(ms: number): ActivityWindow {
  const d = new Date(ms)
  const today = formatDay(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()))
  const weekday = (new Date(parseDay(today)).getUTCDay() + 6) % 7
  const todayIndex = (ACTIVITY_WEEKS - 1) * 7 + weekday
  return { start: addDays(today, -todayIndex), todayIndex, counts: new Array(ACTIVITY_DAYS).fill(0), asOf: 0, zone: '' }
}

const loading = computed(() => !activityWindow.value && waiting.value)
const shown = computed(() => activityWindow.value ?? (loading.value ? skeleton(now.value) : null))
/** Cells grow to fill wide cards (up to MAX_CELL); narrow cards show fewer weeks. */
const cellSize = computed(() => {
  const room = width.value - LABELS
  if (!width.value || room < ACTIVITY_WEEKS * (MIN_CELL + GAP) - GAP) return MIN_CELL
  return Math.min(MAX_CELL, Math.floor((room + GAP) / ACTIVITY_WEEKS) - GAP)
})
const CELL = cellSize
const weeks = computed(() => (width.value ? heatmapWeeks(width.value - LABELS, cellSize.value, GAP) : ACTIVITY_WEEKS))
const grid = computed(() => (shown.value ? activityGrid(shown.value, weeks.value) : []))

const monthFormat = computed(() => new Intl.DateTimeFormat(language.value === 'zh' ? 'zh-CN' : 'en-US', { month: 'short', timeZone: 'UTC' }))
/** Month names above the first week of each month (skipping crowded ones). */
const months = computed(() => {
  const out: { col: number; label: string }[] = []
  let last = ''
  let lastCol = -9
  grid.value.forEach((week, col) => {
    const day = week[0].day
    const month = day.slice(0, 7)
    if (month !== last) {
      if (col - lastCol >= 3 && (col > 0 || Number(day.slice(8)) <= 7)) {
        out.push({ col, label: monthFormat.value.format(new Date(parseDay(day))) })
        lastCol = col
      }
      last = month
    }
  })
  return out
})

const weekdayLabels = computed(() => [t('Mon', '一'), '', t('Wed', '三'), '', t('Fri', '五'), '', ''])

const levelClass = ['bg-hover', 'bg-accent/25', 'bg-accent/45', 'bg-accent/70', 'bg-accent']

const hover = ref<{ cell: ActivityCell; x: number; y: number } | null>(null)
function enter(cell: ActivityCell, col: number, row: number) {
  if (cell.future || loading.value) return
  hover.value = { cell, x: LABELS + col * (CELL.value + GAP) + CELL.value / 2, y: 18 + row * (CELL.value + GAP) }
}
function turns(n: number): string {
  return language.value === 'zh' ? `${n} 轮` : n === 1 ? '1 turn' : `${dashboardNumber(n)} turns`
}

const totals = computed(() => (stats.value ? totalsForWeeks(stats.value, weeks.value) : null))
function count(n: number, en: string, enPlural: string, zh: string): string {
  return language.value === 'zh' ? `${dashboardNumber(n)} ${zh}` : `${dashboardNumber(n)} ${n === 1 ? en : enPlural}`
}
const footer = computed(() => {
  if (totals.value) return count(totals.value.sessions, 'session', 'sessions', '个会话') + ' · ' + count(totals.value.projects, 'active project', 'active projects', '个活跃项目')
  if (loading.value || (waiting.value && !stats.value)) return t('Loading history…', '正在加载历史…')
  if (staleDay.value) return missingText()
  if (failed.value && activityWindow.value) return t('Refreshing history failed; showing the last scan', '刷新历史失败，显示上次扫描的结果')
  return ''
})
const scope = computed(() => (language.value === 'zh' ? `${weeks.value} 周` : `${weeks.value} weeks`))
</script>

<template>
  <WidgetCard icon="calendar" :title="t('Activity', '活动')" :scope="scope" testid="widget-activity">
    <div ref="box" class="relative min-w-0" @mouseleave="hover = null">
      <p v-if="!shown" class="text-muted">{{ missingText() }}</p>
      <template v-else>
        <div class="relative h-[14px] text-[10px] text-dim" :style="{ marginLeft: LABELS + 'px' }" aria-hidden="true">
          <span v-for="m in months" :key="m.col" class="absolute top-0 whitespace-nowrap" :style="{ left: m.col * (CELL + GAP) + 'px' }">{{ m.label }}</span>
        </div>
        <div class="mt-1 flex" data-testid="heatmap" :aria-busy="loading">
          <div class="flex shrink-0 flex-col text-[10px] leading-none text-dim" :style="{ width: LABELS + 'px', gap: GAP + 'px' }" aria-hidden="true">
            <span v-for="(l, i) in weekdayLabels" :key="i" class="flex items-center" :style="{ height: CELL + 'px' }">{{ l }}</span>
          </div>
          <div class="flex" :style="{ gap: GAP + 'px' }" :class="loading && 'animate-pulse-soft'">
            <div v-for="(week, col) in grid" :key="week[0].index" class="flex flex-col" :style="{ gap: GAP + 'px' }">
              <div
                v-for="(cell, row) in week"
                :key="cell.index"
                class="rounded-[3px]"
                :class="cell.future ? 'bg-transparent' : loading ? 'bg-line' : levelClass[cell.level]"
                :style="{ width: CELL + 'px', height: CELL + 'px' }"
                :data-day="cell.future || loading ? undefined : cell.day"
                :data-count="cell.future || loading ? undefined : cell.count"
                :aria-label="cell.future || loading ? undefined : cell.day + ' · ' + turns(cell.count)"
                @mouseenter="enter(cell, col, row)"
              />
            </div>
          </div>
        </div>
        <div
          v-if="hover"
          role="tooltip"
          data-testid="heatmap-tooltip"
          class="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-md bg-fg px-2 py-1 text-[11px] whitespace-nowrap text-bg shadow-pop"
          :style="{ left: hover.x + 'px', top: hover.y + 'px' }"
        >
          <span class="font-medium">{{ hover.cell.day }}</span> · {{ turns(hover.cell.count) }}
        </div>
        <p v-if="footer" class="mt-3 text-[12px] text-muted">
          {{ footer }}<span v-if="cached" class="text-dim"> · {{ t('cached', '缓存') }}</span>
        </p>
      </template>
    </div>
  </WidgetCard>
</template>
