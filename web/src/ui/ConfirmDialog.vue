<script setup lang="ts">
import { ref } from 'vue'
import { t } from '@/lib/i18n'
import Button from './Button.vue'
import Modal from './Modal.vue'

/** A yes/no confirmation dialog (opened with openLayer). Text only. */
const props = defineProps<{
  title: string
  message: string
  confirm: string
  run: () => void | Promise<void>
}>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)

// Wrap at the first and last button, including the header's close button.
function keepFocus(e: KeyboardEvent) {
  if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return
  const buttons = (e.currentTarget as HTMLElement).querySelectorAll<HTMLButtonElement>('button:enabled')
  const first = buttons[0]
  const last = buttons[buttons.length - 1]
  if (e.target !== (e.shiftKey ? first : last)) return
  e.preventDefault()
  ;(e.shiftKey ? last : first).focus()
}

async function yes() {
  if (busy.value) return
  busy.value = true
  emit('close')
  await props.run()
}
</script>

<template>
  <Modal :title="title" width="26rem" @close="emit('close')" @keydown.tab="keepFocus">
    <p class="whitespace-pre-wrap break-words text-sm text-muted" data-testid="confirm-message">{{ message }}</p>
    <template #footer>
      <Button variant="ghost" data-testid="confirm-cancel" @click="emit('close')">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" data-testid="confirm-yes" :disabled="busy" @click="yes">{{ confirm }}</Button>
    </template>
  </Modal>
</template>
