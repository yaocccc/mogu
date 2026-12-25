<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { quotaCountdown } from '@/lib/quota'
import type { PluginFooter, PluginFooterDetail, PluginMeter } from '@/protocol/types'
import { workspaceNow } from '@/stores/workspace'
import { BrandIcon, Popover, resolveBrandMark } from '@/ui'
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

const tone = (value?: string) => value === 'danger' || value === 'warning' ? value : 'ok'
const colors = {
  danger: { text: 'text-danger', bar: 'bg-danger' },
  warning: { text: 'text-warning', bar: 'bg-warning' },
  ok: { text: 'text-fg', bar: 'bg-meter' },
}
const meterRows = computed(() => props.meters.map(m => ({
  ...m,
  trustedLogo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : '',
  countdown: quotaCountdown(m.resetAt, now.value),
})))
const details = computed(() => {
  if (props.mode === 'none' || !Array.isArray(props.details)) return []
  return props.details.flatMap(d => {
    if (!d || typeof d.label !== 'string' || typeof d.value !== 'string') return []
    const label = oneLine(d.label)
    return label ? [{ ...d, label, value: oneLine(d.value), countdown: quotaCountdown(d.resetAt, now.value) }] : []
  })
})
const summary = computed(() => props.title + ': ' + [
  ...props.meters.map(m => m.label + ' ' + Math.round(m.percent) + '%'),
  ...details.value.map(d => d.value ? d.label + ' ' + d.value : d.label),
].join(', '))
</script>

<template>
  <Popover
    :open="open" :placement="footer ? 'top' : 'bottom'" :align="footer ? 'end' : 'start'" width="16rem"
    @update:open="close" @mouseenter="hover" @mouseleave="exit"
  >
    <template #trigger>
      <button
        v-if="mode !== 'none'" ref="trigger" type="button"
        class="touch-manipulation rounded-control text-left focus-visible:outline-2 focus-visible:outline-accent"
        :class="footer
          ? 'flex items-center gap-1 p-0.5 max-md:min-h-10'
          : ['block w-full hover:bg-hover max-md:min-h-11', open && 'bg-hover']"
        :aria-expanded="open" :aria-label="summary" :aria-controls="open ? id : undefined"
        @click="toggle" @keydown.tab="close"
      >
        <slot />
      </button>
      <div v-else-if="footer" role="img" :aria-label="summary" class="flex items-center gap-1 p-0.5"><slot /></div>
      <slot v-else />
    </template>
    <div
      :id="id" ref="detail" tabindex="-1" role="region" :aria-label="title"
      class="max-h-[min(70dvh,calc(var(--mg-viewport-height)-1.5rem))] overflow-y-auto overscroll-contain p-3 [overflow-wrap:anywhere] focus-visible:-outline-offset-2 focus-visible:outline-accent"
      :data-testid="footer ? 'plugin-footer-detail' : 'plugin-meter-detail'"
      @mouseenter="hover" @mouseleave="exit" @keydown.tab="close"
    >
      <h3 class="pb-2.5 text-caption font-semibold uppercase tracking-wider text-dim">{{ title }}</h3>
      <ul class="space-y-3">
        <li v-for="(m, i) in meterRows" :key="i" class="text-meta">
          <div class="flex items-center gap-2">
            <BrandIcon v-if="m.trustedLogo" :logo="m.trustedLogo" :size="14" class="text-muted" />
            <span class="min-w-0 flex-1 text-fg">{{ m.label }}</span>
            <span class="font-mono font-medium tabular-nums" :class="colors[tone(m.tone)].text">{{ Math.round(m.percent) }}%</span>
          </div>
          <div class="mt-1.5 h-1 overflow-hidden rounded-full bg-meter-track">
            <div class="h-full rounded-full" :class="colors[tone(m.tone)].bar" :style="{ width: m.percent + '%' }" />
          </div>
          <div v-if="m.countdown" class="mt-1 text-caption text-dim">
            {{ t('Resets in', '重置倒计时') }} <span class="font-mono tabular-nums">{{ m.countdown }}</span>
          </div>
        </li>
        <li
          v-for="(d, i) in details" :key="'d' + i" class="text-meta"
          :data-testid="footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row'" :data-tone="tone(d.tone)"
        >
          <div class="flex items-baseline gap-2">
            <span class="min-w-0 flex-1 text-fg" :title="d.label">{{ d.label }}</span>
            <span class="max-w-[45%] shrink-0 font-mono font-medium tabular-nums" :class="colors[tone(d.tone)].text" :title="d.value">
              <PluginSpans :text="d.value" :spans="d.spans" />
            </span>
          </div>
          <div v-if="d.countdown" class="mt-1 text-caption text-dim">
            {{ t('Resets in', '重置倒计时') }} <span class="font-mono tabular-nums">{{ d.countdown }}</span>
          </div>
        </li>
      </ul>
    </div>
  </Popover>
</template>
