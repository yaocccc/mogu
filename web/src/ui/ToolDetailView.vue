<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { resolveToolCard } from '@/features/tools/resolve'
import { currentTool } from '@/stores/sessionHistory'

// A lazy read can add a display, and a refreshed snapshot can remove it.
const props = defineProps<ToolCardProps>()
const item = computed(() => currentTool(props.tab, props.item))
const spec = computed(() => resolveToolCard(item.value))
</script>

<template>
  <component :is="spec?.detail ?? spec?.card" :item="item" :tab="tab" :session="session" :readonly="readonly" />
</template>
