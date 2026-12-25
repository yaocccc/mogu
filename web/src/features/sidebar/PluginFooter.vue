<script setup lang="ts">
import { computed } from 'vue'
import { browsing } from '@/stores/workspace'
import { pluginFooterOf } from '@/stores/daemon'
import { language } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import PluginMeterPopover from '../plugins/PluginMeterPopover.vue'
import { BAR_GAP, BAR_HEIGHT, BAR_MAX, BAR_WIDTH, barFillPercent } from './history'

const props = withDefaults(defineProps<{ max?: number }>(), { max: BAR_MAX })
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
    percent: barFillPercent(m.percent),
    tone: (m.tone === 'danger' || m.tone === 'warning' ? m.tone : '') as 'danger' | 'warning' | '',
    resetAt: m.resetAt,
  })),
)
const shown = computed(() => meters.value.slice(0, Math.max(0, props.max)))
const hidden = computed(() => meters.value.length - shown.value.length)
const colors = {
  danger: { bar: 'bg-danger', label: 'text-danger' },
  warning: { bar: 'bg-warning', label: 'text-warning' },
  '': { bar: 'bg-meter', label: 'text-muted' },
}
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
      <span v-if="shown.length" class="flex items-center" :style="{ gap: BAR_GAP + 'px' }">
        <span
          v-for="(m, i) in shown"
          :key="i"
          class="flex shrink-0 items-end overflow-hidden rounded-full bg-meter-track"
          :style="{ width: BAR_WIDTH + 'px', height: BAR_HEIGHT + 'px' }"
          data-testid="plugin-meter"
          :data-tone="m.tone || 'ok'"
          aria-hidden="true"
        >
          <span
            v-if="m.percent > 0 || m.tone !== ''"
            class="w-full rounded-full"
            :class="[colors[m.tone].bar, m.percent > 0 ? 'min-h-[2px]' : 'h-[2px]']"
            :style="m.percent > 0 ? { height: m.percent + '%' } : undefined"
            data-testid="plugin-meter-value"
          />
        </span>
      </span>
      <span
        v-if="hidden > 0"
        class="shrink-0 text-caption font-medium leading-none tabular-nums text-dim"
        data-testid="plugin-meter-more"
      >+{{ hidden }}</span>
    </template>
    <span
      v-else class="flex size-7 shrink-0 items-center justify-center text-[11px] font-semibold leading-none text-muted"
      data-testid="plugin-footer-details-entry" aria-hidden="true"
    >…</span>
  </PluginMeterPopover>
</template>
