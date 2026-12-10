<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useSettingsPreview } from '@/ext'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'
import {
  dashPrefs,
  defaultWelcome,
  dropIndex,
  moveWidget,
  placeWidget,
  resetDashboardPrefs,
  restorePrefs,
  setWelcome,
  snapshotPrefs,
  toggleWidget,
  widgetName,
  type WidgetId,
} from './layout'

/**
 * Settings section: which dashboard widgets show, their order and the
 * welcome heading. Changes preview at once; Cancel in the settings dialog
 * restores what was there when it opened.
 *
 * Order: drag a row by its grip (pointer events, so mouse, pen and touch
 * alike); the row lifts, the others make room and it drops where released.
 * Near the top or bottom of the scrolling settings pane the pane scrolls;
 * Esc cancels the drag. Keyboard: on the grip, Alt/Ctrl+↑↓ move a row, or
 * Space/Enter picks it up, ↑↓ move it, Space/Enter drops and Esc puts it
 * back. The up/down buttons stay too.
 */
const settings = useSettingsPreview()
const before = snapshotPrefs()
settings?.onCancel(() => restorePrefs(before))

const layout = computed(() => dashPrefs.layout)
const custom = ref(dashPrefs.welcome !== null)
const text = computed({
  get: () => dashPrefs.welcome ?? '',
  set: (v: string) => setWelcome(v),
})
function useDefault() {
  custom.value = false
  setWelcome(null)
}
function writeOwn() {
  custom.value = true
  if (dashPrefs.welcome === null) setWelcome(defaultWelcome())
}
function reset() {
  resetDashboardPrefs()
  custom.value = false
}

// ---- announcements (aria-live) ----
const status = ref('')
function announce(id: WidgetId, extra = '') {
  const i = dashPrefs.layout.findIndex((w) => w.id === id)
  status.value = widgetName(id) + ': ' + t(`position ${i + 1} of ${dashPrefs.layout.length}`, `第 ${i + 1} 位，共 ${dashPrefs.layout.length} 项`) + extra
}

// ---- pointer drag ----
interface Drag {
  id: WidgetId
  from: number
  to: number
  pointer: number
  startY: number
  lastY: number
  startScroll: number
  heights: number[]
  tops: number[]
  pane: HTMLElement | null
  handle: HTMLElement
}
const list = ref<HTMLElement | null>(null)
const drag = ref<Drag | null>(null)
const dy = ref(0)
let frame = 0

function scrollPane(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement; p; p = p.parentElement) {
    const o = getComputedStyle(p).overflowY
    if ((o === 'auto' || o === 'scroll') && p.scrollHeight > p.clientHeight) return p
  }
  return null
}

function start(e: PointerEvent, id: WidgetId, i: number) {
  if (drag.value || e.button !== 0 || e.shiftKey) return
  const rows = [...(list.value?.querySelectorAll<HTMLElement>('[data-widget]') ?? [])]
  if (rows.length !== dashPrefs.layout.length) return
  e.preventDefault()
  const handle = e.currentTarget as HTMLElement
  handle.setPointerCapture?.(e.pointerId)
  const top0 = rows[0].getBoundingClientRect().top
  const pane = scrollPane(list.value)
  drag.value = {
    id,
    from: i,
    to: i,
    pointer: e.pointerId,
    startY: e.clientY,
    lastY: e.clientY,
    startScroll: pane?.scrollTop ?? 0,
    heights: rows.map((r) => r.getBoundingClientRect().height),
    tops: rows.map((r) => r.getBoundingClientRect().top - top0),
    pane,
    handle,
  }
  dy.value = 0
  frame = requestAnimationFrame(tick)
}

function update() {
  const d = drag.value
  if (!d) return
  const scrolled = (d.pane?.scrollTop ?? 0) - d.startScroll
  const total = d.tops[d.tops.length - 1] + d.heights[d.heights.length - 1]
  const own = d.tops[d.from]
  // Keep the row about within the list; half a row of slack lets it pass
  // the first or last row's middle.
  const slack = d.heights[d.from] / 2 + 2
  dy.value = Math.max(-own - slack, Math.min(total - own - d.heights[d.from] + slack, d.lastY - d.startY + scrolled))
  d.to = dropIndex(d.heights, d.from, own + d.heights[d.from] / 2 + dy.value)
}

/** tick scrolls the settings pane while the pointer is near its edges. */
function tick() {
  const d = drag.value
  if (!d) return
  if (d.pane) {
    const r = d.pane.getBoundingClientRect()
    const edge = 40
    // Only toward where the row is being moved, so grabbing a row that
    // already sits near an edge does not scroll by itself.
    const moved = d.lastY - d.startY
    let v = 0
    if (moved < -8 && d.lastY < r.top + edge) v = -Math.ceil((r.top + edge - d.lastY) / 4)
    else if (moved > 8 && d.lastY > r.bottom - edge) v = Math.ceil((d.lastY - (r.bottom - edge)) / 4)
    if (v) {
      const was = d.pane.scrollTop
      d.pane.scrollTop = was + Math.max(-12, Math.min(12, v))
      if (d.pane.scrollTop !== was) update()
    }
  }
  frame = requestAnimationFrame(tick)
}

function move(e: PointerEvent) {
  const d = drag.value
  if (!d || e.pointerId !== d.pointer) return
  e.preventDefault()
  d.lastY = e.clientY
  update()
}

function finish(commit: boolean) {
  const d = drag.value
  if (!d) return
  cancelAnimationFrame(frame)
  try {
    d.handle.releasePointerCapture?.(d.pointer)
  } catch {
    // already released
  }
  drag.value = null
  dy.value = 0
  if (commit && d.to !== d.from) {
    placeWidget(d.id, d.to)
    announce(d.id, t(' · moved', ' · 已移动'))
  } else if (!commit) status.value = t('Move cancelled', '已取消移动')
}

function end(e: PointerEvent) {
  const d = drag.value
  if (!d || e.pointerId !== d.pointer) return
  // The last moves may be coalesced into the release: land where it ends.
  if (e.type === 'pointerup') {
    d.lastY = e.clientY
    update()
  }
  finish(e.type === 'pointerup')
}

/**
 * Esc during a pointer drag or a keyboard pick-up ends only that, not the
 * settings dialog. The dialog's own Esc listener sits on window in the
 * capture phase too; this one is added while the section mounts, which in
 * Vue is before the dialog's, so it runs first and stops the event.
 */
function onEscape(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (drag.value) {
    e.preventDefault()
    e.stopImmediatePropagation()
    finish(false)
  } else if (lifted.value) {
    e.preventDefault()
    e.stopImmediatePropagation()
    const { id, from } = lifted.value
    placeWidget(id, from)
    lifted.value = null
    status.value = t('Move cancelled', '已取消移动')
    void focusGrip(id)
  }
}
onMounted(() => window.addEventListener('keydown', onEscape, true))
onBeforeUnmount(() => window.removeEventListener('keydown', onEscape, true))

onBeforeUnmount(() => finish(false))

/** Visual offset of row i while another row is dragged. */
function shift(i: number): number {
  const d = drag.value
  if (!d || i === d.from) return 0
  const h = d.heights[d.from]
  if (d.from < d.to && i > d.from && i <= d.to) return -h
  if (d.from > d.to && i >= d.to && i < d.from) return h
  return 0
}
function rowStyle(i: number) {
  const d = drag.value
  if (!d) return undefined
  if (i === d.from) return { transform: `translateY(${dy.value}px)` }
  return { transform: `translateY(${shift(i)}px)`, transition: 'transform 150ms ease' }
}

/** The slot the dragged row will drop into (list coordinates), or null. */
const slot = computed(() => {
  const d = drag.value
  if (!d) return null
  const h = d.heights[d.from]
  const top = d.to <= d.from ? d.tops[d.to] : d.tops[d.to] + d.heights[d.to] - h
  return { top, height: h }
})

// ---- keyboard on the grip ----
const lifted = ref<{ id: WidgetId; from: number } | null>(null)

async function focusGrip(id: WidgetId) {
  await nextTick()
  list.value?.querySelector<HTMLElement>(`[data-widget="${id}"] [data-grip]`)?.focus()
}

function gripKey(e: KeyboardEvent, id: WidgetId) {
  const step = e.key === 'ArrowUp' ? -1 : e.key === 'ArrowDown' ? 1 : 0
  if (step && (e.altKey || e.ctrlKey || e.metaKey || lifted.value?.id === id)) {
    e.preventDefault()
    moveWidget(id, step)
    announce(id)
    void focusGrip(id)
    return
  }
  if (e.key === ' ' || e.key === 'Enter') {
    e.preventDefault()
    if (lifted.value?.id === id) {
      lifted.value = null
      announce(id, t(' · dropped', ' · 已放下'))
    } else {
      lifted.value = { id, from: dashPrefs.layout.findIndex((w) => w.id === id) }
      announce(id, t(' · picked up; use ↑↓ to move, Space to drop, Esc to cancel', ' · 已拿起；用 ↑↓ 移动，空格放下，Esc 取消'))
    }
    return
  }
  // Esc is handled by onEscape.
}
function gripBlur(id: WidgetId) {
  if (lifted.value?.id === id) lifted.value = null
}

function moveBy(id: WidgetId, delta: number) {
  moveWidget(id, delta)
  announce(id)
}
</script>

<template>
  <div class="space-y-4 text-sm" data-testid="settings-dashboard">
    <div class="relative">
      <ul
        ref="list"
        class="rounded-xl border border-line"
        :class="drag && 'select-none'"
        data-testid="dashboard-order"
        @pointermove="move"
        @pointerup="end"
        @pointercancel="end"
      >
        <li
          v-for="(w, i) in layout"
          :key="w.id"
          class="relative flex items-center gap-1 border-line bg-surface py-1.5 pl-1 pr-2 first:rounded-t-xl last:rounded-b-xl [&:not(:first-child)]:border-t"
          :class="[
            drag?.id === w.id && 'z-10 rounded-lg border !border-accent/60 shadow-lg ring-1 ring-accent/30',
            lifted?.id === w.id && 'bg-selected',
          ]"
          :style="rowStyle(i)"
          :data-widget="w.id"
          :data-dragging="drag?.id === w.id ? 'true' : undefined"
        >
          <button
            type="button"
            data-grip
            data-testid="drag-handle"
            class="flex h-8 w-6 shrink-0 cursor-grab touch-none items-center justify-center rounded-md text-dim hover:bg-hover hover:text-muted active:cursor-grabbing"
            :class="(drag?.id === w.id || lifted?.id === w.id) && 'cursor-grabbing text-accent'"
            :title="t('Drag to reorder', '拖动以排序')"
            :aria-label="t('Reorder', '排序') + ' · ' + widgetName(w.id)"
            :aria-pressed="lifted?.id === w.id"
            aria-describedby="dash-order-help"
            @pointerdown="start($event, w.id, i)"
            @keydown="gripKey($event, w.id)"
            @blur="gripBlur(w.id)"
          >
            <span class="grid grid-cols-2 gap-[3px]" aria-hidden="true">
              <span v-for="n in 6" :key="n" class="size-[3px] rounded-full bg-current" />
            </span>
          </button>
          <label class="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 py-0.5">
            <input type="checkbox" class="size-4 accent-accent" :checked="!w.hidden" @change="toggleWidget(w.id)" />
            <span class="truncate" :class="w.hidden ? 'text-dim' : 'text-fg'">{{ widgetName(w.id) }}</span>
          </label>
          <button
            class="rounded-md p-1 text-dim hover:bg-hover hover:text-fg disabled:opacity-25"
            :disabled="i === 0"
            :title="t('Move up', '上移')"
            :aria-label="t('Move up', '上移') + ' · ' + widgetName(w.id)"
            data-testid="move-up"
            @click="moveBy(w.id, -1)"
          >
            <Icon name="chevron-down" class="rotate-180" :size="13" />
          </button>
          <button
            class="rounded-md p-1 text-dim hover:bg-hover hover:text-fg disabled:opacity-25"
            :disabled="i === layout.length - 1"
            :title="t('Move down', '下移')"
            :aria-label="t('Move down', '下移') + ' · ' + widgetName(w.id)"
            data-testid="move-down"
            @click="moveBy(w.id, 1)"
          >
            <Icon name="chevron-down" :size="13" />
          </button>
        </li>
      </ul>
      <div
        v-if="slot"
        class="pointer-events-none absolute inset-x-1 z-0 rounded-lg border border-dashed border-accent/70 bg-accent/5"
        :style="{ top: slot.top + 1 + 'px', height: slot.height + 'px' }"
        data-testid="drop-slot"
        aria-hidden="true"
      />
      <p id="dash-order-help" class="sr-only">
        {{ t('Drag, or press Space to pick up and arrow keys to move. Alt+arrow keys move at once.', '拖动，或按空格拿起后用方向键移动；Alt+方向键可直接移动。') }}
      </p>
      <p class="sr-only" aria-live="polite" data-testid="order-status">{{ status }}</p>
    </div>

    <div class="space-y-2">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span>{{ t('Welcome message', '欢迎语') }}</span>
        <div class="inline-flex rounded-lg border border-line bg-bg p-0.5" role="radiogroup">
          <button
            role="radio"
            :aria-checked="!custom"
            class="rounded-md px-3 py-1 text-sm"
            :class="!custom ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:text-fg'"
            @click="useDefault"
          >
            {{ t('Default', '默认') }}
          </button>
          <button
            role="radio"
            :aria-checked="custom"
            class="rounded-md px-3 py-1 text-sm"
            :class="custom ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:text-fg'"
            @click="writeOwn"
          >
            {{ t('Custom', '自定义') }}
          </button>
        </div>
      </div>
      <textarea
        v-if="custom"
        v-model="text"
        rows="2"
        maxlength="2000"
        data-testid="welcome-input"
        class="w-full resize-y rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
        :placeholder="t('Leave empty to hide the heading', '留空则不显示标题')"
      />
      <p v-else class="text-[12.5px] text-muted">{{ defaultWelcome() }}</p>
    </div>

    <Button size="sm" variant="ghost" @click="reset">{{ t('Restore defaults', '恢复默认') }}</Button>
  </div>
</template>
