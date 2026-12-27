<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import { finite } from '@/lib/values'
import { Icon } from '@/ui'
import {
  dashboardNumber, formatDay, parseDay, windowToday, zonedDay,
  TOKEN_CACHE_READ, TOKEN_INPUT, TOKEN_OUTPUT, tokenValue,
} from './calendar'
import { widgetName } from './layout'
import { activityWindow, cached, missingText, now, stats, waiting } from './view'
import ActivityHeatmap from './ActivityHeatmap.vue'

/** Use the daemon's calendar day even across a timezone boundary. */
const day = computed(() => {
  const w = activityWindow.value
  if (w && stats.value) return windowToday(w)
  const zoned = zonedDay(now.value, w?.zone)
  if (zoned) return zoned
  const d = new Date(now.value)
  return formatDay(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()))
})
const dateText = computed(() => {
  const d = new Date(parseDay(day.value))
  if (language.value === 'zh') return `${d.getUTCMonth() + 1} 月 ${d.getUTCDate()} 日 · 周${'日一二三四五六'[d.getUTCDay()]}`
  return new Intl.DateTimeFormat('en-US', { weekday: 'short', month: 'short', day: 'numeric', timeZone: 'UTC' }).format(d)
})

const today = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { icon: 'message', label: t('Sessions', '会话'), n: s.todaySessions },
    { icon: 'repeat', label: t('Turns', '轮次'), n: s.todayTurns },
    { icon: 'folder', label: t('Active projects', '活跃项目'), n: s.todayProjects },
    { icon: 'terminal', label: t('Tool calls', '工具调用'), n: s.todayTools },
  ]
})
const tokens = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { icon: 'input', label: t('Uncached input', '未缓存输入'), value: tokenValue(s, s.input, TOKEN_INPUT) },
    { icon: 'repeat', label: t('Reused input', '复用输入'), value: tokenValue(s, s.cacheRead, TOKEN_CACHE_READ) },
    { icon: 'output', label: t('Output', '输出'), value: tokenValue(s, s.output, TOKEN_OUTPUT) },
  ]
})
const hit = computed(() => {
  const v = finite(stats.value?.cacheHit)
  return v === undefined ? null : Math.min(1, Math.max(0, v))
})
</script>

<template>
  <section class="@container min-w-0 rounded-2xl border border-line bg-surface text-fg tabular-nums" data-testid="widget-overview">
    <div class="space-y-5 p-4 text-[13px] @lg:space-y-6 @lg:px-6 @lg:py-5 @lg:text-sm">
      <header class="flex flex-wrap items-center justify-between gap-2">
        <h3 class="flex items-center gap-2 text-lg font-semibold tracking-tight">
          <Icon name="pulse" :size="21" class="text-activity" />{{ widgetName('overview') }}
        </h3>
        <time :datetime="day" class="flex items-center gap-2 text-muted" data-testid="dashboard-date">
          <Icon name="calendar" :size="15" class="hidden @lg:block" />{{ dateText }}
        </time>
      </header>

      <p v-if="!stats" class="text-muted">{{ missingText() }}</p>
      <div v-else class="flex items-start gap-6">
        <h4 class="hidden min-w-14 font-semibold text-activity @2xl:block">{{ t('Today', '今日') }}</h4>
        <dl class="relative grid flex-1 grid-cols-2 gap-y-4 before:absolute before:inset-y-0 before:left-1/2 before:border-l before:border-line @2xl:grid-cols-4 @2xl:divide-x @2xl:divide-line @2xl:before:hidden">
          <div v-for="(row, i) in today" :key="row.icon" class="even:pl-4 @2xl:not-first:pl-6">
            <dt class="flex items-center gap-1.5 text-muted">
              <Icon :name="row.icon" :size="15" class="shrink-0" />
              <span><span v-if="i < 2" class="@2xl:hidden">{{ t("Today's ", '今日') }}</span>{{ row.label }}</span>
            </dt>
            <dd class="mt-1 text-[26px] leading-tight font-semibold tracking-tight @lg:text-[30px]">{{ dashboardNumber(row.n) }}</dd>
          </div>
        </dl>
      </div>

      <div v-if="activityWindow || waiting" class="grid gap-5 border-t border-line pt-5 @lg:gap-6 @lg:pt-6" :class="stats && '@3xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]'">
        <ActivityHeatmap :day="day" />
        <div v-if="stats" class="flex min-w-0 flex-col justify-between gap-4 border-t border-line pt-5 @3xl:border-t-0 @3xl:border-l @3xl:pt-0 @3xl:pl-6" data-testid="overview-tokens">
          <h4 class="flex flex-wrap items-baseline gap-x-5 font-semibold">
            <span class="text-activity">{{ t('Last 7 days', '近 7 天') }}</span>{{ t('Token usage', 'Token 用量') }}
          </h4>
          <dl class="flex flex-1 flex-col justify-evenly gap-2.5">
            <div v-for="row in tokens" :key="row.icon" class="flex items-center justify-between gap-2">
              <dt class="flex items-center gap-1.5 text-muted"><Icon :name="row.icon" :size="15" />{{ row.label }}</dt>
              <dd class="text-[15px] font-semibold" :class="row.value === '—' && 'text-dim'">{{ row.value }}</dd>
            </div>
          </dl>
          <div>
            <div class="flex items-center justify-between gap-2">
              <span class="flex items-center gap-1.5 text-muted" :title="t('Share of input tokens served from cache for responses with complete input data', '仅统计输入数据完整的响应中，复用输入占全部输入的比例')">
                {{ t('Cache hit rate', '缓存命中率') }}<Icon name="info" :size="13" />
              </span>
              <strong class="text-lg font-semibold" :class="hit === null ? 'text-dim' : 'text-activity'">{{ hit === null ? '—' : (hit * 100).toFixed(1) + '%' }}</strong>
            </div>
            <div v-if="hit !== null" class="mt-2 h-1.5 overflow-hidden rounded-full bg-meter-track" aria-hidden="true">
              <div class="h-full rounded-full bg-activity" :style="{ width: hit * 100 + '%' }" />
            </div>
          </div>
        </div>
      </div>
      <p v-if="cached" class="text-xs text-dim">{{ t('Showing cached history', '正在显示缓存的历史统计') }}</p>
    </div>
  </section>
</template>
