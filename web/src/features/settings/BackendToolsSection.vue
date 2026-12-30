<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, watch, watchEffect } from 'vue'
import { hostPort } from '@/lib/daemonurl'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import {
  Events,
  Methods,
  type BackendSetToolDisabledParams,
  type BackendSetToolHookParams,
  type BackendToolSettings,
  type BackendTools,
} from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { toast } from '@/stores/ui'
import { Button, ConfirmDialog } from '@/ui'
import { useRemoteSettings } from './useRemoteSettings'

interface HookReview {
  generation: number
  host: string
  label: string
  params: BackendSetToolHookParams
}

const selected = ref('')
const name = ref('')
const hookButton = ref<InstanceType<typeof Button>>()
const review = shallowRef<HookReview>()
let hookWrite: string | undefined
const validName = computed(() => /^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$/.test(name.value))

function instanceLabel(inst: BackendToolSettings): string {
  return oneLine(inst.label === inst.instanceId ? inst.label : `${inst.label} (${inst.instanceId})`)
}

const { generation, data: settings, saving, busy, error, refresh, mutate } = useRemoteSettings<BackendTools>({
  load: () => call(Methods.BackendTools),
  event: Events.BackendToolsChanged,
  writeErrorPrefix: () => {
    if (hookWrite === 'install') return t('Tool hook install not confirmed: ', '未能确认工具 Hook 安装：')
    if (hookWrite === 'uninstall') return t('Tool hook uninstall not confirmed: ', '未能确认工具 Hook 卸载：')
    return t('Tool change not confirmed: ', '未能确认工具设置更改：')
  },
  clearOnError: false,
  blockWriteWhileBusy: true,
  onLoaded: (result) => {
    if (!result.instances.some(i => i.instanceId === selected.value)) {
      selected.value = result.instances[0]?.instanceId ?? ''
    }
  },
  onReset: () => { selected.value = '' },
})

const host = computed(() => {
  const hostName = oneLine(daemon.info?.hostname)
  const address = hostPort(connection.url)
  return hostName && address ? `${hostName} (${address})` : hostName || address
})

const instance = computed(() => settings.value?.instances.find(i => i.instanceId === selected.value))
const prefs = computed(() => instance.value?.pending ?? instance.value)
const tools = computed(() => [...new Set([...prefs.value?.tools ?? [], ...prefs.value?.disabledTools ?? []])])
const hook = computed(() => {
  const h = instance.value?.hook
  if (!h) return
  const { installed, problem } = h
  const label = installed ? t('Uninstall hook', '卸载 Hook') : t('Install hook', '安装 Hook')
  const action = installed ? 'uninstall' : 'install'
  // Keep significant whitespace for display. Only the original path goes on the wire.
  const path = plainLines(h.path).replace(/[\r\n\t]/g, ' ')
  let status = installed ? t('Installed', '已安装') : t('Not installed', '未安装')
  let warning = ''
  let allowed = !problem
  if (problem === 'conflict') {
    status = t('Conflict', '条目冲突')
    warning = t('A different hook has the same name. Mogu will not overwrite it.', '已有不同的同名 Hook，Mogu 不会覆盖它。')
  } else if (problem === 'runtime_missing') {
    allowed = installed
    status = installed ? t('Installed · Runtime missing', '已安装 · 缺少运行环境') : t('Runtime missing', '缺少运行环境')
    warning = installed
      ? t('The daemon host lacks the runtime. You can still uninstall the hook.', 'daemon 主机缺少运行环境，仍可卸载 Hook。')
      : t('The hook cannot be installed without the runtime on the daemon host.', 'daemon 主机缺少运行环境，无法安装 Hook。')
  } else if (problem) {
    status = installed ? t('Installed · Unavailable', '已安装 · 不可修改') : t('Unavailable', '不可修改')
    warning = t('This file cannot be modified safely from Mogu.', '无法通过 Mogu 安全修改此文件。')
  }
  return { installed, path, status, label, warning, action: allowed && path.trim() ? action : undefined }
})

function askHookAction() {
  const inst = instance.value
  const action = hook.value?.action
  if (busy.value || generation.value === null || !host.value || !inst?.hook || !action) return
  review.value = {
    generation: generation.value, host: host.value, label: instanceLabel(inst),
    params: { instanceId: inst.instanceId, action, confirmPath: inst.hook.path },
  }
}

function stillCurrent({ generation: gen, host: target, params }: HookReview) {
  return !error.value && gen === generation.value && target === host.value &&
    params.instanceId === selected.value && params.confirmPath === instance.value?.hook?.path &&
    params.action === hook.value?.action
}

watchEffect(() => {
  if (review.value && !stillCurrent(review.value)) {
    review.value = undefined
    toast('info', t('Tool hook status changed; confirmation cancelled.', '工具 Hook 状态已变化，已取消确认。'))
  }
})

const confirmation = computed(() => {
  const pending = review.value
  if (!pending || !hook.value) return
  const { label, host, params } = pending
  const install = params.action === 'install'
  const { path } = hook.value
  const target = t(
    `Instance: ${label}\nHost: ${host}\nFile: ${path}`,
    `后端实例：${label}\n目标主机：${host}\n文件路径：${path}`,
  )
  const change = install
    ? t('Mogu will back up the file if it exists and add only its built-in hook entry.',
        '如果文件已存在，Mogu 会先备份。只添加内置 Hook 条目。')
    : t('Mogu will back up the file and remove only its built-in hook entry.',
        'Mogu 会先备份文件，只移除内置 Hook 条目。')
  const scope = t('Each instance using this file shares this change. It applies only to new session processes.',
    '共享该文件的所有实例都会受影响，仅对新启动的会话进程生效。')
  return {
    title: install ? t('Install tool hook?', '安装工具 Hook？') : t('Uninstall tool hook?', '卸载工具 Hook？'),
    message: `${target}\n\n${change} ${scope}`,
    confirm: hook.value.label,
    run() {
      if (!stillCurrent(pending)) return
      if (busy.value) {
        toast('warning', t('Settings are refreshing. Check the hook status and try again.', '设置正在刷新，请查看更新后的 Hook 状态后重试。'))
        return
      }
      hookWrite = params.action
      void mutate(() => call(Methods.BackendSetToolHook, params))
    },
  }
})

function setDisabled(tool: string, disabled: boolean) {
  if (!instance.value || review.value || busy.value) return
  hookWrite = undefined
  const change: BackendSetToolDisabledParams = { instanceId: selected.value, tool, disabled }
  void mutate(() => call(Methods.BackendSetToolDisabled, change), () => {
    if (change.disabled && change.tool === name.value) name.value = ''
  })
}

function closeHookConfirmation() {
  review.value = undefined
  void nextTick(() => hookButton.value?.$el.focus())
}

function confirmSwitch(proceed: () => void) {
  if (!review.value && !(saving.value && hookWrite)) proceed()
}

defineExpose({ confirmSwitch })
watch(selected, () => { name.value = '' })
</script>

<template>
  <div class="space-y-3 text-[13px] [overflow-wrap:anywhere]" :aria-busy="busy" :inert="!!confirmation">
    <p v-if="generation === null" class="text-dim">{{ t('Not connected', '未连接') }}</p>
    <div v-else-if="error">
      <p role="alert" class="text-warning">{{ error }}</p>
      <button class="min-h-11 text-accent hover:underline" type="button" @click="refresh()">{{ t('Retry', '重试') }}</button>
    </div>
    <p v-else-if="!settings" class="text-dim">{{ t('Loading…', '加载中…') }}</p>
    <p v-else-if="!instance || !prefs" class="text-dim">{{ t('No backend instances', '暂无后端实例') }}</p>
    <template v-else>
      <label class="flex items-center gap-2">
        <span class="shrink-0">{{ t('Instance', '后端实例') }}</span>
        <select v-model="selected" :disabled="busy" class="min-h-10 min-w-0 flex-1 rounded-lg border border-line bg-panel px-2">
          <option v-for="i in settings.instances" :key="i.instanceId" :value="i.instanceId">
            {{ instanceLabel(i) }}
          </option>
        </select>
      </label>
      <p v-if="!prefs.customNames && !tools.length" class="text-muted">
        {{ t('Mogu cannot disable tools for this instance.', '此实例暂不支持在 Mogu 中禁用工具。') }}
      </p>
      <p v-else-if="instance.pending" class="text-warning" data-testid="backend-tool-hook-required">
        {{ t('Changes are saved but not applied until the tool hook is active. Only new session processes are affected.',
          '禁用设置会保存，Hook 可用后仅对新启动的会话进程生效。') }}
      </p>
      <p v-else class="text-muted">{{ t('Changes are saved for all clients. They apply when a session process starts, not to running processes.',
        '更改自动保存，对所有客户端有效。下次启动会话进程时生效，不影响运行中的进程。') }}</p>
      <section
        v-if="hook"
        data-testid="backend-tool-hook"
        class="space-y-2 rounded-lg border border-line bg-panel p-3"
      >
        <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
          <div class="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5">
            <h4 class="font-medium text-fg">{{ t('Tool hook', '工具 Hook') }}</h4>
            <span class="text-meta" role="status" :class="hook.warning || !hook.installed ? 'text-warning' : 'text-success'" data-testid="backend-tool-hook-status">
              {{ hook.status }}
            </span>
          </div>
          <Button ref="hookButton"
            :variant="hook.installed ? 'danger' : 'secondary'"
            class="shrink-0 max-md:min-h-10"
            data-testid="backend-tool-hook-action"
            :disabled="busy || !host || !hook.action"
            @click="askHookAction"
          >
            {{ hook.label }}
          </Button>
        </div>
        <p v-if="hook.warning" role="alert" class="text-meta text-warning" data-testid="backend-tool-hook-problem">
          {{ hook.warning }}
        </p>
        <p v-if="hook.path" class="text-meta text-muted">
          <span>{{ t('Config file: ', '配置文件：') }}</span>
          <code class="whitespace-pre-wrap font-mono text-fg" data-testid="backend-tool-hook-path">{{ hook.path }}</code>
        </p>
        <p class="text-meta text-muted">
          {{ t('Tools stay visible to the model. If the hook fails or times out, a tool may still run.',
            '工具仍对模型可见。Hook 失败或超时时，工具仍可能执行。') }}
        </p>
      </section>
      <form v-if="prefs.customNames" class="flex flex-wrap gap-2" @submit.prevent="validName && setDisabled(name, true)">
        <input v-model="name" :disabled="busy" :aria-label="t('Custom tool name', '自定义工具名')"
          :placeholder="t('Exact tool name', '输入完整工具名')" spellcheck="false" autocapitalize="none" autocomplete="off"
          class="min-h-10 min-w-0 flex-1 rounded-lg border border-line bg-transparent px-3 font-mono" />
        <button type="submit" class="min-h-10 rounded-lg bg-selected px-3 text-accent disabled:opacity-50"
          :disabled="busy || !validName || prefs.disabledTools.includes(name)">{{ t('Disable', '禁用') }}</button>
        <p v-if="name && !validName" class="w-full text-warning">
          {{ t('Use 1–128 letters, digits or _ . : - ; start with a letter, digit or _.', '限 1–128 个英文字母、数字或 _ . : -，以字母、数字或 _ 开头。') }}
        </p>
      </form>
      <div class="divide-y divide-line">
        <button v-for="tool in tools" :key="tool" type="button" :data-tool="tool" :disabled="busy"
          :aria-pressed="prefs.disabledTools.includes(tool)"
          class="flex min-h-11 w-full items-center justify-between gap-3 py-2 text-left hover:bg-hover"
          @click="setDisabled(tool, !prefs.disabledTools.includes(tool))">
          <span class="min-w-0 font-mono">{{ oneLine(tool) }}</span>
          <span v-if="prefs.disabledTools.includes(tool)" class="shrink-0 text-warning">
            {{ instance.pending ? t('Pending · Undo', '待生效 · 撤销') : t('Disabled · Undo', '已禁用 · 撤销') }}
          </span>
          <span v-else class="shrink-0 text-accent">{{ t('Disable', '禁用') }}</span>
        </button>
      </div>
    </template>
  </div>
  <ConfirmDialog v-if="confirmation" v-bind="confirmation" @close="closeHookConfirmation" />
</template>
