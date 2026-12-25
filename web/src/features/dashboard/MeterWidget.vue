<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { quotaCountdown } from '@/lib/quota'
import type { PluginMeterCard } from '@/protocol/types'
import { BrandIcon, resolveBrandMark } from '@/ui'
import PluginMeterPopover from '../plugins/PluginMeterPopover.vue'
import { now } from './view'
import WidgetCard from './WidgetCard.vue'

const props = defineProps<{ card: PluginMeterCard }>()
const title = computed(() => t(props.card.title, props.card.titleZh || props.card.title))
const mode = computed(() => props.card.popover === 'hover' || props.card.popover === 'click' ? props.card.popover : 'none')
const meters = computed(() => props.card.meters.map(m => ({
  ...m,
  trustedLogo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : '',
  reset: quotaCountdown(m.resetAt, now.value),
})))
</script>

<template>
  <WidgetCard :id="`meter:${card.id}`" :title="title">
    <PluginMeterPopover :title="title" :meters="card.meters" :details="card.details" :mode="mode" :now="now">
      <component :is="mode === 'none' ? 'ul' : 'span'" class="block" :class="card.variant === 'compact' ? 'space-y-1' : 'space-y-2.5'">
        <component :is="mode === 'none' ? 'li' : 'span'" v-for="(p, i) in meters" :key="i + p.label" class="block min-w-0">
          <span class="flex min-w-0 items-center gap-2">
            <BrandIcon v-if="p.trustedLogo" :logo="p.trustedLogo" :size="14" class="text-muted" />
            <span class="min-w-0 flex-1 truncate text-fg" :title="p.label">{{ p.label }}</span>
            <span class="shrink-0 font-medium tabular-nums" :class="p.tone === 'danger' ? 'text-danger' : p.tone === 'warning' ? 'text-warning' : 'text-fg'">{{ Math.round(p.percent) }}%</span>
            <span v-if="p.reset" class="min-w-12 shrink-0 whitespace-nowrap text-right text-[12px] tabular-nums text-dim" :title="t('Resets in', '重置倒计时')">{{ p.reset }}</span>
          </span>
          <span v-if="card.variant !== 'compact'" class="mt-1 block h-1.5 overflow-hidden rounded-full bg-hover" aria-hidden="true">
            <span
              class="block h-full rounded-full"
              :class="p.tone === 'danger' ? 'bg-danger' : p.tone === 'warning' ? 'bg-warning' : 'bg-accent'"
              :style="{ width: p.percent + '%' }"
            />
          </span>
        </component>
      </component>
    </PluginMeterPopover>
  </WidgetCard>
</template>
