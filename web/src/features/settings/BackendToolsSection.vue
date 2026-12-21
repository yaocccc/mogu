<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { errorMessage } from '@/protocol/errors'
import { Events, Methods, type BackendSetToolDisabledParams, type BackendTools } from '@/protocol/types'
import { call, connection, onEvent } from '@/stores/connection'
import { toast } from '@/stores/ui'

const generation = computed(() => connection.state === 'open' ? connection.generation : null)
const settings = ref<BackendTools>()
const selected = ref('')
const instance = computed(() => settings.value?.instances.find(i => i.instanceId === selected.value))
const tools = computed(() => [...new Set([...instance.value?.tools ?? [], ...instance.value?.disabledTools ?? []])])
const name = ref('')
const validName = computed(() => /^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$/.test(name.value))
const busy = ref(false)
const error = ref('')

let epoch = 0
let invalidated = false
async function request(change?: BackendSetToolDisabledParams) {
  if (generation.value === null) return
  if (busy.value) {
    if (!change) invalidated = true
    return
  }
  const id = epoch
  busy.value = true
  invalidated = false
  error.value = ''
  try {
    const result = change
      ? await call(Methods.BackendSetToolDisabled, change)
      : await call(Methods.BackendTools)
    if (id !== epoch) return
    settings.value = result
    if (!instance.value) selected.value = result.instances[0]?.instanceId ?? ''
    if (change?.disabled && change.tool === name.value) name.value = ''
  } catch (e) {
    if (id !== epoch) return
    if (change) {
      toast('warning', t('Tool change not confirmed: ', '未能确认工具设置更改：') + oneLine(errorMessage(e)))
      invalidated = true
    } else {
      error.value = oneLine(errorMessage(e))
    }
  } finally {
    if (id === epoch) {
      busy.value = false
      if (invalidated) void request()
    }
  }
}

function setDisabled(tool: string, disabled: boolean) {
  if (!instance.value) return
  void request({ instanceId: selected.value, tool, disabled })
}

watch(selected, () => { name.value = '' })
watch(generation, () => {
  epoch++
  settings.value = undefined
  selected.value = ''
  busy.value = false
  error.value = ''
  void request()
}, { immediate: true })
const unsubscribe = onEvent(Events.BackendToolsChanged, () => request())
onBeforeUnmount(() => {
  epoch++
  unsubscribe()
})
</script>

<template>
  <div class="space-y-3 text-[13px] [overflow-wrap:anywhere]" :aria-busy="busy">
    <p v-if="generation === null" class="text-dim">{{ t('Not connected', '未连接') }}</p>
    <div v-else-if="error">
      <p role="alert" class="text-warning">{{ error }}</p>
      <button class="min-h-11 text-accent hover:underline" type="button" @click="request()">{{ t('Retry', '重试') }}</button>
    </div>
    <p v-else-if="!settings" class="text-dim">{{ t('Loading…', '加载中…') }}</p>
    <p v-else-if="!instance" class="text-dim">{{ t('No configurable backends', '暂无可设置的后端') }}</p>
    <template v-else>
      <label class="flex items-center gap-2">
        <span class="shrink-0">{{ t('Instance', '后端实例') }}</span>
        <select v-model="selected" :disabled="busy" class="min-h-10 min-w-0 flex-1 rounded-lg border border-line bg-panel px-2">
          <option v-for="i in settings.instances" :key="i.instanceId" :value="i.instanceId">
            {{ oneLine(i.label === i.instanceId ? i.label : i.label + ' (' + i.instanceId + ')') }}
          </option>
        </select>
      </label>
      <p class="text-muted">{{ t('Changes are saved for all clients. They apply when a session process starts, not to running processes.',
        '更改自动保存，对所有客户端有效。下次启动会话进程时生效，不影响运行中的进程。') }}</p>
      <form v-if="instance.customNames" class="flex flex-wrap gap-2" @submit.prevent="validName && setDisabled(name, true)">
        <input v-model="name" :disabled="busy" :aria-label="t('Custom tool name', '自定义工具名')"
          :placeholder="t('Exact tool name', '输入完整工具名')" spellcheck="false" autocapitalize="none" autocomplete="off"
          class="min-h-10 min-w-0 flex-1 rounded-lg border border-line bg-transparent px-3 font-mono" />
        <button type="submit" class="min-h-10 rounded-lg bg-selected px-3 text-accent disabled:opacity-50"
          :disabled="busy || !validName || instance.disabledTools.includes(name)">{{ t('Disable', '禁用') }}</button>
        <p v-if="name && !validName" class="w-full text-warning">
          {{ t('Use 1–128 letters, digits or _ . : - ; start with a letter, digit or _.', '限 1–128 个英文字母、数字或 _ . : -，以字母、数字或 _ 开头。') }}
        </p>
      </form>
      <div class="divide-y divide-line">
        <button v-for="tool in tools" :key="tool" type="button" :data-tool="tool" :disabled="busy"
          :aria-pressed="instance.disabledTools.includes(tool)"
          class="flex min-h-11 w-full items-center justify-between gap-3 py-2 text-left hover:bg-hover"
          @click="setDisabled(tool, !instance.disabledTools.includes(tool))">
          <span class="min-w-0 font-mono">{{ oneLine(tool) }}</span>
          <span v-if="instance.disabledTools.includes(tool)" class="shrink-0 text-warning">{{ t('Disabled · Undo', '已禁用 · 撤销') }}</span>
          <span v-else class="shrink-0 text-accent">{{ t('Disable', '禁用') }}</span>
        </button>
      </div>
    </template>
  </div>
</template>
