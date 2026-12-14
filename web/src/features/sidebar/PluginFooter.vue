<script setup lang="ts">
import { useClock, useHover } from '@/ui/timing'
import { computed, watch } from 'vue'
import { browsing, workspaceNow } from '@/stores/workspace'
import { pluginFooterOf } from '@/stores/daemon'
import { language, t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Popover } from '@/ui'
import { quotaCountdown, quotaShort } from '@/lib/quota'
import { RING_RADIUS, RING_SIZE, ringDash } from './history'

/**
 * The plugin sidebar footer (daemon.info.pluginFooter, replaced by
 * plugins.sidebarChanged), at the right of the sidebar footer: one ring per
 * meter, its short name inside the ring, the stroke showing the percentage.
 * The plugin decides the meters, their order, title and tone; without a
 * plugin footer the block is hidden. When the footer is narrow, the meters
 * that do not fit collapse into one "+N" ring. Hover (about 200 ms) or tap
 * shows every meter: full label, percentage, a thin bar and the countdown to
 * its reset time on the daemon's clock (left out when unknown). Rings are
 * quiet (the neutral meter color) unless the plugin sets a warning or danger
 * tone. Detail rows (footer.details) appear only in that hover detail, one
 * line each after the meters, never as rings; a footer with details only
 * shows a neutral "…" button as its entry point.
 */
const props = withDefaults(defineProps<{ max?: number }>(), { max: 6 })
const footer = computed(() => pluginFooterOf(browsing.value.info))
const meters = computed(() =>
  (footer.value?.meters ?? []).map((m) => ({
    label: oneLine(m.label),
    short: quotaShort(m),
    percent: Math.min(100, Math.max(0, m.percent)),
    tone: (m.tone === 'danger' || m.tone === 'warning' ? m.tone : '') as 'danger' | 'warning' | '',
    resetAt: m.resetAt,
  })),
)
const details = computed(() =>
  (footer.value?.details ?? []).map((d) => ({
    label: oneLine(d.label),
    value: oneLine(d.value),
    tone: (d.tone === 'danger' || d.tone === 'warning' ? d.tone : '') as 'danger' | 'warning' | '',
    resetAt: d.resetAt,
  })),
)
const present = computed(() => meters.value.length > 0 || details.value.length > 0)
const title = computed(() => oneLine((language.value === 'zh' && footer.value?.titleZh) || footer.value?.title || ''))
const shown = computed(() => (meters.value.length <= props.max ? meters.value : meters.value.slice(0, Math.max(0, props.max))))
const hidden = computed(() => meters.value.length - shown.value.length)
const { shown: open, enter, leave, tap, setOpen } = useHover(false, 200)
const now = useClock(30_000, workspaceNow, () => open.value)
watch(present, (p) => {
  if (!p) setOpen(true, false)
})

const colors = {
  danger: { stroke: 'stroke-danger', label: 'text-danger', text: 'text-danger', bar: 'bg-danger' },
  warning: { stroke: 'stroke-warning', label: 'text-warning', text: 'text-warning', bar: 'bg-warning' },
  '': { stroke: 'stroke-meter', label: 'text-muted', text: 'text-fg', bar: 'bg-meter' },
}
const pct = (v: number) => Math.round(v) + '%'
const summary = computed(
  () => title.value + ': ' + [...meters.value.map((m) => m.label + ' ' + pct(m.percent)), ...details.value.map((d) => (d.value ? d.label + ' ' + d.value : d.label))].join(', '),
)
const c = RING_SIZE / 2
</script>

<template>
  <div v-if="present" class="shrink-0" data-testid="plugin-footer" @mouseenter="enter(true)" @mouseleave="leave">
    <Popover :open="open" @update:open="setOpen(true, $event)" placement="top" align="end" width="16rem">
      <template #trigger>
        <button
          class="flex items-center gap-1 rounded-control p-0.5 hover:bg-hover"
          :class="open && 'bg-hover'"
          :aria-expanded="open"
          :aria-label="summary"
          @click="tap(true)"
        >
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
            <span class="relative max-w-[18px] overflow-hidden text-[9.5px] font-semibold leading-none tracking-tight" :class="colors[m.tone].label">{{
              m.short.slice(0, 3)
            }}</span>
          </span>
          <span
            v-if="hidden > 0"
            class="flex shrink-0 items-center justify-center rounded-full border-[2.5px] border-meter-track text-[9.5px] font-semibold leading-none text-muted"
            :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
            data-testid="plugin-meter-more"
            >+{{ hidden }}</span
          >
          <span
            v-if="!meters.length"
            class="flex shrink-0 items-center justify-center text-[11px] font-semibold leading-none text-muted"
            :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
            data-testid="plugin-footer-details-entry"
            aria-hidden="true"
            >…</span
          >
        </button>
      </template>
      <div class="p-3" data-testid="plugin-footer-detail">
        <h3 class="pb-2.5 text-caption font-semibold uppercase tracking-wider text-dim">{{ title }}</h3>
        <ul class="space-y-3">
          <li v-for="(m, i) in meters" :key="i" class="text-meta">
            <div class="flex items-baseline gap-2">
              <span class="min-w-0 flex-1 truncate text-fg">{{ m.label }}</span>
              <span class="font-mono font-medium tabular-nums" :class="colors[m.tone].text">{{ pct(m.percent) }}</span>
            </div>
            <div class="mt-1.5 h-1 overflow-hidden rounded-full bg-meter-track">
              <div class="h-full rounded-full" :class="colors[m.tone].bar" :style="{ width: m.percent + '%' }" />
            </div>
            <div v-if="quotaCountdown(m.resetAt, now)" class="mt-1 text-caption text-dim">
              {{ t('Resets in', '重置倒计时') }} <span class="font-mono tabular-nums">{{ quotaCountdown(m.resetAt, now) }}</span>
            </div>
          </li>
          <li v-for="(d, i) in details" :key="'d' + i" class="text-meta" data-testid="plugin-footer-detail-row" :data-tone="d.tone || 'ok'">
            <div class="flex items-baseline gap-2">
              <span class="min-w-0 flex-1 truncate text-fg" :title="d.label">{{ d.label }}</span>
              <span class="max-w-[45%] shrink-0 truncate font-mono font-medium tabular-nums" :class="colors[d.tone].text" :title="d.value">{{ d.value }}</span>
            </div>
            <div v-if="quotaCountdown(d.resetAt, now)" class="mt-1 text-caption text-dim">
              {{ t('Resets in', '重置倒计时') }} <span class="font-mono tabular-nums">{{ quotaCountdown(d.resetAt, now) }}</span>
            </div>
          </li>
        </ul>
      </div>
    </Popover>
  </div>
</template>
