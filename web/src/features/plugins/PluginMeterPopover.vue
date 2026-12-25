<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { language, t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import {
  detailPercent,
  formatQuotaValue,
  isBuiltinQuotaTitle,
  parseQuotaLabel,
  quotaCountdown,
  resolveQuotaTone,
  type QuotaTone,
} from '@/lib/quota'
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

const colors: Record<QuotaTone, { text: string; bar: string; emptyTrack: string }> = {
  danger: { text: 'text-danger', bar: 'bg-danger', emptyTrack: 'var(--mg-danger-soft)' },
  warning: { text: 'text-warning', bar: 'bg-warning', emptyTrack: 'var(--mg-warning-soft)' },
  ok: { text: 'text-fg', bar: 'bg-meter', emptyTrack: '' },
}

const rawHeading = computed(() => oneLine(props.title))
const builtinQuota = computed(() => isBuiltinQuotaTitle(rawHeading.value))
const heading = computed(() => (builtinQuota.value ? t('Remaining quota', '剩余额度') : rawHeading.value))

const meterRows = computed(() => props.meters.map(m => {
  const label = oneLine(m.label)
  const parsed = parseQuotaLabel(label, true)
  const percent = Math.min(100, Math.max(0, Number.isFinite(m.percent) ? m.percent : 0))
  return {
    kind: 'meter' as const,
    label,
    backend: parsed.backend,
    name: parsed.name,
    window: parsed.window,
    logo: typeof m.logo === 'string' && resolveBrandMark(m.logo) ? m.logo : '',
    percent,
    displayPercent: Math.round(percent) + '%',
    tone: resolveQuotaTone(percent, m.tone, builtinQuota.value),
    countdown: quotaCountdown(m.resetAt, now.value),
  }
}))

// Match detail rows (e.g. 5h windows) to a trusted brand logo from meters with the same backend + model name.
function inferDetailLogo(backend: string, name: string): string {
  const exact = meterRows.value.find(m => m.logo && m.backend === backend && m.name === name)
  if (exact) return exact.logo
  const byName = meterRows.value.find(m => m.logo && m.name === name)
  return byName?.logo ?? ''
}

const details = computed(() => {
  if (props.mode === 'none' || !Array.isArray(props.details)) return []
  return props.details.flatMap(d => {
    if (!d || typeof d.label !== 'string' || typeof d.value !== 'string') return []
    const label = oneLine(d.label)
    if (!label) return []
    const value = oneLine(d.value)
    const percent = detailPercent(value, d.spans)
    const parsed = parseQuotaLabel(label, percent !== null)
    const resolvedTone = percent !== null
      ? resolveQuotaTone(percent, d.tone, builtinQuota.value)
      : (d.tone === 'danger' || d.tone === 'warning' ? d.tone : 'ok')
    return [{
      ...d,
      kind: 'detail' as const,
      label,
      backend: parsed.backend,
      name: parsed.name,
      window: parsed.window,
      logo: percent !== null ? inferDetailLogo(parsed.backend, parsed.name) : '',
      value,
      displayValue: formatQuotaValue(value, d.spans),
      percent,
      displayPercent: percent !== null ? Math.round(percent) + '%' : value,
      tone: resolvedTone,
      countdown: quotaCountdown(d.resetAt, now.value),
    }]
  })
})

const quotaRows = computed(() => [
  ...meterRows.value,
  ...details.value.filter((d): d is typeof d & { percent: number } => d.percent !== null),
])
const valueDetails = computed(() => details.value.filter(d => d.percent === null))
const hasBars = computed(() => quotaRows.value.length > 0)
const hasCountdown = computed(() => quotaRows.value.some(r => r.countdown !== ''))

const resetLabel = (countdown: string) => t(`Resets in ${countdown}`, `${countdown} 后重置`)
const countdownWidthClass = computed(() => (language.value === 'zh' ? 'w-[4.75rem]' : 'w-[5.75rem]'))

const popoverWidth = computed(() => {
  if (!props.footer) return undefined
  if (narrow.value) return 'min(calc(100vw - 16px), 21rem)'
  return `${Math.min(336, Math.max(272, ui.sidebarWidth - 16))}px`
})

const summary = computed(() => {
  const items = [
    ...meterRows.value.map(m => m.label + ' ' + Math.round(m.percent) + '%'),
    ...details.value.map(d => d.value ? d.label + ' ' + d.value : d.label),
  ].join(', ')
  return rawHeading.value ? rawHeading.value + ': ' + items : items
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
          ? 'flex h-9 items-center gap-2 rounded-control px-1 max-md:h-10'
          : ['block w-full rounded-control hover:bg-hover max-md:min-h-11', open && 'bg-hover']"
        :aria-expanded="open" :aria-label="summary" :aria-controls="open ? id : undefined"
        @click="toggle" @keydown.tab="close"
      >
        <slot />
      </button>
      <div v-else-if="footer" role="img" :aria-label="summary" class="flex h-9 items-center gap-2 px-1 max-md:h-10"><slot /></div>
      <slot v-else />
    </template>
    <div
      :id="id" ref="detail" tabindex="-1" role="region" :aria-label="heading || undefined"
      class="flex max-h-[min(26rem,68dvh,calc(var(--mg-viewport-height)-1.5rem))] flex-col overflow-y-auto overscroll-contain focus-visible:-outline-offset-2 focus-visible:outline-accent"
      :class="!footer && 'w-[min(calc(100vw-1rem),20rem)]'"
      :data-testid="footer ? 'plugin-footer-detail' : 'plugin-meter-detail'"
      @mouseenter="hover" @mouseleave="exit" @keydown.tab="close"
    >
      <header
        v-if="heading"
        class="sticky top-0 z-10 flex items-center justify-between gap-2 bg-elevated/95 px-3.5 pb-1.5 pt-3 backdrop-blur-sm"
      >
        <h3 class="truncate text-meta font-semibold tracking-tight text-fg">{{ heading }}</h3>
      </header>

      <ul v-if="quotaRows.length" class="space-y-0.5 px-1.5 pb-2 pt-0.5">
        <li
          v-for="(row, i) in quotaRows" :key="row.kind + i"
          class="flex min-h-[45px] flex-col justify-center rounded-lg px-2 py-1 transition-colors hover:bg-hover/60"
          :data-testid="row.kind === 'meter'
            ? (footer ? 'plugin-footer-meter-row' : 'plugin-meter-row')
            : (footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row')"
          :data-tone="row.tone"
        >
          <div class="flex items-center gap-1.5 text-ui leading-tight">
            <span class="flex size-4 shrink-0 items-center justify-center text-muted" aria-hidden="true">
              <BrandIcon v-if="row.logo" :logo="row.logo" :size="15" />
              <Icon v-else name="gauge" :size="14" />
            </span>
            <span class="min-w-0 truncate font-semibold text-fg" :title="row.label">{{ row.name }}</span>
            <span v-if="row.window" class="shrink-0 text-caption font-normal text-dim" data-testid="quota-window">{{ row.window }}</span>
            <span
              v-if="row.backend"
              class="shrink-0 rounded bg-hover px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted"
              data-testid="quota-backend-tag"
            >{{ row.backend }}</span>
            <span class="ml-auto shrink-0 pl-2 text-right text-ui font-semibold tabular-nums" :class="colors[row.tone].text">{{ row.displayPercent }}</span>
          </div>
          <div class="mt-1.5 flex items-center gap-2.5">
            <div
              class="h-1 min-w-0 flex-1 overflow-hidden rounded-full bg-meter-track"
              :style="row.percent === 0 && colors[row.tone].emptyTrack ? { backgroundColor: colors[row.tone].emptyTrack } : undefined"
              aria-hidden="true"
            >
              <span
                v-if="row.percent > 0"
                class="block h-full min-w-[4px] rounded-full transition-[width] duration-300"
                :class="colors[row.tone].bar"
                :style="{ width: row.percent + '%' }"
              />
            </div>
            <span
              v-if="hasCountdown"
              class="shrink-0 whitespace-nowrap text-right text-caption leading-none tabular-nums text-dim"
              :class="countdownWidthClass"
              :title="row.countdown ? resetLabel(row.countdown) : undefined"
            >{{ row.countdown ? resetLabel(row.countdown) : '' }}</span>
          </div>
        </li>
      </ul>

      <ul
        v-if="valueDetails.length"
        class="space-y-1.5 px-3.5 py-2.5"
        :class="hasBars && 'sticky bottom-0 z-10 border-t border-line bg-elevated/95 backdrop-blur-sm'"
      >
        <li
          v-for="(d, i) in valueDetails" :key="'vd' + i"
          class="flex items-center gap-2 text-meta leading-snug"
          :data-testid="footer ? 'plugin-footer-detail-row' : 'plugin-meter-detail-row'"
          :data-tone="d.tone"
        >
          <span class="flex size-4 shrink-0 items-center justify-center text-muted" aria-hidden="true">
            <Icon name="coins" :size="14" />
          </span>
          <span class="flex min-w-0 flex-1 items-center gap-1.5">
            <span class="min-w-0 truncate font-medium text-fg" :title="d.label">{{ d.name }}</span>
            <span
              v-if="d.backend"
              class="shrink-0 rounded bg-hover px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted"
              data-testid="quota-backend-tag"
            >{{ d.backend }}</span>
          </span>
          <span class="flex shrink-0 items-center gap-2">
            <span
              v-if="d.countdown"
              class="whitespace-nowrap text-caption tabular-nums text-dim"
              :title="resetLabel(d.countdown)"
            >{{ resetLabel(d.countdown) }}</span>
            <span class="max-w-[10rem] truncate text-right font-semibold tabular-nums" :class="colors[d.tone].text" :title="d.displayValue">
              <PluginSpans :text="d.displayValue" :spans="d.spans" />
            </span>
          </span>
        </li>
      </ul>
    </div>
  </Popover>
</template>
