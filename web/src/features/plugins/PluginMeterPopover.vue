<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { detailPercent, quotaCountdown } from '@/lib/quota'
import type { PluginFooter, PluginFooterDetail, PluginMeter } from '@/protocol/types'
import { workspaceNow } from '@/stores/workspace'
import { Popover } from '@/ui'
import { useClock, useHover } from '@/ui/timing'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<{
  title: string
  meters: PluginMeter[]
  details?: PluginFooterDetail[]
  mode: NonNullable<PluginFooter['popover']>
  footer?: boolean
  now?: number
}>()

const id = useId()
const trigger = ref<HTMLButtonElement>()
const detail = ref<HTMLElement>()
const { shown: open, enter, leave, tap, setOpen } = useHover(false, 200)
const clock = useClock(30_000, () => props.now ?? workspaceNow(), () => !!props.footer && open.value)
const now = computed(() => props.now ?? clock.value)

// Allow crossing the gap to the teleported panel to scroll without pinning.
let timer: ReturnType<typeof setTimeout> | undefined
function hover() {
  clearTimeout(timer)
  if (props.mode === 'hover' && !open.value) enter(true)
}
function exit() {
  if (!open.value) leave()
  else if (props.mode === 'hover') timer = setTimeout(leave, 120)
}
function close() {
  clearTimeout(timer)
  leave()
  setOpen(true, false)
  if (detail.value === document.activeElement) trigger.value?.focus({ preventScroll: true })
}
watch(() => props.mode, close)
onBeforeUnmount(() => clearTimeout(timer))

async function toggle(event: MouseEvent) {
  tap(true)
  if (open.value && event.detail === 0) {
    await nextTick()
    detail.value?.focus({ preventScroll: true })
  }
}

const tone = (value?: string): 'danger' | 'warning' | 'ok' => value === 'danger' || value === 'warning' ? value : 'ok'
const colors = {
  danger: { text: 'text-danger', bar: 'bg-danger', dot: 'bg-danger' },
  warning: { text: 'text-warning', bar: 'bg-warning', dot: 'bg-warning' },
  ok: { text: 'text-fg', bar: 'bg-meter', dot: 'bg-meter' },
}
const detailDot = {
  danger: 'bg-danger',
  warning: 'bg-warning',
  ok: 'bg-muted',
}
const meterRows = computed(() => props.meters.map(m => ({
  label: oneLine(m.label),
  percent: Math.min(100, Math.max(0, Number.isFinite(m.percent) ? m.percent : 0)),
  tone: tone(m.tone),
  countdown: quotaCountdown(m.resetAt, now.value),
})))
const details = computed(() => {
  if (props.mode === 'none' || !Array.isArray(props.details)) return []
  return props.details.flatMap(d => {
    if (!d || typeof d.label !== 'string' || typeof d.value !== 'string') return []
    const label = oneLine(d.label)
    if (!label) return []
    const value = oneLine(d.value)
    return [{
      ...d,
      label,
      value,
      percent: detailPercent(value, d.spans),
      tone: tone(d.tone),
      countdown: quotaCountdown(d.resetAt, now.value),
    }]
  })
})
const hasBars = computed(() => meterRows.value.length > 0 || details.value.some(d => d.percent !== null))
const hasCountdown = computed(() => meterRows.value.some(m => m.countdown !== '') || details.value.some(d => d.countdown !== ''))
const gridCols = computed(() => {
  if (hasBars.value && hasCountdown.value) return 'grid-cols-[minmax(0,1fr)_auto_auto_auto]'
  if (hasBars.value || hasCountdown.value) return 'grid-cols-[minmax(0,1fr)_auto_auto]'
  return 'grid-cols-[minmax(0,1fr)_auto]'
})
const heading = computed(() => oneLine(props.title))
const summary = computed(() => {
  const items = [
    ...meterRows.value.map(m => m.label + ' ' + Math.round(m.percent) + '%'),
    ...details.value.map(d => d.value ? d.label + ' ' + d.value : d.label),
  ].join(', ')
  return heading.value ? heading.value + ': ' + items : items
})
</script>

<template>
  <Popover
    :open="open" :placement="footer ? 'top' : 'bottom'" :align="footer ? 'end' : 'start'"
    @update:open="close" @mouseenter="hover" @mouseleave="exit"
  >
    <template #trigger>
      <button
        v-if="mode !== 'none'" ref="trigger" type="button"
        class="touch-manipulation rounded-control text-left focus-visible:outline-2 focus-visible:outline-accent"
        :class="footer
          ? 'flex h-9 items-center gap-1 px-1 max-md:h-10'
          : ['block w-full hover:bg-hover max-md:min-h-11', open && 'bg-hover']"
        :aria-expanded="open" :aria-label="summary" :aria-controls="open ? id : undefined"
        @click="toggle" @keydown.tab="close"
      >
        <slot />
      </button>
      <div v-else-if="footer" role="img" :aria-label="summary" class="flex h-9 items-center gap-1 px-1 max-md:h-10"><slot /></div>
      <slot v-else />
    </template>
    <div
      :id="id" ref="detail" tabindex="-1" role="region" :aria-label="heading || undefined"
      class="min-w-[15rem] max-h-[min(70dvh,calc(var(--mg-viewport-height)-1.5rem))] overflow-y-auto overscroll-contain px-3.5 py-2.5 focus-visible:-outline-offset-2 focus-visible:outline-accent"
      :data-testid="footer ? 'plugin-footer-detail' : 'plugin-meter-detail'"
      @mouseenter="hover" @mouseleave="exit" @keydown.tab="close"
    >
      <h3 v-if="heading" class="truncate pb-2 text-caption font-semibold uppercase tracking-wider text-dim">{{ heading }}</h3>
      <ul class="grid gap-x-3 gap-y-2 max-md:gap-x-2" :class="gridCols">
        <li
          v-for="(m, i) in meterRows" :key="i"
          class="col-span-full grid grid-cols-subgrid items-center text-ui leading-snug"
          :data-testid="footer ? 'plugin-footer-meter-row' : 'plugin-meter-row'"
          :data-tone="m.tone"
        >
          <span class="flex min-w-0 items-center gap-2">
            <span class="size-2 shrink-0 rounded-full" :class="colors[m.tone].dot" aria-hidden="true" />
            <span class="min-w-0 truncate text-fg" :title="m.label">{{ m.label }}</span>
          </span>
          <span class="block h-1.5 w-[4.75rem] overflow-hidden rounded-full bg-meter-track max-md:w-14" aria-hidden="true">
            <span
              v-if="m.percent > 0"
              class="block h-full min-w-[4px] rounded-full"
              :class="colors[m.tone].bar"
              :style="{ width: m.percent + '%' }"
            />
          </span>
          <span class="text-right font-medium tabular-nums" :class="colors[m.tone].text">{{ Math.round(m.percent) }}%</span>
          <span
            v-if="hasCountdown"
            class="whitespace-nowrap text-right text-meta tabular-nums text-dim"
            :title="m.countdown ? t('Resets in', '重置倒计时') + ' ' + m.countdown : undefined"
          >{{ m.countdown }}</span>
        </li>
        <li
          v-for="(d, i) in details" :key="'d' + i"
          class="col-span-full grid grid-cols-subgrid items-center text-ui leading-snug"
          :data-testid="footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row'"
          :data-tone="d.tone"
        >
          <span class="flex min-w-0 items-center gap-2">
            <span
              class="size-2 shrink-0 rounded-full"
              :class="d.percent !== null ? colors[d.tone].dot : detailDot[d.tone]"
              aria-hidden="true"
            />
            <span class="min-w-0 truncate text-fg" :title="d.label">{{ d.label }}</span>
          </span>
          <template v-if="d.percent !== null">
            <span class="block h-1.5 w-[4.75rem] overflow-hidden rounded-full bg-meter-track max-md:w-14" aria-hidden="true">
              <span
                v-if="d.percent > 0"
                class="block h-full min-w-[4px] rounded-full"
                :class="colors[d.tone].bar"
                :style="{ width: d.percent + '%' }"
              />
            </span>
            <span class="text-right font-medium tabular-nums" :class="colors[d.tone].text" :title="d.value">
              <PluginSpans :text="d.value" :spans="d.spans" />
            </span>
            <span
              v-if="hasCountdown"
              class="whitespace-nowrap text-right text-meta tabular-nums text-dim"
              :title="d.countdown ? t('Resets in', '重置倒计时') + ' ' + d.countdown : undefined"
            >{{ d.countdown }}</span>
          </template>
          <template v-else>
            <span
              class="min-w-0 truncate text-right font-medium tabular-nums"
              :class="[
                colors[d.tone].text,
                hasBars && hasCountdown && !d.countdown ? 'col-span-3 max-w-full'
                  : (hasBars || (hasCountdown && !d.countdown)) ? 'col-span-2 max-w-full'
                  : 'max-w-[10rem]',
              ]"
              :title="d.value"
            >
              <PluginSpans :text="d.value" :spans="d.spans" />
            </span>
            <span
              v-if="hasCountdown && d.countdown"
              class="whitespace-nowrap text-right text-meta tabular-nums text-dim"
              :title="t('Resets in', '重置倒计时') + ' ' + d.countdown"
            >{{ d.countdown }}</span>
          </template>
        </li>
      </ul>
    </div>
  </Popover>
</template>
