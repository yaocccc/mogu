<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'

defineOptions({ inheritAttrs: false })

/**
 * A floating panel anchored to its trigger slot. v-model:open controls it;
 * outside presses and Esc close it by default.
 *
 * By default the panel is fixed and teleported to <body>, so scrolling or
 * overflow-hidden parents never clip it. It opens on the preferred side
 * (placement) and flips when there is no room, and it is always clamped
 * inside the window (8px margin). Attributes (class, data-*) go to the
 * trigger wrapper; style the panel with panelClass.
 */
const props = withDefaults(
  defineProps<{
    open: boolean
    placement?: 'top' | 'bottom'
    align?: 'start' | 'end'
    width?: string
    panelClass?: string
    /** Close on Esc here; false when the content handles Esc itself. */
    escape?: boolean
    /** Keep the panel in the trigger's stacking and tab order even when unpinned. */
    inline?: boolean
    /** Ignore outside presses and leave Escape to editors and overlays first. */
    pinned?: boolean
    /** Distance between trigger and panel, in px. */
    gap?: number
  }>(),
  { placement: 'bottom', align: 'start', escape: true, gap: 6 },
)
const emit = defineEmits<{ 'update:open': [boolean] }>()
const root = ref<HTMLElement | null>(null)
const panel = ref<HTMLElement | null>(null)
const pos = ref<Record<string, string>>({ left: '-9999px', top: '0px' })
const side = ref<'top' | 'bottom'>(props.placement)
const MARGIN = 8

/** place positions the panel next to the trigger, inside the viewport. */
function place() {
  const r = root.value?.getBoundingClientRect()
  if (!r) return
  // Use the safe, keyboard-adjusted bounds even when outside #app.
  const app = document.getElementById('app')?.getBoundingClientRect()
  const x = app?.left ?? 0
  const y = app?.top ?? 0
  const vw = app?.width || document.documentElement.clientWidth || window.innerWidth
  const vh = app?.height || window.innerHeight
  const w = panel.value?.offsetWidth ?? 0
  const h = panel.value?.offsetHeight ?? 0
  const above = r.top - y - props.gap - MARGIN
  const below = y + vh - r.bottom - props.gap - MARGIN
  let s = props.placement
  if (s === 'bottom' && h > below && above > below) s = 'top'
  else if (s === 'top' && h > above && below > above) s = 'bottom'
  side.value = s
  let left = props.align === 'end' ? r.right - w : r.left
  left = Math.max(x + MARGIN, Math.min(left, x + vw - w - MARGIN))
  let top = s === 'bottom' ? r.bottom + props.gap : r.top - props.gap - h
  top = Math.max(y + MARGIN, Math.min(top, y + vh - h - MARGIN))
  const next = {
    left: left + 'px', top: top + 'px',
    maxWidth: `min(${vw - 2 * MARGIN}px, 28rem)`, maxHeight: vh - 2 * MARGIN + 'px',
  }
  const cur = pos.value
  if (cur.left !== next.left || cur.top !== next.top || cur.maxWidth !== next.maxWidth || cur.maxHeight !== next.maxHeight) {
    pos.value = next
  }
}

let raf = 0
function schedulePlace() {
  if (raf) return
  raf = requestAnimationFrame(() => {
    raf = 0
    if (props.open) place()
  })
}
function onScroll(e: Event) {
  if (e.target !== document && !(e.target instanceof Node && root.value && e.target.contains(root.value))) return
  schedulePlace()
}

function onDown(e: Event) {
  const n = e.target as Node
  if (root.value?.contains(n) || panel.value?.contains(n)) return
  emit('update:open', false)
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && props.escape) {
    if (props.pinned && (e.defaultPrevented || e.isComposing || e.keyCode === 229)) return
    e.stopPropagation()
    emit('update:open', false)
  }
}
function listen(on: boolean, pinned: boolean) {
  const fn = on ? 'addEventListener' : 'removeEventListener'
  if (!pinned) {
    document[fn]('mousedown', onDown, true)
    document[fn]('touchstart', onDown, true)
  }
  window[fn]('keydown', onKey as EventListener, !pinned)
  window[fn]('resize', schedulePlace)
  window.visualViewport?.[fn]('resize', schedulePlace)
  window.visualViewport?.[fn]('scroll', schedulePlace)
  // Follow the trigger only when an ancestor scrolls.
  document[fn]('scroll', onScroll, true)
  if (!on && raf) {
    cancelAnimationFrame(raf)
    raf = 0
  }
}

// Content that loads after opening (a model list, a menu) changes the
// panel's size: place it again so it never runs past the window.
watch(panel, (el, _, cleanup) => {
  if (!el || typeof ResizeObserver === 'undefined') return
  const observer = new ResizeObserver(place)
  observer.observe(el)
  cleanup(() => observer.disconnect())
})

watch([() => props.open, () => props.pinned], ([open, pinned], _, cleanup) => {
  if (!open) return
  listen(true, pinned)
  cleanup(() => listen(false, pinned))
  place()
  void nextTick(place)
}, { immediate: true })

defineExpose({ panel, place })
</script>

<template>
  <div ref="root" class="relative" v-bind="$attrs">
    <slot name="trigger" />
  </div>
  <Teleport to="body" :disabled="inline || pinned">
    <div
      v-if="open"
      ref="panel"
      class="fixed z-50 overflow-auto rounded-xl border border-line bg-elevated text-fg shadow-pop"
      :class="panelClass"
      :data-side="side"
      :data-popover-escape="escape && !pinned ? 'true' : undefined"
      :style="{ ...pos, width: width ?? 'max-content' }"
    >
      <slot />
    </div>
  </Teleport>
</template>
