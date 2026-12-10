<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { TOKEN_CACHE_READ, TOKEN_INPUT, TOKEN_OUTPUT, tokenValue } from './calendar'
import { missingText, stats } from './view'
import WidgetCard from './WidgetCard.vue'

/** Token amounts of the last seven days; amounts the daemon could not measure show "—". */
const rows = computed(() => {
  const s = stats.value
  if (!s) return []
  return [
    { label: t('Uncached input', '未缓存输入'), value: tokenValue(s, s.input, TOKEN_INPUT) },
    { label: t('Output', '输出'), value: tokenValue(s, s.output, TOKEN_OUTPUT) },
    { label: t('Reused input', '复用输入'), value: tokenValue(s, s.cacheRead, TOKEN_CACHE_READ) },
  ]
})
const hit = computed(() => {
  const v = stats.value?.cacheHit
  return typeof v === 'number' && Number.isFinite(v) ? Math.min(1, Math.max(0, v)) : null
})
</script>

<template>
  <WidgetCard icon="coins" :title="t('Token usage', 'Token 用量')" :scope="t('7 days', '近 7 天')" testid="widget-token-usage">
    <p v-if="!stats" class="text-muted">{{ missingText() }}</p>
    <div v-else class="space-y-1.5">
      <div v-for="r in rows" :key="r.label" class="flex items-baseline justify-between gap-3">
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
  </WidgetCard>
</template>
