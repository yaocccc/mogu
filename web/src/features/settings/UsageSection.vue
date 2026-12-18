<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { hostPort } from '@/lib/daemonurl'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { errorMessage } from '@/protocol/errors'
import { Events, Methods, type UsageSettings, type UsageSource } from '@/protocol/types'
import { call, connection, onEvent } from '@/stores/connection'
import { daemon, supportsUsageSettings } from '@/stores/daemon'
import { toast } from '@/stores/ui'
import { enabled, toggleWidget } from '../dashboard/layout'

const open = computed(() => connection.state === 'open')
const supported = computed(supportsUsageSettings)
const generation = computed(() => open.value && supported.value ? connection.generation : null)
const settings = ref<UsageSettings>()
const saving = ref(false)
const error = ref('')
const host = computed(() => {
  const name = oneLine(daemon.info?.hostname)
  const address = hostPort(connection.url)
  return name && address ? `${name} (${address})` : name || address
})
const sourceId = (s: UsageSource) => [s.instanceId, s.provider, s.item].map(oneLine).join(' / ')

// A write can supersede a pending read. Keep its read slot until it settles
// and coalesce invalidations during either operation into one fresh snapshot.
let request = 0
let reading = 0
let invalidated = false
async function refresh() {
  if (generation.value === null) return
  if (reading || saving.value) {
    invalidated = true
    return
  }
  invalidated = false
  const id = ++request
  reading = id
  error.value = ''
  try {
    const result = await call(Methods.UsageSettings)
    if (id === request && !invalidated) settings.value = result
  } catch (e) {
    if (id !== request || invalidated) return
    settings.value = undefined
    error.value = oneLine(errorMessage(e))
  } finally {
    if (reading === id) {
      reading = 0
      if (invalidated) void refresh()
    }
  }
}

async function toggle(event: Event, source?: UsageSource) {
  if (!settings.value) return
  const checked = (source ?? settings.value).enabled
  ;(event.target as HTMLInputElement).checked = checked
  if (generation.value === null || !settings.value.available || saving.value) return
  const id = ++request
  saving.value = true
  try {
    const result = source
      ? await call(Methods.UsageSetSource, {
          instanceId: source.instanceId, provider: source.provider, item: source.item, enabled: !checked,
        })
      : await call(Methods.UsageSetEnabled, { enabled: !checked })
    if (id === request) settings.value = result
  } catch (e) {
    if (id !== request) return
    toast('warning', t('Quota change not confirmed: ', '未能确认额度设置更改：') + errorMessage(e))
    invalidated = true
  } finally {
    if (id === request) {
      saving.value = false
      if (invalidated) void refresh()
    }
  }
}

watch(generation, () => {
  request++
  reading = 0
  saving.value = false
  invalidated = false
  settings.value = undefined
  error.value = ''
  void refresh()
}, { immediate: true })
const unsubscribe = onEvent(Events.UsageSettingsChanged, refresh)
onBeforeUnmount(() => {
  request++
  reading = 0
  unsubscribe()
})
</script>

<template>
  <div class="space-y-4 text-[13px] [overflow-wrap:anywhere]" data-testid="settings-usage">
    <p v-if="!open" class="text-dim">{{ t('Not connected', '未连接') }}</p>
    <p v-else-if="!supported" class="text-dim">
      {{ t('This daemon does not support built-in plan quota. Check Plugins or update mogud.', '此 daemon 不支持内置套餐额度。请查看「插件」或升级 mogud。') }}
    </p>
    <div v-else-if="error" class="space-y-2">
      <p role="alert" class="text-warning">{{ error }}</p>
      <button type="button" class="text-accent hover:underline" @click="refresh">{{ t('Retry', '重试') }}</button>
    </div>
    <p v-else-if="!settings" class="text-dim">{{ t('Loading…', '加载中…') }}</p>
    <div v-else class="space-y-2">
      <p class="text-[12px] text-warning">
        {{ t('Quota and source settings affect all clients of ' + (host || 'this daemon') + '.',
             '额度开关和来源选择会影响连接到 ' + (host || '此 daemon') + ' 的所有客户端。') }}
      </p>
      <label class="flex min-h-8 items-center gap-2 font-medium max-md:min-h-11">
        <input type="checkbox" class="size-4 shrink-0 accent-accent" data-usage-toggle
          :checked="settings.enabled" :disabled="!settings.available || saving" @change="toggle($event)" />
        {{ t('Enable plan quota', '启用套餐额度') }}
      </label>
      <p v-if="!settings.available" class="text-dim" data-usage-unavailable>
        {{ t('Plan quota is unavailable on this daemon (for example, --no-plan-usage). Saved settings are read-only.',
             '此 daemon 无法使用套餐额度（例如以 --no-plan-usage 启动）。已保存的设置为只读。') }}
      </p>
      <h4 v-if="settings.available || settings.sources.length" class="pt-2 font-medium">{{ t('Quota sources', '额度来源') }}</h4>
      <p v-if="!settings.sources.length && settings.available" class="text-dim">
        {{ settings.enabled ? t('Sources will appear automatically when quota data arrives.', '收到额度数据后，来源会自动显示。')
          : t('Enable plan quota first. Sources are discovered automatically.', '请先启用套餐额度，系统会自动发现来源。') }}
      </p>
      <label v-for="s in settings.sources" :key="JSON.stringify([s.instanceId, s.provider, s.item])"
        class="flex min-h-8 items-center gap-2 max-md:min-h-11">
        <input type="checkbox" class="size-4 shrink-0 accent-accent" data-usage-source
          :checked="s.enabled" :disabled="!settings.available || saving" @change="toggle($event, s)" />
        <span class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3">
          <span :class="s.enabled ? 'text-fg' : 'text-dim'">{{ oneLine(s.label) }}</span>
          <span class="font-mono text-[11px] text-dim">{{ sourceId(s) }}</span>
        </span>
      </label>
    </div>
    <label v-if="supported || !open" class="flex min-h-11 items-center gap-2 border-t border-line pt-3">
      <input type="checkbox" class="size-4 shrink-0 accent-accent" data-meter-toggle
        :checked="enabled('meter:quota')" @change="toggleWidget('meter:quota')" />
      {{ t('Show plan quota on Dashboard (this browser)', '在首页显示套餐额度（本浏览器）') }}
    </label>
  </div>
</template>
