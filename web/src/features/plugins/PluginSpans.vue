<script setup lang="ts">
import { computed } from 'vue'
import type { PluginSpan } from '@/protocol/types'
import { styledSpans, tones } from './spans'

const props = defineProps<{ text: string; spans?: PluginSpan[]; completed?: boolean }>()
const runs = computed(() => styledSpans(props.text, props.spans))
</script>

<template>
  <template v-if="runs">
    <component
      :is="span.code ? 'code' : 'span'" v-for="(span, i) in runs" :key="i"
      :class="[
        !completed && span.tone && tones[span.tone],
        span.bold && 'font-bold', span.italic && 'italic',
        span.code && 'rounded bg-hover px-0.5 font-mono',
        span.underline && span.strike && !completed ? '[text-decoration-line:underline_line-through]' :
          span.underline ? 'underline' : span.strike && !completed && 'line-through',
      ]"
    >{{ span.text }}</component>
  </template>
  <template v-else>{{ text }}</template>
</template>
