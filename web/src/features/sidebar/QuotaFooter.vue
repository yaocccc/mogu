<script setup lang="ts">
import { computed } from 'vue'
import { browsing } from '@/stores/workspace'
import { quotaFooterOf } from '@/stores/daemon'
import { resolveQuotaTone } from '@/lib/quota'
import { BrandIcon, Icon, resolveBrandMark } from '@/ui'
import QuotaMeterPopover from './QuotaMeterPopover.vue'
import { GAUGE_GAP, GAUGE_MAX, GAUGE_WIDTH, barFillPercent } from './history'

const props = withDefaults(defineProps<{ max?: number }>(), { max: GAUGE_MAX })
const footer = computed(() => quotaFooterOf(browsing.value.info))
const meters = computed(() => footer.value?.meters ?? [])
const shown = computed(() =>
  meters.value.slice(0, Math.max(0, props.max)).map((m) => {
    const percent = barFillPercent(m.percent)
    return {
      logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : undefined,
      percent,
      tone: resolveQuotaTone(percent),
    }
  }),
)
const hidden = computed(() => meters.value.length - shown.value.length)
const inline = computed(() => meters.value.length > 0 && meters.value.length < 3)

const valueColors = {
  danger: 'text-danger',
  warning: 'text-warning',
  ok: 'text-muted group-hover/quota:text-fg',
}
</script>

<template>
  <QuotaMeterPopover
    v-if="footer" class="shrink-0" data-testid="quota-footer"
    :title="footer.title" :meters="meters" :details="footer.details"
  >
    <template v-if="meters.length">
      <span v-if="shown.length" class="flex items-center" :style="{ gap: GAUGE_GAP + 'px' }">
        <span
          v-for="(m, i) in shown"
          :key="i"
          class="flex shrink-0 items-center justify-center"
          :class="inline ? 'flex-row gap-1' : 'flex-col gap-[2px]'"
          :style="inline ? undefined : { minWidth: GAUGE_WIDTH + 'px' }"
          data-testid="quota-meter"
          :data-style="inline ? 'inline' : 'gauge'"
          :data-tone="m.tone"
          aria-hidden="true"
        >
          <BrandIcon
            v-if="m.logo"
            :logo="m.logo"
            :size="16"
            class="text-muted transition-colors group-hover/quota:text-fg"
            data-testid="quota-meter-logo"
          />
          <Icon
            v-else
            name="gauge"
            :size="16"
            class="text-muted transition-colors group-hover/quota:text-fg"
          />
          <span
            class="text-[12px] font-medium leading-none tabular-nums transition-colors"
            :class="valueColors[m.tone]"
            data-testid="quota-meter-value"
          >{{ Math.round(m.percent) }}%</span>
        </span>
      </span>
      <span
        v-if="hidden > 0"
        class="shrink-0 text-meta font-medium leading-none tabular-nums text-dim"
        data-testid="quota-meter-more"
      >+{{ hidden }}</span>
    </template>
    <span
      v-else
      class="flex items-center justify-center text-muted transition-colors group-hover/quota:text-fg"
      data-testid="quota-footer-details-entry"
      aria-hidden="true"
    >
      <Icon name="gauge" :size="16" />
    </span>
  </QuotaMeterPopover>
</template>
