<script setup lang="ts" generic="T">
import { listStep } from './keys'
import { ref, watch } from 'vue'

/**
 * A keyboard-navigable option list. Up/Down move, Enter chooses, Esc
 * cancels. Pass `items` and render each with the default slot.
 */
const props = withDefaults(defineProps<{ items: T[]; selected?: number; maxHeight?: string; empty?: string }>(), { selected: 0, maxHeight: '18rem' })
const emit = defineEmits<{ choose: [item: T, index: number]; cancel: []; 'update:selected': [number] }>()
const cur = ref(props.selected)
const list = ref<HTMLElement | null>(null)

watch(
  () => props.selected,
  (v) => (cur.value = v),
)
watch(
  () => props.items.length,
  (n) => {
    if (cur.value >= n) cur.value = Math.max(0, n - 1)
  },
)

function move(d: number) {
  const n = props.items.length
  if (!n) return
  cur.value = (cur.value + d + n) % n
  emit('update:selected', cur.value)
  list.value?.querySelector(`[data-index="${cur.value}"]`)?.scrollIntoView({ block: 'nearest' })
}

/** onKey handles navigation keys; returns true when it consumed the key. */
function onKey(e: KeyboardEvent): boolean {
  const step = listStep(e, true)
  if (step) move(step)
  else if (e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) {
    const trigger = list.value?.querySelector<HTMLElement>(`[data-index="${cur.value}"] [aria-haspopup="menu"]`)
    if (!trigger) return false
    trigger.click()
  } else if (e.key === 'Enter' && !e.isComposing) {
    const item = props.items[cur.value]
    if (item !== undefined) emit('choose', item, cur.value)
  } else if (e.key === 'Escape') emit('cancel')
  else return false
  e.preventDefault()
  return true
}
defineExpose({ onKey, move })
</script>

<template>
  <div ref="list" role="listbox" class="overflow-y-auto py-1" :style="{ maxHeight }">
    <div v-if="!items.length && empty" class="px-3 py-2 text-sm text-dim">{{ empty }}</div>
    <div
      v-for="(item, i) in items"
      :key="i"
      role="option"
      :data-index="i"
      :aria-selected="i === cur"
      class="mx-1 cursor-pointer rounded-md px-2.5 py-1.5 text-sm"
      :class="i === cur ? 'bg-selected text-fg' : 'text-fg hover:bg-hover'"
      @mouseenter="cur = i"
      @mousedown.prevent="emit('choose', item, i)"
    >
      <slot :item="item" :index="i" :active="i === cur" />
    </div>
  </div>
</template>
