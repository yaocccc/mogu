<script setup lang="ts">
import { computed } from 'vue'
import { dashboardShortcuts } from './shortcuts'
import WidgetCard from './WidgetCard.vue'

const rows = computed(() => dashboardShortcuts())
</script>

<template>
  <WidgetCard id="keyboard-shortcuts">
    <ul class="space-y-1.5">
      <li v-for="r in rows" :key="r.key" class="flex min-w-0 items-center gap-3">
        <kbd class="shrink-0 rounded-md border border-line bg-panel px-1.5 py-0.5 font-mono text-[11.5px] text-accent">{{ r.key }}</kbd>
        <span class="min-w-0 truncate text-muted">{{ r.label }}</span>
      </li>
    </ul>
  </WidgetCard>
</template>
