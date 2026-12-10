<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { dashboardNumber } from './calendar'
import { cached, missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

const rows = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { label: t('Sessions', '会话'), n: s.todaySessions },
    { label: t('Turns', '轮次'), n: s.todayTurns },
    { label: t('Active projects', '活跃项目'), n: s.todayProjects },
    { label: t('Tool calls', '工具调用'), n: s.todayTools },
  ]
})
</script>

<template>
  <WidgetCard icon="sun" :title="t('Today', '今日')" :scope="cached ? t('cached', '缓存') : ''" testid="widget-today">
    <p v-if="!rows.length" class="text-muted">{{ missingText() }}</p>
    <dl v-else class="grid grid-cols-2 gap-2">
      <div v-for="r in rows" :key="r.label" class="rounded-lg bg-panel px-3 py-2">
        <dt class="truncate text-[11px] text-muted">{{ r.label }}</dt>
        <dd class="mt-0.5 text-lg font-semibold tabular-nums" :class="r.n ? 'text-fg' : 'text-dim'">{{ dashboardNumber(r.n) }}</dd>
      </div>
    </dl>
  </WidgetCard>
</template>
