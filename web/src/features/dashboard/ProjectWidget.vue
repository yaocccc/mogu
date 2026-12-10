<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { dashboardNumber, projectRows } from './calendar'
import { missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

const rows = computed(() => (stats.value ? projectRows(stats.value.projects, t('Other', '其他')) : []))
const peak = computed(() => Math.max(1, ...rows.value.map((r) => r.count)))
</script>

<template>
  <WidgetCard icon="folder" :title="t('Project activity', '项目活动')" :scope="t('7 days · turns', '近 7 天 · 轮次')" testid="widget-project-activity">
    <p v-if="!stats" class="text-muted">{{ missingText() }}</p>
    <p v-else-if="!rows.length" class="text-muted">{{ t('No project activity', '暂无项目活动') }}</p>
    <ul v-else class="space-y-2">
      <li v-for="(r, i) in rows" :key="i + r.name" class="min-w-0">
        <div class="flex min-w-0 items-baseline gap-2">
          <span class="min-w-0 flex-1 truncate" :class="r.other ? 'text-muted' : 'text-fg'" :title="r.name">{{ r.name }}</span>
          <span class="shrink-0 tabular-nums text-fg">{{ dashboardNumber(r.count) }}</span>
          <span class="w-10 shrink-0 text-right tabular-nums text-muted">{{ r.share }}</span>
        </div>
        <div class="mt-1 h-1 overflow-hidden rounded-full bg-hover" aria-hidden="true">
          <div class="h-full rounded-full" :class="r.other ? 'bg-dim' : 'bg-accent/70'" :style="{ width: (r.count / peak) * 100 + '%' }" />
        </div>
      </li>
    </ul>
  </WidgetCard>
</template>
