<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { quotaCountdown } from '@/lib/quota'
import type { PluginMeterCard } from '@/protocol/types'
import { now } from './view'
import WidgetCard from './WidgetCard.vue'

const props = defineProps<{ card: PluginMeterCard }>()
const meters = computed(() => props.card.meters.map(m => ({
  ...m,
  reset: quotaCountdown(m.resetAt, now.value),
})))
</script>

<template>
  <WidgetCard :id="`meter:${card.id}`" :title="t(card.title, card.titleZh || card.title)">
    <ul class="space-y-2.5">
      <li v-for="(p, i) in meters" :key="i + p.label" class="min-w-0">
        <div class="flex min-w-0 items-baseline gap-2">
          <span class="min-w-0 flex-1 truncate text-fg" :title="p.label">{{ p.label }}</span>
          <span class="shrink-0 font-medium tabular-nums" :class="p.tone === 'danger' ? 'text-danger' : p.tone === 'warning' ? 'text-warning' : 'text-fg'">{{ Math.round(p.percent) }}%</span>
          <span v-if="p.reset" class="w-12 shrink-0 text-right text-[12px] tabular-nums text-dim" :title="t('Resets in', '重置倒计时')">{{ p.reset }}</span>
        </div>
        <div class="mt-1 h-1.5 overflow-hidden rounded-full bg-hover" aria-hidden="true">
          <div
            class="h-full rounded-full"
            :class="p.tone === 'danger' ? 'bg-danger' : p.tone === 'warning' ? 'bg-warning' : 'bg-accent'"
            :style="{ width: p.percent + '%' }"
          />
        </div>
      </li>
    </ul>
  </WidgetCard>
</template>
