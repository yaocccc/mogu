<script setup lang="ts">
import Icon from './Icon.vue'

// A shared label supplies the tooltip and accessible name. Callers may
// provide either attribute directly when a shortcut or other context differs.
defineProps<{ icon: string; size?: number; stroke?: number; label?: string }>()
</script>

<template>
  <button :title="label" :aria-label="label">
    <Icon :name="icon" :size="size" :stroke="stroke" />
  </button>
</template>
