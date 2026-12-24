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
  defaultCancel?: boolean
  run: () => void | Promise<void>
}>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)

async function yes() {
  if (busy.value) return
  busy.value = true
  emit('close')
  await props.run()
}
</script>

<template>
  <Modal :title="title" width="26rem" @close="emit('close')">
    <p class="whitespace-pre-wrap break-words text-sm text-muted" data-testid="confirm-message">{{ message }}</p>
    <template #footer>
      <Button variant="ghost" :autofocus="defaultCancel || undefined" data-testid="confirm-cancel" @click="emit('close')">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" :autofocus="!defaultCancel || undefined" data-testid="confirm-yes" :disabled="busy" @click="yes">{{ confirm }}</Button>
    </template>
  </Modal>
</template>
