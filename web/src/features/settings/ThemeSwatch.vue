<script setup lang="ts">
// The local palette gives this miniature label and button their own theme.
defineProps<{ palette: string }>()
</script>

<template>
  <span
    :data-palette="palette"
    class="flex h-6 w-[26px] shrink-0 flex-col justify-center gap-[3px] rounded-[5px] border border-line bg-bg px-[3px]"
    aria-hidden="true"
  >
    <span class="h-0.5 w-3 rounded-full bg-fg/70" />
    <span class="flex h-2.5 w-4 items-center justify-center self-end rounded-[calc(var(--mg-button-radius,0.5rem)/3)] bg-accent">
      <span class="h-0.5 w-2 rounded-full bg-on-accent" />
    </span>
  </span>
</template>
