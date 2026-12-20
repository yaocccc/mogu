<script setup lang="ts">
import { computed } from 'vue'
import { narrow } from '@/lib/media'
import { IconButton } from '@/ui'

const pinned = defineModel<boolean>({ required: true })
const action = computed(() => pinned.value ? 'unpin' : 'pin')
</script>

<template>
  <IconButton
    type="button" data-testid="summary-pin" icon="pin" :label="action" :aria-pressed="pinned" :size="narrow ? 20 : 18"
    class="absolute top-0 -right-1 z-10 grid size-6 -translate-y-1/2 place-items-center rounded-full border bg-elevated shadow-xs max-md:size-8
      pointer-events-none opacity-0 group-hover/summary:pointer-events-auto group-hover/summary:opacity-100
      focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-accent hover:border-accent/50 hover:text-accent
      pointer-coarse:group-focus-within/summary:pointer-events-auto pointer-coarse:group-focus-within/summary:opacity-100
      motion-safe:[&>svg]:transition-transform"
    :class="pinned ? 'border-accent/30 text-accent [&>svg]:fill-current' : 'border-line text-muted [&>svg]:rotate-35'"
    @pointerdown.prevent @click="pinned = !pinned"
  />
</template>
