<script setup lang="ts">
import { computed } from 'vue'
import { browsing } from '@/stores/workspace'
import { pluginFooterOf } from '@/stores/daemon'
import { language } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { BrandIcon, Icon, resolveBrandMark } from '@/ui'
import PluginMeterPopover from '../plugins/PluginMeterPopover.vue'
import { BAR_GAP, BAR_HEIGHT, BAR_MAX, BAR_WIDTH, GAUGE_GAP, GAUGE_MAX, GAUGE_WIDTH, barFillPercent } from './history'

const props = defineProps<{ max?: number }>()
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
    logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : undefined,
    percent: barFillPercent(m.percent),
    tone: (m.tone === 'danger' || m.tone === 'warning' ? m.tone : '') as 'danger' | 'warning' | '',
    resetAt: m.resetAt,
  })),
)
const branded = computed(() => meters.value.some((m) => !!m.logo))
const limit = computed(() => props.max ?? (branded.value ? GAUGE_MAX : BAR_MAX))
const shown = computed(() => meters.value.slice(0, Math.max(0, limit.value)))
const hidden = computed(() => meters.value.length - shown.value.length)

const colors = {
  danger: { bar: 'bg-danger', icon: 'text-danger', label: 'text-danger', value: 'text-danger', emptyTrack: 'var(--mg-danger-soft)' },
  warning: { bar: 'bg-warning', icon: 'text-warning', label: 'text-warning', value: 'text-warning', emptyTrack: 'var(--mg-warning-soft)' },
  '': { bar: 'bg-meter', icon: 'text-muted group-hover/quota:text-fg', label: 'text-muted', value: 'text-muted group-hover/quota:text-fg', emptyTrack: '' },
}
</script>

<template>
  <PluginMeterPopover
    v-if="footer && (meters.length || mode !== 'none')" footer class="shrink-0" data-testid="plugin-footer"
    :title="title" :meters="meters" :details="footer.details" :mode="mode"
  >
    <template v-if="footer.variant === 'minimal' && meters.length">
      <BrandIcon
        v-if="meters[0].logo"
        :logo="meters[0].logo"
        :size="13"
        class="transition-colors"
        :class="colors[meters[0].tone].icon"
        data-testid="plugin-meter-logo"
      />
      <Icon
        v-else
        name="gauge"
        :size="13"
        class="shrink-0 transition-colors"
        :class="colors[meters[0].tone].icon"
        aria-hidden="true"
      />
      <span class="text-meta font-medium tabular-nums" :class="colors[meters[0].tone].label" data-testid="plugin-meter" :data-tone="meters[0].tone || 'ok'">
        {{ Math.round(meters[0].percent) }}%
      </span>
      <span v-if="meters.length > 1" class="text-caption tabular-nums text-dim" data-testid="plugin-meter-more">+{{ meters.length - 1 }}</span>
    </template>
    <template v-else-if="meters.length && branded">
      <span v-if="shown.length" class="flex items-center" :style="{ gap: GAUGE_GAP + 'px' }">
        <span
          v-for="(m, i) in shown"
          :key="i"
          class="flex shrink-0 flex-col items-center justify-center gap-[3px]"
          :style="{ minWidth: GAUGE_WIDTH + 'px' }"
          data-testid="plugin-meter"
          data-style="gauge"
          :data-tone="m.tone || 'ok'"
          aria-hidden="true"
        >
          <BrandIcon
            v-if="m.logo"
            :logo="m.logo"
            :size="13"
            class="transition-colors"
            :class="colors[m.tone].icon"
            data-testid="plugin-meter-logo"
          />
          <Icon
            v-else
            name="gauge"
            :size="13"
            class="transition-colors"
            :class="colors[m.tone].icon"
          />
          <span
            class="text-[10px] font-medium leading-none tracking-tight tabular-nums transition-colors"
            :class="colors[m.tone].value"
            data-testid="plugin-meter-value"
          >{{ Math.round(m.percent) }}%</span>
        </span>
      </span>
      <span
        v-if="hidden > 0"
        class="shrink-0 text-caption font-medium leading-none tabular-nums text-dim"
        data-testid="plugin-meter-more"
      >+{{ hidden }}</span>
    </template>
    <template v-else-if="meters.length">
      <Icon
        name="gauge"
        :size="14"
        class="shrink-0 text-muted transition-colors group-hover/quota:text-fg"
        aria-hidden="true"
      />
      <span v-if="shown.length" class="flex items-center" :style="{ gap: BAR_GAP + 'px' }">
        <span
          v-for="(m, i) in shown"
          :key="i"
          class="flex shrink-0 items-end overflow-hidden rounded-[1.5px] bg-meter-track"
          :style="{
            width: BAR_WIDTH + 'px',
            height: BAR_HEIGHT + 'px',
            backgroundColor: m.percent === 0 && colors[m.tone].emptyTrack ? colors[m.tone].emptyTrack : undefined,
          }"
          data-testid="plugin-meter"
          data-style="bar"
          :data-tone="m.tone || 'ok'"
          aria-hidden="true"
        >
          <span
            v-if="m.percent > 0 || m.tone !== ''"
            class="w-full rounded-[1.5px] transition-[height] duration-300"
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
      v-else
      class="flex items-center justify-center text-muted transition-colors group-hover/quota:text-fg"
      data-testid="plugin-footer-details-entry"
      aria-hidden="true"
    >
      <Icon name="gauge" :size="15" />
    </span>
  </PluginMeterPopover>
</template>
