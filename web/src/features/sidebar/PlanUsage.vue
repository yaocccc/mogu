<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { daemon, daemonNow } from '@/stores/daemon'
import { t } from '@/lib/i18n'
import { Popover } from '@/ui'
import { knownQuotas, quotaCountdown, quotaTone } from '@/lib/quota'
import { RING_RADIUS, RING_SIZE, ringDash } from './history'

/**
 * Plan usage of the daemon host's logins, at the right of the sidebar
 * footer: one ring per plan, its short name inside the ring, the stroke
 * showing the remaining share. Plans whose share is unknown are left out;
 * without any the block is hidden. When the footer is narrow, the plans
 * that do not fit collapse into one "+N" ring. Hover (about 200 ms) or tap
 * shows the details of every plan: full name, share, a thin bar and the
 * reset countdown on the daemon's clock (left out when unknown). The rings
 * are quiet (the neutral meter color) until a plan runs low: warning at 25%
 * left or less, danger at 10% or less.
 */
const props = withDefaults(defineProps<{ max?: number }>(), { max: 6 })
const quotas = computed(() => knownQuotas(daemon.usage))
const shown = computed(() => (quotas.value.length <= props.max ? quotas.value : quotas.value.slice(0, Math.max(0, props.max))))
const hidden = computed(() => quotas.value.length - shown.value.length)
const open = ref(false)
const pinned = ref(false)
const now = ref(daemonNow())
let hover: ReturnType<typeof setTimeout> | undefined
let tick: ReturnType<typeof setInterval> | undefined

watch(open, (o) => {
  clearInterval(tick)
  if (!o) {
    pinned.value = false
    return
  }
  now.value = daemonNow()
  tick = setInterval(() => (now.value = daemonNow()), 30_000)
})
watch(quotas, (q) => {
  if (!q.length) open.value = false
})
onBeforeUnmount(() => {
  clearTimeout(hover)
  clearInterval(tick)
})

function enter() {
  clearTimeout(hover)
  hover = setTimeout(() => (open.value = true), 200)
}
function leave() {
  clearTimeout(hover)
  if (!pinned.value) open.value = false
}
function tap() {
  clearTimeout(hover)
  pinned.value = !(open.value && pinned.value)
  open.value = pinned.value
}

function stroke(remaining: number): string {
  const l = quotaTone(remaining)
  return l === 'danger' ? 'stroke-danger' : l === 'warning' ? 'stroke-warning' : 'stroke-meter'
}
function tone(remaining: number): string {
  const l = quotaTone(remaining)
  return l === 'danger' ? 'text-danger' : l === 'warning' ? 'text-warning' : 'text-fg'
}
function label(remaining: number): string {
  const l = quotaTone(remaining)
  return l === 'danger' ? 'text-danger' : l === 'warning' ? 'text-warning' : 'text-muted'
}
function bar(remaining: number): string {
  const l = quotaTone(remaining)
  return l === 'danger' ? 'bg-danger' : l === 'warning' ? 'bg-warning' : 'bg-meter'
}
const pct = (v: number) => Math.round(v) + '%'
const summary = computed(() => t('Plan usage', '套餐用量') + ': ' + quotas.value.map((q) => q.label + ' ' + pct(q.remaining)).join(', '))
const c = RING_SIZE / 2
</script>

<template>
  <div v-if="quotas.length" class="shrink-0" data-testid="plan-usage" @mouseenter="enter" @mouseleave="leave">
    <Popover v-model:open="open" placement="top" align="end" width="16rem">
      <template #trigger>
        <button
          class="flex items-center gap-1 rounded-control p-0.5 hover:bg-hover"
          :class="open && 'bg-hover'"
          :aria-expanded="open"
          :aria-label="summary"
          @click="tap"
        >
          <span
            v-for="q in shown"
            :key="q.label"
            class="relative flex shrink-0 items-center justify-center"
            :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
            data-testid="plan-ring"
            :data-tone="quotaTone(q.remaining) || 'ok'"
          >
            <svg :viewBox="`0 0 ${RING_SIZE} ${RING_SIZE}`" class="absolute inset-0 h-full w-full -rotate-90" aria-hidden="true">
              <circle :cx="c" :cy="c" :r="RING_RADIUS" fill="none" class="stroke-meter-track" stroke-width="2.5" />
              <circle
                v-if="q.remaining >= 0.5"
                :cx="c"
                :cy="c"
                :r="RING_RADIUS"
                fill="none"
                stroke-width="2.5"
                stroke-linecap="round"
                :class="stroke(q.remaining)"
                :stroke-dasharray="ringDash(q.remaining).length"
                :stroke-dashoffset="ringDash(q.remaining).offset"
                data-testid="plan-ring-value"
              />
            </svg>
            <span class="relative max-w-[18px] overflow-hidden text-[9.5px] font-semibold leading-none tracking-tight" :class="label(q.remaining)">{{
              q.short.slice(0, 3)
            }}</span>
          </span>
          <span
            v-if="hidden > 0"
            class="flex shrink-0 items-center justify-center rounded-full border-[2.5px] border-meter-track text-[9.5px] font-semibold leading-none text-muted"
            :style="{ width: RING_SIZE + 'px', height: RING_SIZE + 'px' }"
            data-testid="plan-ring-more"
            >+{{ hidden }}</span
          >
        </button>
      </template>
      <div class="p-3" data-testid="plan-usage-detail">
        <h3 class="pb-2.5 text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Plan usage · remaining', '套餐用量 · 剩余') }}</h3>
        <ul class="space-y-3">
          <li v-for="q in quotas" :key="q.label" class="text-meta">
            <div class="flex items-baseline gap-2">
              <span class="min-w-0 flex-1 truncate text-fg">{{ q.label }}</span>
              <span class="font-mono font-medium tabular-nums" :class="tone(q.remaining)">{{ pct(q.remaining) }}</span>
            </div>
            <div class="mt-1.5 h-1 overflow-hidden rounded-full bg-meter-track">
              <div class="h-full rounded-full" :class="bar(q.remaining)" :style="{ width: q.remaining + '%' }" />
            </div>
            <div v-if="quotaCountdown(q.resetAt, now)" class="mt-1 text-caption text-dim">
              {{ t('Resets in', '重置倒计时') }} <span class="font-mono tabular-nums">{{ quotaCountdown(q.resetAt, now) }}</span>
            </div>
          </li>
        </ul>
      </div>
    </Popover>
  </div>
</template>
