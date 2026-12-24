<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, shallowRef, watch, type WatchStopHandle } from 'vue'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Methods, type PluginBinding, type PluginView } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon, pluginCommands } from '@/stores/daemon'
import { bindingKey } from '@/stores/routes'
import { activeTab, type Tab } from '@/stores/sessions'
import { ui } from '@/stores/ui'
import { Modal, Spinner } from '@/ui'
import { restoreFocus, viewRequest } from '../plugins/views'
import PluginViewShell from '../plugins/PluginViewShell.vue'

const props = defineProps<{
  tab: Tab; detail: string; percent?: number; scope: string; binding?: PluginBinding; trigger: HTMLElement
}>()
const emit = defineEmits<{ close: [] }>()
const view = shallowRef<PluginView>()
const loading = ref(false)
const notice = ref('')
const { tab, scope, trigger } = props
const binding = props.binding && { ...props.binding }
const layer = ui.layers.at(-1)?.id
let disposed = false
let handedOff = false
let stopAvailableWatch: WatchStopHandle | undefined
onBeforeUnmount(() => {
  disposed = true
  stopAvailableWatch?.()
  stopAvailableWatch = undefined
  if (!handedOff) restoreFocus(trigger)
})

// Resolve only the published, fully-qualified command and echo its opaque
// generation. The native usage dialog never goes through composer submission.
function available() {
  const live = daemon.info?.pluginBindings?.['header.ctx_stat']
  return !!binding && typeof binding.command === 'string' && typeof binding.id === 'string' && !!binding.id.trim() &&
    live?.id === binding.id && live.command === binding.command && pluginCommands.value.get(binding.command) === binding.command &&
    connection.state === 'open' &&
    tab.phase === 'ready' && !!tab.session && !!tab.snapshot
}

watch([activeTab, () => bindingKey(tab), () => tab.logicalId, () => connection.state, () => tab.phase],
  () => emit('close'), { flush: 'sync' })

onMounted(async () => {
  if (activeTab.value !== tab || bindingKey(tab) !== scope) return emit('close')
  if (!layer || !binding || !available()) return
  const request = viewRequest(available, trigger, layer)
  loading.value = true
  const unavailable = t('Detailed context is unavailable.', '暂时无法获取上下文明细。')
  // viewRequest permanently invalidates the reply on binding loss. Keep the
  // native usage layer in place, but retire an already-open plugin document.
  stopAvailableWatch = watch(available, () => {
    if (view.value) return emit('close')
    loading.value = false
    notice.value = unavailable
  }, { flush: 'sync', once: true })
  try {
    const result = await call(Methods.PluginsRun, {
      name: binding.command, binding: binding.id, args: '',
      session: tab.session, bindingEpoch: tab.snapshot!.meta.bindingEpoch ?? 0,
    })
    if (disposed || !request.active()) return
    if (!request.present({ open: result.open }, doc => { view.value = doc })) {
      notice.value = oneLine(result.notify) || unavailable
    } else if (!view.value) {
      handedOff = true
      emit('close')
    }
  } catch {
    if (!disposed && request.active()) notice.value = unavailable
  } finally {
    request.stop()
    loading.value = false
  }
})
</script>

<template>
  <PluginViewShell v-if="view" :view="view" @close="emit('close')" />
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
