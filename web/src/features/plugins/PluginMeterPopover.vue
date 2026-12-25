<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { detailPercent, quotaCountdown, splitQuotaLabel } from '@/lib/quota'
import type { PluginFooter, PluginFooterDetail, PluginMeter } from '@/protocol/types'
import { ui } from '@/stores/ui'
import { workspaceNow } from '@/stores/workspace'
import { BrandIcon, Icon, Popover, resolveBrandMark } from '@/ui'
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
  danger: { text: 'text-danger', bar: 'bg-danger', icon: 'text-danger', emptyTrack: 'var(--mg-danger-soft)' },
  warning: { text: 'text-warning', bar: 'bg-warning', icon: 'text-warning', emptyTrack: 'var(--mg-warning-soft)' },
  ok: { text: 'text-fg', bar: 'bg-meter', icon: 'text-muted', emptyTrack: '' },
}

const meterRows = computed(() => props.meters.map(m => {
  const label = oneLine(m.label)
  const { prefix, name } = splitQuotaLabel(label)
  return {
    label,
    prefix,
    name,
    logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : '',
    percent: Math.min(100, Math.max(0, Number.isFinite(m.percent) ? m.percent : 0)),
    tone: tone(m.tone),
    countdown: quotaCountdown(m.resetAt, now.value),
  }
}))
const hasMeterLogos = computed(() => meterRows.value.some(m => !!m.logo))

const details = computed(() => {
  if (props.mode === 'none' || !Array.isArray(props.details)) return []
  return props.details.flatMap(d => {
    if (!d || typeof d.label !== 'string' || typeof d.value !== 'string') return []
    const label = oneLine(d.label)
    if (!label) return []
    const value = oneLine(d.value)
    const { prefix, name } = splitQuotaLabel(label)
    return [{
      ...d,
      label,
      prefix,
      name,
      value,
      percent: detailPercent(value, d.spans),
      tone: tone(d.tone),
      countdown: quotaCountdown(d.resetAt, now.value),
    }]
  })
})
const percentDetails = computed(() => details.value.filter((d): d is typeof d & { percent: number } => d.percent !== null))
const valueDetails = computed(() => details.value.filter(d => d.percent === null))
const hasBars = computed(() => meterRows.value.length > 0 || percentDetails.value.length > 0)

const popoverWidth = computed(() => {
  if (!props.footer) return undefined
  if (narrow.value) return 'min(calc(100vw - 16px), 21rem)'
  return `${Math.min(336, Math.max(272, ui.sidebarWidth - 16))}px`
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
    :width="popoverWidth" :gap="footer ? 8 : 6" panel-class="!overflow-hidden"
    @update:open="close" @mouseenter="hover" @mouseleave="exit"
  >
    <template #trigger>
      <button
        v-if="mode !== 'none'" ref="trigger" type="button"
        class="group/quota touch-manipulation text-left transition-colors focus-visible:outline-2 focus-visible:outline-accent"
        :class="footer
          ? ['flex h-9 items-center gap-2 rounded-lg px-2 hover:bg-hover max-md:h-10', open && 'bg-hover']
          : ['block w-full rounded-control hover:bg-hover max-md:min-h-11', open && 'bg-hover']"
        :aria-expanded="open" :aria-label="summary" :aria-controls="open ? id : undefined"
        @click="toggle" @keydown.tab="close"
      >
        <slot />
      </button>
      <div v-else-if="footer" role="img" :aria-label="summary" class="flex h-9 items-center gap-2 px-2 max-md:h-10"><slot /></div>
      <slot v-else />
    </template>
    <div
      :id="id" ref="detail" tabindex="-1" role="region" :aria-label="heading || undefined"
      class="flex max-h-[min(68dvh,calc(var(--mg-viewport-height)-1.5rem))] flex-col overflow-y-auto overscroll-contain focus-visible:-outline-offset-2 focus-visible:outline-accent"
      :class="!footer && 'w-[min(calc(100vw-1rem),20rem)]'"
      :data-testid="footer ? 'plugin-footer-detail' : 'plugin-meter-detail'"
      @mouseenter="hover" @mouseleave="exit" @keydown.tab="close"
    >
      <header
        v-if="heading"
        class="sticky top-0 z-10 flex items-center justify-between gap-2 border-b border-line/80 bg-elevated/95 px-3.5 py-2.5 backdrop-blur-sm"
      >
        <div class="flex min-w-0 items-center gap-1.5">
          <Icon name="gauge" :size="13" class="shrink-0 text-muted" aria-hidden="true" />
          <h3 class="truncate text-caption font-semibold uppercase tracking-wider text-muted">{{ heading }}</h3>
        </div>
        <span v-if="hasBars" class="shrink-0 text-caption text-dim">{{ t('Remaining', '剩余') }}</span>
      </header>

      <ul v-if="meterRows.length" class="space-y-0.5 p-1.5">
        <li
          v-for="(m, i) in meterRows" :key="i"
          class="rounded-lg px-2 py-1.5 transition-colors hover:bg-hover/60"
          :data-testid="footer ? 'plugin-footer-meter-row' : 'plugin-meter-row'"
          :data-tone="m.tone"
        >
          <div class="flex items-center gap-2 text-ui leading-snug">
            <span v-if="hasMeterLogos" class="flex size-4 shrink-0 items-center justify-center" :class="colors[m.tone].icon" aria-hidden="true">
              <BrandIcon v-if="m.logo" :logo="m.logo" :size="14" />
              <Icon v-else name="gauge" :size="13" class="text-dim" />
            </span>
            <span class="min-w-0 flex-1 truncate" :title="m.label">
              <template v-if="m.prefix"><span class="font-normal text-muted">{{ m.prefix }}</span><span class="text-dim/70"> · </span></template><span class="font-medium text-fg">{{ m.name }}</span>
            </span>
            <span
              v-if="m.countdown"
              class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-caption tabular-nums text-dim"
              :title="t('Resets in', '重置倒计时') + ' ' + m.countdown"
            >
              <Icon name="clock" :size="11" class="shrink-0 opacity-80" aria-hidden="true" />
              <span>{{ m.countdown }}</span>
            </span>
            <span class="min-w-[2.4rem] shrink-0 text-right text-ui font-semibold tabular-nums" :class="colors[m.tone].text">{{ Math.round(m.percent) }}%</span>
          </div>
          <div
            class="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-meter-track"
            :style="m.percent === 0 && colors[m.tone].emptyTrack ? { backgroundColor: colors[m.tone].emptyTrack } : undefined"
            aria-hidden="true"
          >
            <span
              v-if="m.percent > 0"
              class="block h-full min-w-[4px] rounded-full transition-[width] duration-300"
              :class="colors[m.tone].bar"
              :style="{ width: m.percent + '%' }"
            />
          </div>
        </li>
      </ul>

      <ul
        v-if="percentDetails.length"
        class="space-y-0.5 p-1.5"
        :class="meterRows.length > 0 && 'border-t border-line/70'"
      >
        <li
          v-for="(d, i) in percentDetails" :key="'pd' + i"
          class="rounded-lg px-2 py-1.5 transition-colors hover:bg-hover/60"
          :data-testid="footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row'"
          :data-tone="d.tone"
        >
          <div class="flex items-center gap-2 text-meta leading-snug">
            <span class="min-w-0 flex-1 truncate" :title="d.label">
              <template v-if="d.prefix"><span class="font-normal text-dim">{{ d.prefix }}</span><span class="text-dim/60"> · </span></template><span class="text-muted">{{ d.name }}</span>
            </span>
            <span
              v-if="d.countdown"
              class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-caption tabular-nums text-dim"
              :title="t('Resets in', '重置倒计时') + ' ' + d.countdown"
            >
              <Icon name="clock" :size="11" class="shrink-0 opacity-80" aria-hidden="true" />
              <span>{{ d.countdown }}</span>
            </span>
            <span class="min-w-[2.4rem] shrink-0 text-right font-semibold tabular-nums" :class="colors[d.tone].text" :title="d.value">
              <PluginSpans :text="d.value" :spans="d.spans" />
            </span>
          </div>
          <div
            class="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-meter-track"
            :style="d.percent === 0 && colors[d.tone].emptyTrack ? { backgroundColor: colors[d.tone].emptyTrack } : undefined"
            aria-hidden="true"
          >
            <span
              v-if="d.percent > 0"
              class="block h-full min-w-[4px] rounded-full transition-[width] duration-300"
              :class="colors[d.tone].bar"
              :style="{ width: d.percent + '%' }"
            />
          </div>
        </li>
      </ul>

      <ul
        v-if="valueDetails.length"
        class="space-y-1.5 px-3.5 py-2.5"
        :class="hasBars && 'border-t border-line bg-panel/60'"
      >
        <li
          v-for="(d, i) in valueDetails" :key="'vd' + i"
          class="flex items-center justify-between gap-3 text-meta leading-snug"
          :data-testid="footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row'"
          :data-tone="d.tone"
        >
          <span class="min-w-0 flex-1 truncate" :title="d.label">
            <template v-if="d.prefix"><span class="text-dim">{{ d.prefix }}</span><span class="text-dim/60"> · </span></template><span :class="hasBars ? 'text-muted' : 'font-medium text-fg'">{{ d.name }}</span>
          </span>
          <span class="flex shrink-0 items-center gap-2">
            <span
              v-if="d.countdown"
              class="inline-flex items-center gap-1 whitespace-nowrap text-caption tabular-nums text-dim"
              :title="t('Resets in', '重置倒计时') + ' ' + d.countdown"
            >
              <Icon name="clock" :size="11" class="shrink-0 opacity-80" aria-hidden="true" />
              <span>{{ d.countdown }}</span>
            </span>
            <span class="max-w-[10rem] truncate text-right font-medium tabular-nums" :class="colors[d.tone].text" :title="d.value">
              <PluginSpans :text="d.value" :spans="d.spans" />
            </span>
          </span>
        </li>
      </ul>
    </div>
  </Popover>
</template>
