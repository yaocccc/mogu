<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { t } from '@/lib/i18n'

/**
 * A vertical drag handle between a pane and the main column. Dragging
 * reports the pane's new width; a double click (or Enter) puts the default
 * back. With the keyboard: focus it, then ←/→ change the width by 16px
 * (Shift: 64px). The visible line is 1px; the grab area is 9px wide.
 */
const props = defineProps<{ width: number; edge: 'left' | 'right'; min: number; max: number; label: string }>()
const emit = defineEmits<{ resize: [width: number]; reset: [] }>()

const dragging = ref(false)
let stop: (() => void) | null = null

function down(e: PointerEvent) {
  if (e.button !== 0) return
  stop?.()
  e.preventDefault()
  const startX = e.clientX
  const start = props.width
  const target = e.currentTarget as HTMLElement
  target.setPointerCapture?.(e.pointerId)
  dragging.value = true
  // No text selection and one cursor everywhere while the pointer is held.
  const body = document.body.style
  const saved = [body.cursor, body.userSelect]
  body.cursor = 'col-resize'
  body.userSelect = 'none'
  const move = (ev: PointerEvent) => {
    const d = ev.clientX - startX
    emit('resize', props.edge === 'right' ? start + d : start - d)
  }
  const up = () => stop?.()
  stop = () => {
    stop = null
    dragging.value = false
    ;[body.cursor, body.userSelect] = saved
    target.removeEventListener('pointermove', move)
    target.removeEventListener('pointerup', up)
    target.removeEventListener('pointercancel', up)
  }
  target.addEventListener('pointermove', move)
  target.addEventListener('pointerup', up)
  target.addEventListener('pointercancel', up)
}
onBeforeUnmount(() => stop?.())

function key(e: KeyboardEvent) {
  const step = e.shiftKey ? 64 : 16
  // ← and → move the line; which way widens depends on the pane's side.
  const grow = props.edge === 'right' ? 1 : -1
  if (e.key === 'ArrowLeft') emit('resize', props.width - step * grow)
  else if (e.key === 'ArrowRight') emit('resize', props.width + step * grow)
  else if (e.key === 'Home') emit('resize', props.min)
  else if (e.key === 'End') emit('resize', props.max)
  else if (e.key === 'Enter') emit('reset')
  else return
  e.preventDefault()
}
</script>

<template>
  <div
    role="separator"
    aria-orientation="vertical"
    tabindex="0"
    :aria-label="label"
    :aria-valuenow="width"
    :aria-valuemin="min"
    :aria-valuemax="max"
    :title="label + ' · ' + t('drag to resize, double-click to reset', '拖动调整宽度，双击恢复默认')"
    :data-dragging="dragging || undefined"
    data-testid="pane-resizer"
    class="group relative z-10 w-0 cursor-col-resize touch-none select-none outline-none"
    @pointerdown="down"
    @dblclick.prevent="emit('reset')"
    @keydown="key"
  >
    <!-- Grab area (9px), centred on the pane's border. -->
    <div class="absolute inset-y-0 -left-[4px] w-[9px]" />
    <!-- The line: shows on hover, while dragging and on keyboard focus. -->
    <div
      class="pointer-events-none absolute inset-y-0 -left-px w-[2px] bg-accent opacity-0 transition-opacity delay-75 group-hover:opacity-60 group-focus-visible:opacity-100"
      :class="dragging && 'opacity-100!'"
    />
  </div>
</template>
