<script setup lang="ts">
import { computed, ref } from 'vue'
import { useSize } from '@/lib/media'
import { language, t } from '@/lib/i18n'
import { activityGrid, addDays, dashboardNumber, heatmapWeeks, parseDay, totalsForWeeks, type ActivityCell } from './calendar'
import { activityWindow, stats } from './view'

const props = defineProps<{ day: string }>()
const box = ref<HTMLElement | null>(null)
const width = useSize(box, 'clientWidth')
const labels = computed(() => language.value === 'zh' ? 22 : 32)
const gap = computed(() => width.value < 400 ? 1.5 : 3)
const loading = computed(() => !activityWindow.value)

// A 36-week window also fits phone screens. Only trim the oldest weeks if
// individual squares would shrink below 4px, and use the matching totals.
const grid = computed(() => {
  const capacity = width.value ? heatmapWeeks(width.value - labels.value, 4, gap.value) : undefined
  if (activityWindow.value) return activityGrid(activityWindow.value, capacity)
  const weekday = (new Date(parseDay(props.day)).getUTCDay() + 6) % 7
  const todayIndex = 35 * 7 + weekday
  return activityGrid({ start: addDays(props.day, -todayIndex), todayIndex, counts: [], asOf: 0, zone: '' }, capacity)
})
const weeks = computed(() => grid.value.length)
const totals = computed(() => stats.value && totalsForWeeks(stats.value, weeks.value))
const weekdayLabels = computed(() => [t('Mon', '一'), '', t('Wed', '三'), '', t('Fri', '五'), '', t('Sun', '日')])
const levelClass = ['bg-fg/6', 'bg-activity/25', 'bg-activity/45', 'bg-activity/70', 'bg-activity']

/** Anchor each month at its first Monday. On phones, keep the most recent
 * label and omit earlier labels that would overlap it. */
const months = computed(() => {
  const format = new Intl.DateTimeFormat(language.value === 'zh' ? 'zh-CN' : 'en-US', { month: 'short', timeZone: 'UTC' })
  const out: { left: number; label: string }[] = []
  const space = width.value - labels.value
  if (space < 26) return out
  let right = space
  for (let col = weeks.value - 1; col >= 0; col--) {
    const day = grid.value[col][0].day
    if (Number(day.slice(8)) > 7) continue
    const left = Math.min(space - 26, col * (space + gap.value) / weeks.value)
    if (right - left < 26) continue
    out.push({ left, label: format.format(parseDay(day)) })
    right = left - 15
  }
  return out
})

const hover = ref<{ cell: ActivityCell; x: number; y: number } | null>(null)
function enter(event: MouseEvent, cell: ActivityCell) {
  if (cell.future || loading.value) return
  const el = event.currentTarget as HTMLElement
  const rect = el.getBoundingClientRect()
  const parent = box.value!.getBoundingClientRect()
  hover.value = { cell, x: rect.left + rect.width / 2 - parent.left, y: rect.top - parent.top }
}
function turns(n: number): string {
  return language.value === 'zh' ? `${n} 轮` : n === 1 ? '1 turn' : `${dashboardNumber(n)} turns`
}
</script>

<template>
  <div ref="box" class="relative grid min-w-0 grid-cols-[minmax(0,1fr)_auto] content-between items-center gap-y-4" @mouseleave="hover = null">
    <div class="col-span-full flex flex-wrap items-baseline gap-x-4 gap-y-1 @3xl:col-span-1">
      <h4 class="font-semibold whitespace-nowrap text-activity">
        {{ language === 'zh' ? `近 ${weeks} 周` : `Last ${weeks} weeks` }}
      </h4>
      <p v-if="totals" class="text-muted">
        <strong class="font-semibold text-fg">{{ dashboardNumber(totals.sessions) }}</strong> {{ t(totals.sessions === 1 ? 'session' : 'sessions', '个会话') }}
        <span class="mx-1 text-dim">· </span>
        <strong class="font-semibold text-fg">{{ dashboardNumber(totals.projects) }}</strong> {{ t(totals.projects === 1 ? 'active project' : 'active projects', '个活跃项目') }}
      </p>
    </div>
    <div class="col-span-full col-start-1 self-end text-[11px] text-muted @lg:text-xs @3xl:row-start-2">
      <div class="relative mb-2 h-4" :style="{ marginLeft: labels + 'px' }" aria-hidden="true">
        <span v-for="month in months" :key="month.left" class="absolute top-0 whitespace-nowrap" :style="{ left: month.left + 'px' }">{{ month.label }}</span>
      </div>
      <div class="relative" data-testid="heatmap" :aria-busy="loading" :style="{ paddingLeft: labels + 'px' }">
        <div class="absolute inset-y-0 left-0 grid grid-rows-7 leading-none" :style="{ gap: gap + 'px' }" aria-hidden="true">
          <span v-for="(label, i) in weekdayLabels" :key="i" class="flex min-h-0 items-center">{{ label }}</span>
        </div>
        <div class="grid min-w-0" :class="loading && 'animate-pulse-soft'" :style="{ gridTemplateColumns: `repeat(${weeks}, minmax(0, 1fr))`, gap: gap + 'px' }">
          <div v-for="week in grid" :key="week[0].index" class="grid" :style="{ gap: gap + 'px' }">
            <div
              v-for="cell in week"
              :key="cell.index"
              class="aspect-square w-full rounded-[20%]"
              :class="cell.future ? 'bg-transparent' : loading ? 'bg-line' : levelClass[cell.level]"
              :data-day="cell.future || loading ? undefined : cell.day"
              :data-count="cell.future || loading ? undefined : cell.count"
              :aria-label="cell.future || loading ? undefined : cell.day + ' · ' + turns(cell.count)"
              @mouseenter="enter($event, cell)" @mouseleave="hover = null"
            />
          </div>
        </div>
      </div>
    </div>
    <div class="col-span-full flex items-center justify-end gap-1 text-xs text-muted @3xl:col-start-2 @3xl:row-start-1" aria-hidden="true">
      <span class="mr-1">{{ t('Less', '少') }}</span>
      <span v-for="level in levelClass" :key="level" class="size-3 rounded-[3px]" :class="level" />
      <span class="ml-1">{{ t('More', '多') }}</span>
    </div>
    <div
      v-if="hover"
      role="tooltip"
      data-testid="heatmap-tooltip"
      class="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-md bg-fg px-2 py-1 text-[11px] whitespace-nowrap text-bg shadow-pop"
      :style="{ left: `clamp(76px, ${hover.x}px, 100% - 76px)`, top: hover.y + 'px' }"
    >
      <span class="font-medium">{{ hover.cell.day }}</span> · {{ turns(hover.cell.count) }}
    </div>
  </div>
</template>
