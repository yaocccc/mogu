<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { language } from '@/lib/i18n'
import { renderMarkdown, renderMarkdownStream, type MarkdownCursor } from '@/lib/markdown'
import { previewPath } from '@/lib/fileLinks'
import { ensureFenceLanguages, languageVersion } from '@/lib/highlight'
import { addCodeButtons, cachedMarkdown, markdownStats, nextFrame, onCodeCopyClick, streamDelay } from './markdownView'

/**
 * Untrusted text as sanitized Markdown (only through src/lib/markdown.ts).
 * With an `id` a finished text renders once from the cache; while it
 * streams it renders at most once per frame, and less often when it grows
 * large. Code blocks get copy and fold controls; rarer fence languages load on demand.
 * Reading text is 15px / 1.7 (.md); `compact` uses 14px / 1.6 for narrow
 * panes (details, recordings).
 */
const props = defineProps<{ text: string; id?: string; streaming?: boolean; compact?: boolean; previewFiles?: boolean }>()
const emit = defineEmits<{ 'preview-file': [path: string] }>()

const root = ref<HTMLElement | null>(null)
let cancel: (() => void) | null = null
let cursor: MarkdownCursor | undefined
const expanded = new Set<number>()

function fenceVersion(text: string) {
  if (!text.includes('```') && !text.includes('~~~')) return 0
  ensureFenceLanguages(text)
  return languageVersion.value
}

// While streaming, keep Vue's binding empty and patch sanitized DOM nodes
// directly. Wrappers around blocks would change .md's child selectors.
const html = computed(() => {
  const { id, previewFiles } = props
  const text = props.streaming ? '' : props.text
  const version = fenceVersion(text)
  return id && text ? cachedMarkdown(id, text, version, previewFiles) : renderMarkdown(text, previewFiles)
})

function render() {
  cancel = null
  const el = root.value
  if (!el) return
  const { text, previewFiles } = props
  markdownStats.renders++
  const update = renderMarkdownStream(text, previewFiles, fenceVersion(text), cursor)
  cursor = update.cursor
  const hasCode = update.fragment.querySelector('pre')
  if (update.reuse) {
    // Each top-level block emits one element followed by a newline.
    const last = el.lastElementChild!
    while (last.nextSibling) last.nextSibling.remove()
    last.replaceWith(update.fragment)
  } else el.replaceChildren(update.fragment)
  // Index across the entire message, not just the replaced streaming tail.
  if (hasCode) addCodeButtons(el, expanded)
}

function schedule() {
  if (!props.streaming) {
    cancel?.()
    cancel = null
    cursor = undefined
    if (!html.value) root.value?.replaceChildren()
    addCodeButtons(root.value, expanded)
    return
  }
  if (!cursor) return render()
  if (cancel) return
  const delay = streamDelay(props.text.length)
  if (delay === 0) cancel = nextFrame(render)
  else {
    const id = setTimeout(render, delay)
    cancel = () => clearTimeout(id)
  }
}

function onClick(e: MouseEvent) {
  const button = props.previewFiles && e.target instanceof Element
    && e.target.closest<HTMLButtonElement>('button[data-testid="file-preview-link"]')
  if (!button) return onCodeCopyClick(e)
  const path = previewPath(button.title)
  if (path) emit('preview-file', path)
}

watch([root, html, () => props.text, () => props.streaming, () => props.previewFiles], schedule, { flush: 'post' })
watch(languageVersion, () => {
  if (cursor && (cursor.src.includes('```') || cursor.src.includes('~~~'))) schedule()
})
watch([language, () => props.id], ([, id], [, previous]) => {
  if (id !== previous) expanded.clear()
  root.value?.querySelectorAll('[data-code-bar], [data-code-fold]').forEach((b) => b.remove())
  addCodeButtons(root.value, expanded)
})
onBeforeUnmount(() => cancel?.())
</script>

<template>
  <!-- eslint-disable-next-line vue/no-v-html -- sanitized by renderMarkdown -->
  <div ref="root" class="md min-w-0" :class="compact && 'md-compact'" data-testid="markdown" @click="onClick" v-html="html" />
</template>
