<script setup lang="ts">
import { ref } from 'vue'
import { errorMessage } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { Button, Modal } from '@/ui'
import { renameSession, type SessionTarget } from './actions'

/** Renames a saved session (sessions.rename; open or not). */
const props = defineProps<{ target: SessionTarget }>()
const emit = defineEmits<{ close: [] }>()
const name = ref(props.target.title)
const error = ref('')
const busy = ref(false)

async function save() {
  const v = name.value.trim()
  if (!v || /[\r\n]/.test(v)) {
    error.value = t('Name required (one line).', '需要名称（单行）。')
    return
  }
  busy.value = true
  error.value = ''
  try {
    await renameSession(props.target, v)
    emit('close')
  } catch (e) {
    error.value = t('Cannot rename: ', '无法重命名：') + errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :title="t('Rename session', '重命名会话')" width="28rem" @close="emit('close')">
    <form class="space-y-2" @submit.prevent="save">
      <label class="block text-xs font-medium text-muted" for="mg-session-name">{{ t('Name', '名称') }}</label>
      <input
        id="mg-session-name"
        v-model="name"
        autofocus
        maxlength="200"
        class="w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
        data-testid="rename-input"
      />
      <p v-if="error" class="text-xs text-danger" role="alert">{{ error }}</p>
    </form>
    <template #footer>
      <Button variant="ghost" @click="emit('close')">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" :disabled="busy" data-testid="rename-save" @click="save">{{ t('Save', '保存') }}</Button>
    </template>
  </Modal>
</template>
