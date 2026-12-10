<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { language } from '@/lib/i18n'
import { renderMarkdown } from '@/lib/markdown'
import { ensureFenceLanguages, languageVersion } from '@/lib/highlight'
import { addCopyButtons, cachedMarkdown, nextFrame, onCodeCopyClick, streamDelay } from './markdownView'

/**
 * Untrusted text as sanitized Markdown (only through src/lib/markdown.ts).
 * With an `id` a finished text renders once from the cache; while it
 * streams it renders at most once per frame, and less often when it grows
 * large. Code blocks get a Copy button; rarer fence languages load on demand.
 */
const props = defineProps<{ text: string; id?: string; streaming?: boolean }>()

const html = ref('')
const root = ref<HTMLElement | null>(null)
let cancel: (() => void) | null = null

function render() {
  cancel = null
  ensureFenceLanguages(props.text)
  html.value = props.id ? cachedMarkdown(props.id, props.text, languageVersion.value) : renderMarkdown(props.text)
}

function schedule() {
  if (!props.streaming || !html.value) {
    cancel?.()
    render()
    return
  }
  if (cancel) return
  const delay = streamDelay(props.text.length)
  if (delay === 0) cancel = nextFrame(render)
  else {
    const id = setTimeout(render, delay)
    cancel = () => clearTimeout(id)
  }
}

watch(() => [props.text, props.streaming, languageVersion.value], schedule, { immediate: true })
watch(html, () => nextTick(() => addCopyButtons(root.value)), { flush: 'post', immediate: true })
watch(language, () => {
  // Relabel the code Copy buttons.
  root.value?.querySelectorAll('[data-code-copy]').forEach((b) => b.remove())
  addCopyButtons(root.value)
})
onBeforeUnmount(() => cancel?.())
</script>

<template>
  <!-- eslint-disable-next-line vue/no-v-html -- sanitized by renderMarkdown -->
  <div ref="root" class="md min-w-0 break-words leading-relaxed" data-testid="markdown" @click="onCodeCopyClick" v-html="html" />
</template>
