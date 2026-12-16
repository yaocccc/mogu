<script setup lang="ts">
import { onMounted, ref, shallowRef, watch } from 'vue'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Methods, type PluginPanel } from '@/protocol/types'
import { call } from '@/stores/connection'
import { daemon, pluginCommands } from '@/stores/daemon'
import { bindingKey } from '@/stores/routes'
import { activeTab, type Tab } from '@/stores/sessions'
import { Modal, Spinner } from '@/ui'
import { panelDocument } from '../plugins/panel'
import PluginPanelModal from '../plugins/PluginPanelModal.vue'

const props = defineProps<{ tab: Tab; detail: string; percent?: number }>()
const emit = defineEmits<{ close: [] }>()
const panel = shallowRef<PluginPanel>()
const loading = ref(false)
const notice = ref('')

// Never display a snapshot for a different session or daemon.
watch([activeTab, () => bindingKey(props.tab), () => props.tab.logicalId], () => emit('close'), { flush: 'sync' })

onMounted(async () => {
  const { tab } = props
  const name = 'context.context'
  if (activeTab.value !== tab || tab.phase !== 'ready' || !tab.session || !tab.snapshot ||
      !daemon.info?.features?.includes('pluginPanelsV1') || !pluginCommands.value.has(name)) return
  loading.value = true
  try {
    // Request only the qualified Context panel. This is not a composer
    // submission: never read, clear or replace the draft or its attachments.
    const result = await call(Methods.PluginsRun, {
      name, args: '', session: tab.session, bindingEpoch: tab.snapshot.meta.bindingEpoch ?? 0,
    })
    if (result.panel) panel.value = panelDocument(result.panel)
    notice.value = oneLine(result.notify)
  } catch {
    notice.value = t('Detailed context is unavailable.', '暂时无法获取上下文明细。')
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <PluginPanelModal v-if="panel" :panel="panel" @close="emit('close')" />
  <Modal v-else :title="t('Context', '上下文')" width="24rem" @close="emit('close')">
    <div class="space-y-3 text-ui" tabindex="-1" autofocus data-testid="header-ctx-detail">
      <p class="whitespace-pre-line font-mono tabular-nums">{{ detail }}</p>
      <div v-if="percent != null" class="h-1.5 overflow-hidden rounded-full bg-line" aria-hidden="true">
        <div class="h-full rounded-full bg-accent" :style="{ width: Math.min(100, percent) + '%' }" />
      </div>
      <Spinner v-if="loading" />
      <p v-else-if="notice" class="text-muted">{{ notice }}</p>
    </div>
  </Modal>
</template>
