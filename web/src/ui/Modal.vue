<script lang="ts">
// A nested confirmation or form owns Esc until it is dismissed.
const dialogs: HTMLElement[] = []
</script>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import IconButton from './IconButton.vue'
import { t } from '@/lib/i18n'

/**
 * A centered dialog with a backdrop. Esc and the backdrop emit close (set
 * :dismissable="false" for questions that need an answer).
 */
const props = withDefaults(defineProps<{
  title?: string
  width?: string
  dismissable?: boolean
  /** Esc steps out of a nested view; the close button and backdrop still dismiss. */
  backOnEscape?: boolean
}>(), { width: '32rem', dismissable: true })
const emit = defineEmits<{ close: []; back: [] }>()
const box = ref<HTMLElement | null>(null)

function onKey(e: KeyboardEvent) {
  // Esc while composing only cancels the input method's candidate.
  if (e.isComposing || e.keyCode === 229) return
  if (e.target instanceof Element && e.target.closest('[role="menu"]')) return
  if (e.key === 'Escape' && document.querySelector('[data-popover-escape="true"]')) return
  if (e.key === 'Escape' && props.dismissable && dialogs.at(-1) === box.value) {
    e.preventDefault()
    e.stopPropagation()
    if (props.backOnEscape) emit('back')
    else emit('close')
  }
}
onMounted(() => {
  dialogs.push(box.value!)
  window.addEventListener('keydown', onKey, true)
  const first = box.value?.querySelector<HTMLElement>('[autofocus], input, textarea, select, button:not([data-close])')
  first?.focus()
})
onBeforeUnmount(() => {
  const i = box.value ? dialogs.indexOf(box.value) : -1
  if (i >= 0) dialogs.splice(i, 1)
  window.removeEventListener('keydown', onKey, true)
})
</script>

<template>
  <div class="absolute inset-0 z-50 flex items-end justify-center bg-black/40 p-0 sm:items-center sm:p-6" @mousedown.self="dismissable && emit('close')">
    <div
      ref="box"
      role="dialog"
      aria-modal="true"
      :aria-label="title"
      class="flex max-h-[min(90vh,100%)] w-full flex-col overflow-y-auto overscroll-contain rounded-t-2xl border border-line bg-elevated shadow-pop sm:rounded-2xl"
      :style="{ maxWidth: width }"
    >
      <header v-if="title || $slots.header" class="flex items-center gap-2 border-b border-line px-5 py-3.5">
        <slot name="header">
          <h2 class="min-w-0 flex-1 truncate text-[15px] font-semibold">{{ title }}</h2>
        </slot>
        <IconButton
          v-if="dismissable" data-close icon="x"
          class="rounded-md p-1 text-muted hover:bg-hover hover:text-fg"
          :title="t('Close', '关闭')"
          @click="emit('close')"
        />
      </header>
      <div class="min-h-0 flex-1 overflow-y-auto px-5 py-4 max-md:min-h-20">
        <slot />
      </div>
      <footer v-if="$slots.footer" class="flex flex-wrap items-center justify-end gap-2 border-t border-line px-5 py-3">
        <slot name="footer" />
      </footer>
    </div>
  </div>
</template>
