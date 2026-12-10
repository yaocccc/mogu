<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { settingsSections } from '@/ext'
import { t } from '@/lib/i18n'
import { Modal } from '@/ui'

/**
 * /setting: every registered settings section. There is nothing to confirm:
 * each choice applies and is saved the moment it is made, so closing (the ×,
 * Esc or the backdrop) just closes. `section` scrolls to one section
 * (/setting dashboard, /theme …).
 */
const props = defineProps<{ section?: string }>()
const emit = defineEmits<{ close: [] }>()
const sections = computed(() => settingsSections())
const body = ref<HTMLElement | null>(null)

onMounted(async () => {
  if (!props.section) return
  await nextTick()
  const el = body.value?.querySelector<HTMLElement>(`[data-section="${CSS.escape(props.section)}"]`)
  el?.scrollIntoView({ block: 'start' })
})
</script>

<template>
  <Modal :title="t('Settings', '设置')" width="38rem" @close="emit('close')">
    <div ref="body" class="space-y-7" data-testid="settings">
      <section v-for="s in sections" :key="s.id" :data-section="s.id" class="scroll-mt-2">
        <h3 class="mb-2.5 text-xs font-semibold tracking-wider text-dim uppercase">{{ s.title() }}</h3>
        <component :is="s.component" />
      </section>
    </div>
  </Modal>
</template>
