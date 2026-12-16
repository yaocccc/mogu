<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { setSidebarSide, ui } from '@/stores/ui'
import { ChoiceSetting } from '@/ui'
import { moveSection, sections } from '../sidebar/sections'

const list = ref<HTMLElement>()
const drag = ref<{ pointer: number; from: number; to: number; start: number; height: number; dy: number }>()
const ids = computed(() => sections.value.map(row => row.id))
watch(ids, (now, before) => {
  if (drag.value && (now.length !== before.length || now.some((id, i) => before[i] !== id))) drag.value = undefined
})

function cancelMove() {
  if (!drag.value) return false
  drag.value = undefined
  return true
}
defineExpose({ cancelMove })

function move(from: number, to: number) {
  if (to === from || !ids.value[to]) return
  moveSection(ids.value[from], ids.value[to])
  nextTick(() => list.value?.querySelectorAll<HTMLElement>('[role="slider"]')[to]?.focus())
}

// All rows, including the divider, have equal height. Preview with transforms
// to keep pointer capture and only change the actual sidebar on drop.
function start(e: PointerEvent, from: number) {
  if (e.button !== 0 || !e.isPrimary || drag.value) return
  const row = e.currentTarget as HTMLElement
  row.focus({ preventScroll: true })
  row.setPointerCapture(e.pointerId)
  drag.value = { pointer: e.pointerId, from, to: from, start: e.clientY, height: row.offsetHeight, dy: 0 }
}
function slide(e: PointerEvent) {
  const d = drag.value
  if (!d || d.pointer !== e.pointerId) return
  const y = Math.max(0, Math.min((ids.value.length - 1) * d.height, d.from * d.height + e.clientY - d.start))
  d.dy = y - d.from * d.height
  d.to = Math.round(y / d.height)
}
function drop(e: PointerEvent) {
  const d = drag.value
  if (!d || d.pointer !== e.pointerId) return
  slide(e)
  drag.value = undefined
  move(d.from, d.to)
}
function offset(i: number) {
  const d = drag.value
  if (!d) return 0
  if (i === d.from) return d.dy
  if (d.from < i && i <= d.to) return -d.height
  if (d.to <= i && i < d.from) return d.height
  return 0
}
</script>

<template>
  <div class="space-y-4 text-sm" data-testid="settings-sidebar">
    <ChoiceSetting :label="t('Position', '位置')" :value="ui.sidebarSide" @select="setSidebarSide"
      :options="[['left', t('Left', '左侧')], ['right', t('Right', '右侧')]]" />
    <div ref="list" class="rounded-xl border border-line bg-bg p-1.5" data-testid="sidebar-order-panel">
      <div
        v-for="({ id, label }, i) in sections" :key="id" :data-sidebar-order="id"
        role="slider" tabindex="0" :aria-label="label" aria-orientation="vertical"
        aria-valuemin="1" :aria-valuemax="sections.length" :aria-valuenow="i + 1"
        :aria-description="t('Drag or use the up and down keys to reorder', '拖动或按上下方向键排序')"
        class="relative flex h-11 select-none items-center justify-between rounded-lg pl-3 text-ui"
        :class="drag?.from === i ? 'z-10 cursor-grabbing bg-elevated shadow-md ring-1 ring-line' : ['cursor-grab hover:bg-hover', drag && 'motion-safe:transition-transform']"
        :style="{ transform: 'translateY(' + offset(i) + 'px)' }"
        @pointerdown="start($event, i)" @pointermove="slide" @pointerup="drop"
        @lostpointercapture="drag = undefined" @pointercancel="drag = undefined"
        @keydown.up.stop.prevent="!drag && move(i, i - 1)" @keydown.down.stop.prevent="!drag && move(i, i + 1)"
      >
        <span v-if="id === 'divider'" class="flex min-w-0 flex-1 items-center gap-2 text-meta text-muted">
          ↑ {{ t('Top', '居上') }} <span class="h-px flex-1 bg-line" /> {{ t('Bottom', '居下') }} ↓
        </span>
        <span v-else class="truncate" :title="label">{{ label }}</span>
        <span class="grid size-11 shrink-0 touch-none place-content-center text-dim" data-testid="sidebar-grip" aria-hidden="true">
          <span class="grid grid-cols-2 gap-[3px]">
            <span v-for="n in 6" :key="n" class="size-[3px] rounded-full bg-current" />
          </span>
        </span>
      </div>
    </div>
  </div>
</template>
