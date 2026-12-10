<script setup lang="ts">
import type { Section, Tone } from './sections'

/** Renders the rows of a details page. Everything is plain text. */
defineProps<{ sections: Section[] }>()
const TONE: Record<Tone, string> = {
  text: 'text-fg',
  muted: 'text-muted',
  accent: 'text-accent',
  success: 'text-success',
  warning: 'text-warning',
  danger: 'text-danger',
}
</script>

<template>
  <div class="space-y-1.5 text-sm">
    <template v-for="(s, i) in sections" :key="i">
      <h3 v-if="s.kind === 'heading'" class="pt-3 text-xs font-semibold tracking-wider text-dim uppercase first:pt-0">{{ s.text }}</h3>
      <p v-else-if="s.kind === 'line'" class="whitespace-pre-wrap break-words" :class="TONE[s.tone]">{{ s.text }}</p>
      <div v-else-if="s.kind === 'option'" class="flex gap-2 pl-1" :class="TONE[s.tone]">
        <span class="w-3 shrink-0 text-center">{{ s.marker }}</span><span class="min-w-0 whitespace-pre-wrap break-words">{{ s.text }}</span>
      </div>
      <pre
        v-else-if="s.kind === 'value'"
        class="max-h-96 overflow-auto rounded-lg border border-line bg-code px-3 py-2 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words"
      >{{ s.text }}</pre>
      <pre
        v-else-if="s.kind === 'output'"
        class="overflow-x-auto rounded-lg border border-line bg-code px-3 py-2 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words"
        data-testid="tool-output"
      >{{ s.text }}</pre>
      <hr v-else-if="s.kind === 'rule'" class="my-2 border-line" />
    </template>
  </div>
</template>
