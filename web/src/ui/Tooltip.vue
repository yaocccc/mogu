<script setup lang="ts">
import { ref } from 'vue'

/** A small hover/focus hint above its content. Text only. */
withDefaults(defineProps<{ text: string; placement?: 'top' | 'bottom' }>(), { placement: 'top' })
const show = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
function enter() {
  clearTimeout(timer)
  timer = setTimeout(() => (show.value = true), 350)
}
function leave() {
  clearTimeout(timer)
  show.value = false
}
</script>

<template>
  <span class="relative inline-flex" @mouseenter="enter" @mouseleave="leave" @focusin="enter" @focusout="leave">
    <slot />
    <span
      v-if="show && text"
      role="tooltip"
      class="pointer-events-none absolute left-1/2 z-50 -translate-x-1/2 whitespace-pre rounded-md bg-fg px-2 py-1 text-xs text-bg shadow-pop"
      :class="placement === 'top' ? 'bottom-full mb-1.5' : 'top-full mt-1.5'"
      >{{ text }}</span
    >
  </span>
</template>
