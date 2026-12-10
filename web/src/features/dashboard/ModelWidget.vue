<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { modelSegments } from './calendar'
import { missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

const segments = computed(() => (stats.value ? modelSegments(stats.value.models, t('Other', '其他')) : []))
const total = computed(() => segments.value.reduce((a, s) => a + s.count, 0))
/** Accent strength by name order; Other is gray. */
const tone = ['bg-accent', 'bg-accent/70', 'bg-accent/45', 'bg-accent/25']
function color(i: number): string {
  return i < 0 ? 'bg-dim' : tone[i] ?? 'bg-accent/25'
}
</script>

<template>
  <WidgetCard icon="cpu" :title="t('Model usage', '模型使用')" :scope="t('7 days · responses', '近 7 天 · 回复')" testid="widget-model-usage">
    <p v-if="!stats" class="text-muted">{{ missingText() }}</p>
    <p v-else-if="!segments.length" class="text-muted">{{ t('No model activity', '暂无模型活动') }}</p>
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
  </WidgetCard>
</template>
