<script setup lang="ts">
/**
 * A small color chip of one palette: its background with the text, accent
 * and user-bubble colors. The element carries data-palette, so the theme's
 * own tokens apply inside it.
 */
defineProps<{ palette: string; /** A 16px square with just the accent dot, for dense grids. */ small?: boolean }>()
</script>

<template>
  <span
    v-if="small"
    :data-palette="palette"
    class="flex size-4 shrink-0 items-center justify-center rounded-[5px] border border-line bg-bg"
    aria-hidden="true"
  >
    <span class="size-1.5 rounded-full bg-accent" />
  </span>
  <span
    v-else
    :data-palette="palette"
    class="flex h-5 w-9 shrink-0 items-center gap-[3px] overflow-hidden rounded-[5px] border border-line bg-bg px-1"
    aria-hidden="true"
  >
    <span class="h-1 w-2.5 rounded-full bg-fg/80" />
    <span class="size-1.5 rounded-full bg-accent" />
    <span class="h-2 w-1.5 rounded-[2px] bg-user" />
  </span>
</template>
