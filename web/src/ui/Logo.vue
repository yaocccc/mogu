<script setup lang="ts">
withDefaults(defineProps<{ size?: number }>(), { size: 24 })
const mark = import.meta.env.BASE_URL + 'favicon.svg#mogu'
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 32 32" aria-hidden="true" fill="var(--mg-accent)">
    <use :href="mark" />
  </svg>
</template>
