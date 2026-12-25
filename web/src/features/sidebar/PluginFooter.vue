<script setup lang="ts">
import { computed } from 'vue'
import { browsing } from '@/stores/workspace'
import { pluginFooterOf } from '@/stores/daemon'
import { language } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { isBuiltinQuotaTitle, resolveQuotaTone } from '@/lib/quota'
import { BrandIcon, Icon, resolveBrandMark } from '@/ui'
import PluginMeterPopover from '../plugins/PluginMeterPopover.vue'
import { GAUGE_GAP, GAUGE_MAX, GAUGE_WIDTH, barFillPercent } from './history'

const props = withDefaults(defineProps<{ max?: number }>(), { max: GAUGE_MAX })
const footer = computed(() => pluginFooterOf(browsing.value.info))
const mode = computed(() => {
  const value = footer.value?.popover
  return value === 'none' || value === 'click' ? value : 'hover'
})
const title = computed(() => {
  const f = footer.value
  return oneLine((language.value === 'zh' && typeof f?.titleZh === 'string' && f.titleZh) || f?.title)
})
const builtinQuota = computed(() => !footer.value?.titleZh && isBuiltinQuotaTitle(footer.value?.title ?? ''))
const meters = computed(() =>
  (footer.value?.meters ?? []).map((m) => {
    const percent = barFillPercent(m.percent)
    const tone = resolveQuotaTone(percent, m.tone, builtinQuota.value)
    return {
      label: oneLine(m.label),
      logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : undefined,
      percent,
      tone: (tone === 'ok' ? '' : tone) as 'danger' | 'warning' | '',
      displayTone: tone,
      resetAt: m.resetAt,
    }
  }),
)
const shown = computed(() => meters.value.slice(0, Math.max(0, props.max)))
const hidden = computed(() => meters.value.length - shown.value.length)
const inline = computed(() => meters.value.length > 0 && meters.value.length < 3)

const valueColors = {
  danger: 'text-danger',
  warning: 'text-warning',
  ok: 'text-muted group-hover/quota:text-fg',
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
        :size="14"
        class="text-muted transition-colors group-hover/quota:text-fg"
        data-testid="plugin-meter-logo"
      />
      <Icon
        v-else
        name="gauge"
        :size="14"
        class="shrink-0 text-muted transition-colors group-hover/quota:text-fg"
        aria-hidden="true"
      />
      <span class="text-meta font-medium tabular-nums" :class="valueColors[meters[0].displayTone]" data-testid="plugin-meter" :data-tone="meters[0].displayTone">
        {{ Math.round(meters[0].percent) }}%
      </span>
      <span v-if="meters.length > 1" class="text-caption tabular-nums text-dim" data-testid="plugin-meter-more">+{{ meters.length - 1 }}</span>
    </template>
    <template v-else-if="meters.length">
      <span v-if="shown.length" class="flex items-center" :style="{ gap: GAUGE_GAP + 'px' }">
        <span
          v-for="(m, i) in shown"
          :key="i"
          class="flex shrink-0 items-center justify-center"
          :class="inline ? 'flex-row gap-1' : 'flex-col gap-[2px]'"
          :style="inline ? undefined : { minWidth: GAUGE_WIDTH + 'px' }"
          data-testid="plugin-meter"
          :data-style="inline ? 'inline' : 'gauge'"
          :data-tone="m.displayTone"
          aria-hidden="true"
        >
          <BrandIcon
            v-if="m.logo"
            :logo="m.logo"
            :size="16"
            class="text-muted transition-colors group-hover/quota:text-fg"
            data-testid="plugin-meter-logo"
          />
          <Icon
            v-else
            name="gauge"
            :size="16"
            class="text-muted transition-colors group-hover/quota:text-fg"
          />
          <span
            class="text-[12px] font-medium leading-none tabular-nums transition-colors"
            :class="valueColors[m.displayTone]"
            data-testid="plugin-meter-value"
          >{{ Math.round(m.percent) }}%</span>
        </span>
      </span>
      <span
        v-if="hidden > 0"
        class="shrink-0 text-meta font-medium leading-none tabular-nums text-dim"
        data-testid="plugin-meter-more"
      >+{{ hidden }}</span>
    </template>
    <span
      v-else
      class="flex items-center justify-center text-muted transition-colors group-hover/quota:text-fg"
      data-testid="plugin-footer-details-entry"
      aria-hidden="true"
    >
      <Icon name="gauge" :size="16" />
    </span>
  </PluginMeterPopover>
</template>
