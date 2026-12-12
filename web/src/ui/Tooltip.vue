<script setup lang="ts">
import { useHover } from './timing'

/** A small hover/focus hint above its content. Text only. */
withDefaults(defineProps<{ text: string; placement?: 'top' | 'bottom' }>(), { placement: 'top' })
const { shown: show, enter, leave } = useHover(false, 350)
</script>

<template>
  <span class="relative inline-flex" @mouseenter="enter(true)" @mouseleave="leave" @focusin="enter(true)" @focusout="leave">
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
