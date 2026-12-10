<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { provideSettingsPreview, settingsSections } from '@/ext'
import { t } from '@/lib/i18n'
import { Button, Modal } from '@/ui'
import { startPreview } from './preview'

/**
 * /setting: every registered settings section. Changes preview at once;
 * Cancel (also Esc and the close button) rolls them back, Done keeps them.
 * `section` scrolls to one section (/setting dashboard, /theme …).
 */
const props = defineProps<{ section?: string }>()
const emit = defineEmits<{ close: [] }>()
const sections = computed(() => settingsSections())
const preview = startPreview()
provideSettingsPreview({ onCancel: (fn) => preview.onCancel(fn) })
const body = ref<HTMLElement | null>(null)

function cancel() {
  preview.cancel()
  emit('close')
}
function done() {
  preview.commit()
  emit('close')
}
onMounted(async () => {
  if (!props.section) return
  await nextTick()
  const el = body.value?.querySelector<HTMLElement>(`[data-section="${CSS.escape(props.section)}"]`)
  el?.scrollIntoView({ block: 'start' })
})
// Closed from elsewhere (e.g. after disconnecting): keep what was chosen.
onBeforeUnmount(() => preview.commit())
</script>

<template>
  <Modal :title="t('Settings', '设置')" width="38rem" @close="cancel">
    <div ref="body" class="space-y-7" data-testid="settings">
      <section v-for="s in sections" :key="s.id" :data-section="s.id" class="scroll-mt-2">
        <h3 class="mb-2.5 text-xs font-semibold tracking-wider text-dim uppercase">{{ s.title() }}</h3>
        <component :is="s.component" />
      </section>
    </div>
    <template #footer>
      <Button data-testid="settings-cancel" @click="cancel">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" data-testid="settings-done" @click="done">{{ t('Done', '完成') }}</Button>
    </template>
  </Modal>
</template>
