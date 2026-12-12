<script setup lang="ts">
import { ref } from 'vue'
import type { Dialog } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { Icon, IconButton } from '@/ui'
import Countdown from './Countdown.vue'

/**
 * The frame of an extension dialog shown inline at the end of the
 * transcript: no backdrop, no focus trap, it scrolls with the messages.
 * While `disabled` (disconnected) every control inside is inert.
 */
const props = defineProps<{ label: string; tooltip?: boolean; disabled?: boolean; dialog: Dialog; now: number }>()
const emit = defineEmits<{ cancel: []; escape: []; control: [event: KeyboardEvent] }>()
function onKey(event: KeyboardEvent) {
  if (event.isComposing || props.disabled) return
  if (event.key !== 'Escape') return emit('control', event)
  event.preventDefault()
  event.stopPropagation()
  emit('escape')
}
const root = ref<HTMLElement | null>(null)
defineExpose({ root })
</script>

<template>
  <section
    ref="root"
    role="group"
    @keydown="onKey"
    :aria-label="label"
    :aria-disabled="disabled || undefined"
    class="mb-5 overflow-hidden rounded-card border border-accent/40 bg-elevated shadow-soft transition-opacity"
    :class="disabled && 'opacity-60'"
  >
    <fieldset :disabled="disabled" class="m-0 min-w-0 border-0 p-0">
      <header class="flex items-center gap-2 border-b border-line px-4 py-2.5">
        <Icon name="question" :size="15" class="shrink-0 text-accent" />
        <h2 class="min-w-0 flex-1 truncate text-control font-semibold" :title="tooltip ? label : undefined">{{ label }}</h2>
        <Countdown :dialog="dialog" :now="now" />
        <IconButton data-close type="button" icon="x" class="rounded-control p-1 text-muted hover:bg-hover hover:text-fg" :title="t('Cancel', '取消')" @click="emit('cancel')" />
      </header>
      <div class="px-4 py-3">
        <slot />
      </div>
      <footer v-if="$slots.footer" class="flex flex-wrap items-center justify-end gap-2 border-t border-line px-4 py-2.5">
        <slot name="footer" />
      </footer>
    </fieldset>
  </section>
</template>
