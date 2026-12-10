<script setup lang="ts">
import { ref } from 'vue'

/**
 * The frame of an extension dialog shown inline at the end of the
 * transcript: no backdrop, no focus trap, it scrolls with the messages.
 * While `disabled` (disconnected) every control inside is inert.
 */
defineProps<{ label: string; disabled?: boolean }>()
const root = ref<HTMLElement | null>(null)
defineExpose({ root })
</script>

<template>
  <section
    ref="root"
    role="group"
    :aria-label="label"
    :aria-disabled="disabled || undefined"
    class="mb-5 overflow-hidden rounded-card border border-accent/40 bg-elevated shadow-soft transition-opacity"
    :class="disabled && 'opacity-60'"
  >
    <fieldset :disabled="disabled" class="m-0 min-w-0 border-0 p-0">
      <header class="flex items-center gap-2 border-b border-line px-4 py-2.5">
        <slot name="header" />
      </header>
      <div class="px-4 py-3">
        <slot />
      </div>
      <footer v-if="$slots.footer" class="flex flex-wrap items-center justify-end gap-2 border-t border-line px-4 py-2.5">
        <slot name="footer" />
      </footer>
    </fieldset>
  </section>
</template>
