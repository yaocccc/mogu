<script setup lang="ts">
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { widgetLines } from './extension'

/** Widgets an extension placed below the editor, in one muted line of the footer. */
const props = defineProps<{ tab: Tab | null }>()
const lines = computed(() => widgetLines(tabMeta(props.tab)?.widgets, 'belowEditor').map((l) => l.trim()).filter(Boolean))
const text = computed(() => lines.value.join(' · '))
</script>

<template>
  <span v-if="text" class="min-w-0 max-w-[45%] truncate text-meta text-dim" :title="lines.join('\n')" data-testid="extension-below">{{ text }}</span>
</template>
