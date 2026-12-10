<script setup lang="ts">
import { computed } from 'vue'
import { renderCode } from '@/lib/markdown'
import { ensureLanguage, languageVersion } from '@/lib/highlight'

/**
 * Highlighted source with an optional line-number gutter. Lines never wrap,
 * so the gutter stays aligned; long lines scroll sideways. Very large texts
 * are shown without colors to keep the page responsive.
 */
const props = withDefaults(defineProps<{ code: string; lang?: string; start?: number; maxHeight?: string }>(), {
  lang: '',
  start: 1,
  maxHeight: '',
})

const HIGHLIGHT_LIMIT = 200_000

const text = computed(() => props.code.replace(/\n$/, ''))
const html = computed(() => {
  void languageVersion.value
  const lang = text.value.length <= HIGHLIGHT_LIMIT && ensureLanguage(props.lang) ? props.lang : ''
  return renderCode(text.value, lang)
})
const numbers = computed(() => {
  if (props.start <= 0) return ''
  const n = text.value === '' ? 1 : text.value.split('\n').length
  const out: string[] = []
  for (let i = 0; i < n; i++) out.push(String(props.start + i))
  return out.join('\n')
})
</script>

<template>
  <div class="flex min-w-0 overflow-auto font-mono text-xs leading-5" :style="maxHeight ? { maxHeight } : undefined" data-testid="code-view">
    <pre
      v-if="numbers"
      class="sticky left-0 shrink-0 select-none border-r border-line bg-code py-2 pr-2 pl-3 text-right text-dim tabular-nums"
      aria-hidden="true"
    >{{ numbers }}</pre>
    <!-- eslint-disable-next-line vue/no-v-html -- sanitized by renderCode -->
    <div class="min-w-0 flex-1 px-3 py-2 [&_pre]:m-0 [&_pre]:whitespace-pre [&_pre]:bg-transparent [&_pre]:p-0 [&_code]:font-mono" v-html="html" />
  </div>
</template>
