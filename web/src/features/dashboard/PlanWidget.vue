<script setup lang="ts">
import { computed } from 'vue'
import { daemon } from '@/stores/daemon'
import { t } from '@/lib/i18n'
import { knownQuotas, quotaCountdown, quotaTone } from '@/lib/quota'
import { now } from './view'
import WidgetCard from './WidgetCard.vue'

/** Remaining plan quota of the daemon host's logins; plans without a known share are not shown. */
const plans = computed(() =>
  knownQuotas(daemon.usage).map((q) => {
    const remaining = q.remaining
    return { label: q.label, remaining, tone: quotaTone(remaining), reset: quotaCountdown(q.resetAt, now.value) }
  }),
)
</script>

<template>
  <WidgetCard icon="gauge" :title="t('Plan usage', '套餐用量')" :scope="t('weekly · remaining', '每周 · 剩余')" testid="widget-plan-usage">
    <p v-if="!plans.length" class="text-muted">{{ t('No plan usage available', '暂无套餐用量数据') }}</p>
    <ul v-else class="space-y-2.5">
      <li v-for="(p, i) in plans" :key="i + p.label" class="min-w-0">
        <div class="flex min-w-0 items-baseline gap-2">
          <span class="min-w-0 flex-1 truncate text-fg" :title="p.label">{{ p.label }}</span>
          <span class="shrink-0 font-medium tabular-nums" :class="p.tone === 'danger' ? 'text-danger' : p.tone === 'warning' ? 'text-warning' : 'text-fg'">{{ Math.round(p.remaining) }}%</span>
          <span v-if="p.reset" class="w-12 shrink-0 text-right text-[12px] tabular-nums text-dim" :title="t('Resets in', '重置倒计时')">{{ p.reset }}</span>
        </div>
        <div class="mt-1 h-1.5 overflow-hidden rounded-full bg-hover" aria-hidden="true">
          <div
            class="h-full rounded-full"
            :class="p.tone === 'danger' ? 'bg-danger' : p.tone === 'warning' ? 'bg-warning' : 'bg-accent'"
            :style="{ width: p.remaining + '%' }"
          />
        </div>
      </li>
    </ul>
  </WidgetCard>
</template>
