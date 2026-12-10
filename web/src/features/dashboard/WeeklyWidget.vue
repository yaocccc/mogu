<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import { parseDay, weeklyCounts } from './calendar'
import { activityWindow, missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

/** Turns of each of the last seven days; today is highlighted. */
const days = computed(() => (stats.value && activityWindow.value ? weeklyCounts(activityWindow.value) : null))
const peak = computed(() => Math.max(1, ...(days.value ?? []).map((d) => d.count)))
const ZH = '日一二三四五六'
function weekday(day: string): string {
  const d = new Date(parseDay(day))
  if (language.value === 'zh') return ZH[d.getUTCDay()]
  return new Intl.DateTimeFormat('en-US', { weekday: 'short', timeZone: 'UTC' }).format(d)
}
</script>

<template>
  <WidgetCard icon="chart" :title="t('Weekly activity', '每周活动')" :scope="t('7 days · turns', '近 7 天 · 轮次')" testid="widget-weekly-activity">
    <p v-if="!days" class="text-muted">{{ missingText() }}</p>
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
