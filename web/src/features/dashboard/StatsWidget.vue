<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import { finite } from '@/lib/values'
import {
  dashboardNumber, modelSegments, parseDay, projectRows, weeklyCounts,
  TOKEN_CACHE_READ, TOKEN_INPUT, TOKEN_OUTPUT, tokenValue,
} from './calendar'
import { activityWindow, cached, missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

/** These widgets share a snapshot and the same loading, stale and unavailable states. */
const props = defineProps<{ id: 'today' | 'token-usage' | 'model-usage' | 'project-activity' | 'weekly-activity' }>()
const scope = computed(() => {
  if (props.id === 'today') return cached.value ? t('cached', '缓存') : ''
  if (props.id === 'model-usage') return t('7 days · responses', '近 7 天 · 回复')
  return props.id === 'token-usage' ? t('7 days', '近 7 天') : t('7 days · turns', '近 7 天 · 轮次')
})

const today = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { label: t('Sessions', '会话'), n: s.todaySessions },
    { label: t('Turns', '轮次'), n: s.todayTurns },
    { label: t('Active projects', '活跃项目'), n: s.todayProjects },
    { label: t('Tool calls', '工具调用'), n: s.todayTools },
  ]
})
const tokens = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { label: t('Uncached input', '未缓存输入'), value: tokenValue(s, s.input, TOKEN_INPUT) },
    { label: t('Output', '输出'), value: tokenValue(s, s.output, TOKEN_OUTPUT) },
    { label: t('Reused input', '复用输入'), value: tokenValue(s, s.cacheRead, TOKEN_CACHE_READ) },
  ]
})
const hit = computed(() => {
  const v = finite(stats.value?.cacheHit)
  return v === undefined ? null : Math.min(1, Math.max(0, v))
})

const segments = computed(() => modelSegments(stats.value?.models, t('Other', '其他')))
const total = computed(() => segments.value.reduce((sum, s) => sum + s.count, 0))
const tone = ['bg-accent', 'bg-accent/70', 'bg-accent/45']
const color = (i: number) => i < 0 ? 'bg-dim' : tone[i] ?? 'bg-accent/25'
const projects = computed(() => projectRows(stats.value?.projects, t('Other', '其他')))
const projectPeak = computed(() => Math.max(1, ...projects.value.map(r => r.count)))

const days = computed(() => activityWindow.value && weeklyCounts(activityWindow.value))
const peak = computed(() => Math.max(1, ...(days.value ?? []).map(d => d.count)))
function weekday(day: string) {
  const d = new Date(parseDay(day))
  if (language.value === 'zh') return '日一二三四五六'[d.getUTCDay()]
  return new Intl.DateTimeFormat('en-US', { weekday: 'short', timeZone: 'UTC' }).format(d)
}
</script>

<template>
  <WidgetCard :id="id" :scope="scope">
    <p v-if="!stats" class="text-muted">{{ missingText() }}</p>
    <dl v-else-if="id === 'today'" class="grid grid-cols-2 gap-2">
      <div v-for="r in today" :key="r.label" class="rounded-lg bg-panel px-3 py-2">
        <dt class="truncate text-[11px] text-muted">{{ r.label }}</dt>
        <dd class="mt-0.5 text-lg font-semibold tabular-nums" :class="r.n ? 'text-fg' : 'text-dim'">{{ dashboardNumber(r.n) }}</dd>
      </div>
    </dl>
    <div v-else-if="id === 'token-usage'" class="space-y-1.5">
      <div v-for="r in tokens" :key="r.label" class="flex items-baseline justify-between gap-3">
        <span class="truncate text-muted">{{ r.label }}</span>
        <span class="shrink-0 font-medium tabular-nums" :class="r.value === '—' ? 'text-dim' : 'text-fg'">{{ r.value }}</span>
      </div>
      <div class="pt-2">
        <div class="flex items-baseline justify-between gap-3">
          <span class="truncate text-muted">{{ t('Cache hit', '缓存命中') }}</span>
          <span class="shrink-0 font-medium tabular-nums" :class="hit === null ? 'text-dim' : 'text-fg'">{{ hit === null ? '—' : (hit * 100).toFixed(1) + '%' }}</span>
        </div>
        <div v-if="hit !== null" class="mt-1.5 h-1.5 overflow-hidden rounded-full bg-hover" aria-hidden="true">
          <div class="h-full rounded-full bg-accent" :style="{ width: hit * 100 + '%' }" />
        </div>
      </div>
    </div>
    <template v-else-if="id === 'model-usage'">
      <p v-if="!segments.length" class="text-muted">{{ t('No model activity', '暂无模型活动') }}</p>
      <div v-else class="space-y-3">
        <div class="flex h-2 gap-0.5 overflow-hidden rounded-full" aria-hidden="true">
          <span v-for="s in segments" :key="s.name" :class="color(s.tone)" :style="{ flexGrow: s.count / total, minWidth: '4px' }" />
        </div>
        <ul class="space-y-1.5">
          <li v-for="s in segments" :key="s.name" class="flex min-w-0 items-center gap-2">
            <span class="size-2.5 shrink-0 rounded-sm" :class="color(s.tone)" />
            <span class="min-w-0 flex-1 truncate" :class="s.tone < 0 ? 'text-muted' : 'text-fg'" :title="s.name">{{ s.name }}</span>
            <span class="shrink-0 tabular-nums text-muted">{{ s.share }}</span>
          </li>
        </ul>
      </div>
    </template>
    <template v-else-if="id === 'project-activity'">
      <p v-if="!projects.length" class="text-muted">{{ t('No project activity', '暂无项目活动') }}</p>
      <ul v-else class="space-y-2">
        <li v-for="(r, i) in projects" :key="i + r.name" class="min-w-0">
          <div class="flex min-w-0 items-baseline gap-2">
            <span class="min-w-0 flex-1 truncate" :class="r.other ? 'text-muted' : 'text-fg'" :title="r.name">{{ r.name }}</span>
            <span class="shrink-0 tabular-nums text-fg">{{ dashboardNumber(r.count) }}</span>
            <span class="w-10 shrink-0 text-right tabular-nums text-muted">{{ r.share }}</span>
          </div>
          <div class="mt-1 h-1 overflow-hidden rounded-full bg-hover" aria-hidden="true">
            <div class="h-full rounded-full" :class="r.other ? 'bg-dim' : 'bg-accent/70'" :style="{ width: (r.count / projectPeak) * 100 + '%' }" />
          </div>
        </li>
      </ul>
    </template>
    <p v-else-if="!days" class="text-muted">{{ missingText() }}</p>
    <div v-else class="grid grid-cols-7 items-end gap-1.5">
      <div v-for="(d, i) in days" :key="d.day" class="flex min-w-0 flex-col items-center gap-1" :title="d.day">
        <span class="text-[11px] tabular-nums" :class="d.count ? 'text-fg' : 'text-dim'">{{ d.count }}</span>
        <div class="flex h-16 w-full max-w-7 items-end overflow-hidden rounded-md bg-hover">
          <div class="w-full rounded-md" :class="i === 6 ? 'bg-accent' : 'bg-accent/40'" :style="{ height: d.count ? Math.max(6, (d.count / peak) * 100) + '%' : '0' }" />
        </div>
        <span class="text-[11px]" :class="i === 6 ? 'font-medium text-accent' : 'text-muted'">{{ weekday(d.day) }}</span>
      </div>
    </div>
  </WidgetCard>
</template>
