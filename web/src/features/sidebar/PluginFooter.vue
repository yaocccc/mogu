<script setup lang="ts">
import { computed } from 'vue'
import { browsing } from '@/stores/workspace'
import { pluginFooterOf } from '@/stores/daemon'
import { language } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { quotaShort } from '@/lib/quota'
import { BrandIcon, resolveBrandMark } from '@/ui'
import PluginMeterPopover from '../plugins/PluginMeterPopover.vue'
import { RING_RADIUS, RING_SIZE, ringDash } from './history'

const props = withDefaults(defineProps<{ max?: number }>(), { max: 6 })
const footer = computed(() => pluginFooterOf(browsing.value.info))
const mode = computed(() => {
  const value = footer.value?.popover
  return value === 'none' || value === 'click' ? value : 'hover'
})
const title = computed(() => {
  const f = footer.value
  return oneLine((language.value === 'zh' && typeof f?.titleZh === 'string' && f.titleZh) || f?.title)
})
const meters = computed(() =>
  (footer.value?.meters ?? []).map((m) => ({
    label: oneLine(m.label),
    short: quotaShort({ label: m.label, short: typeof m.short === 'string' ? m.short : undefined }),
    logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : undefined,
    percent: Math.min(100, Math.max(0, m.percent)),
    tone: (m.tone === 'danger' || m.tone === 'warning' ? m.tone : '') as 'danger' | 'warning' | '',
    resetAt: m.resetAt,
  })),
)
const shown = computed(() => meters.value.slice(0, Math.max(0, props.max)))
const hidden = computed(() => meters.value.length - shown.value.length)
const colors = {
  danger: { stroke: 'stroke-danger', label: 'text-danger' },
  warning: { stroke: 'stroke-warning', label: 'text-warning' },
  '': { stroke: 'stroke-meter', label: 'text-muted' },
}
const c = RING_SIZE / 2
</script>

<template>
  <PluginMeterPopover
    v-if="footer && (meters.length || mode !== 'none')" footer class="shrink-0" data-testid="plugin-footer"
    :title="title" :meters="meters" :details="footer.details" :mode="mode"
  >
    <template v-if="footer.variant === 'minimal' && meters.length">
      <span class="text-meta font-medium tabular-nums" :class="colors[meters[0].tone].label" data-testid="plugin-meter" :data-tone="meters[0].tone || 'ok'">
        {{ Math.round(meters[0].percent) }}%
      </span>
      <span v-if="meters.length > 1" class="text-caption tabular-nums text-dim" data-testid="plugin-meter-more">+{{ meters.length - 1 }}</span>
    </template>
    <template v-else-if="meters.length">
      <span
        v-for="(m, i) in shown"
        :key="i"
        class="relative flex shrink-0 items-center justify-center"
        :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
        data-testid="plugin-meter"
        :data-tone="m.tone || 'ok'"
      >
        <svg :viewBox="`0 0 ${RING_SIZE} ${RING_SIZE}`" class="absolute inset-0 h-full w-full -rotate-90" aria-hidden="true">
          <circle :cx="c" :cy="c" :r="RING_RADIUS" fill="none" class="stroke-meter-track" stroke-width="2.5" />
          <circle
            v-if="m.percent >= 0.5"
            :cx="c"
            :cy="c"
            :r="RING_RADIUS"
            fill="none"
            stroke-width="2.5"
            stroke-linecap="round"
            :class="colors[m.tone].stroke"
            :stroke-dasharray="ringDash(m.percent).length"
            :stroke-dashoffset="ringDash(m.percent).offset"
            data-testid="plugin-meter-value"
          />
        </svg>
        <BrandIcon
          v-if="m.logo"
          :logo="m.logo"
          :size="14"
          class="relative"
          :class="colors[m.tone].label"
          data-testid="plugin-meter-logo"
        />
        <span v-else class="relative max-w-[18px] overflow-hidden text-[9.5px] font-semibold leading-none tracking-tight" :class="colors[m.tone].label">{{
          Array.from(m.short).slice(0, 3).join('')
        }}</span>
      </span>
      <span
        v-if="hidden > 0"
        class="flex shrink-0 items-center justify-center rounded-full border-[2.5px] border-meter-track text-[9.5px] font-semibold leading-none text-muted"
        :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
        data-testid="plugin-meter-more"
        >+{{ hidden }}</span
      >
    </template>
    <span
      v-else class="flex shrink-0 items-center justify-center text-[11px] font-semibold leading-none text-muted"
      :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
      data-testid="plugin-footer-details-entry" aria-hidden="true"
    >…</span>
  </PluginMeterPopover>
</template>
