<script setup lang="ts">
/** A vertical drag handle that reports the new width of its pane. */
const props = defineProps<{ width: number; edge: 'left' | 'right' }>()
const emit = defineEmits<{ resize: [width: number] }>()

function down(e: PointerEvent) {
  if (e.button !== 0) return
  e.preventDefault()
  const startX = e.clientX
  const start = props.width
  const target = e.currentTarget as HTMLElement
  target.setPointerCapture(e.pointerId)
  const move = (ev: PointerEvent) => {
    const d = ev.clientX - startX
    emit('resize', props.edge === 'right' ? start + d : start - d)
  }
  const up = () => {
    target.removeEventListener('pointermove', move)
    target.removeEventListener('pointerup', up)
    target.removeEventListener('pointercancel', up)
  }
  target.addEventListener('pointermove', move)
  target.addEventListener('pointerup', up)
  target.addEventListener('pointercancel', up)
}
</script>

<template>
  <div
    role="separator"
    aria-orientation="vertical"
    class="group relative z-10 w-0 cursor-col-resize select-none"
    @pointerdown="down"
  >
    <div class="absolute inset-y-0 -left-1 w-2 group-hover:bg-accent/30" />
  </div>
</template>
