<script setup lang="ts">
import { ref } from 'vue'
import { t } from '@/lib/i18n'
import Button from './Button.vue'
import Modal from './Modal.vue'

/** A confirmation dialog (opened with openLayer). Text only. */
defineProps<{
  title: string
  message: string
  confirm: string
  run: () => void | Promise<void>
  extra?: { label: string; run: () => void | Promise<void> }
}>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)

async function yes(run: () => void | Promise<void>) {
  if (busy.value) return
  busy.value = true
  emit('close')
  await run()
}
</script>

<template>
  <Modal :title="title" width="26rem" @close="emit('close')">
    <p class="whitespace-pre-wrap break-words text-sm text-muted" data-testid="confirm-message">{{ message }}</p>
    <template #footer>
      <Button variant="ghost" data-testid="confirm-cancel" @click="emit('close')">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" data-testid="confirm-yes" :disabled="busy" @click="yes(run)">{{ confirm }}</Button>
      <Button v-if="extra" variant="danger" data-testid="confirm-extra" :disabled="busy" @click="yes(extra.run)">{{ extra.label }}</Button>
    </template>
  </Modal>
</template>
