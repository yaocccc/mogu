<script setup lang="ts">
defineProps<{ checked?: boolean }>()
</script>

<template>
  <span
    aria-hidden="true" class="mx-px size-3.5 shrink-0 rounded-[3px] border border-current p-0.5"
    :class="checked ? 'text-task-check' : 'text-dim'"
  >
    <span v-if="checked" class="block size-full rounded-[1px] bg-current" />
  </span>
</template>
