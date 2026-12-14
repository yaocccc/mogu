<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { PluginInfo, PluginUsageSource } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import {
  pluginKey, pluginSettings, setPluginEnabled, setPluginSettingsVisible, setUsageSource,
  sourceKey, sourceLabel, supportsPluginSettings,
} from './plugins'

/**
 * Plugins of the connected daemon: state, on/off, and for usage plugins one
 * switch per reported usage source. Changes are daemon-wide (saved in the
 * daemon's mogud.json), so they affect every client of that daemon.
 */
onMounted(() => setPluginSettingsVisible(true))
onBeforeUnmount(() => setPluginSettingsVisible(false))

const supported = computed(supportsPluginSettings)
const host = computed(() => daemon.info?.hostname || '')

function status(p: PluginInfo): string {
  if (!p.available) return t('Source missing', '源文件缺失')
  if (!p.enabled) return t('Off', '已停用')
  return p.active ? t('Running', '运行中') : t('Not running', '未运行')
}

const sourcesOf = (id: string) => pluginSettings.sources.filter((s) => s.id === id)

// The box shows the daemon's value until the reply replaces it.
function togglePlugin(e: Event, p: PluginInfo) {
  ;(e.target as HTMLInputElement).checked = p.enabled
  void setPluginEnabled(p.id, !p.enabled)
}
function toggleSource(e: Event, s: PluginUsageSource) {
  ;(e.target as HTMLInputElement).checked = s.enabled
  void setUsageSource(s, !s.enabled)
}
</script>

<template>
  <div class="space-y-3 text-sm" data-testid="settings-plugins">
    <p v-if="connection.state !== 'open'" class="text-[13px] text-dim">{{ t('Not connected', '未连接') }}</p>
    <p v-else-if="!supported" class="text-[13px] text-dim">{{ t('This daemon cannot manage plugins here.', '此 daemon 不支持在这里管理插件。') }}</p>
    <template v-else>
      <p class="text-[12px] text-warning" data-testid="plugins-scope">
        {{ t('Daemon-wide: changes are saved on ' + (host || 'the daemon') + ' and affect every connected client.',
             '作用于整个 daemon：更改保存在 ' + (host || 'daemon') + ' 上，影响所有已连接的客户端。') }}
      </p>
      <p v-if="pluginSettings.error" class="text-[12px] text-warning" data-testid="plugins-error">{{ pluginSettings.error }}</p>
      <p v-if="!pluginSettings.loaded" class="text-[13px] text-dim">{{ t('Loading…', '加载中…') }}</p>
      <p v-else-if="!pluginSettings.plugins.length" class="text-[13px] text-dim">{{ t('No plugins', '没有插件') }}</p>
      <ul v-else class="space-y-1.5">
        <li v-for="p in pluginSettings.plugins" :key="pluginKey(p.id)" :data-plugin="p.id">
          <label class="flex items-center gap-2" :title="oneLine(p.description) || undefined">
            <input type="checkbox" class="size-4 accent-accent" data-plugin-toggle
              :checked="p.enabled" :disabled="pluginSettings.pending.has(pluginKey(p.id))" @change="togglePlugin($event, p)" />
            <span class="truncate font-mono text-[13px]" :class="p.enabled ? 'text-fg' : 'text-dim'">{{ p.id }}</span>
            <span class="ml-auto shrink-0 text-[12px]" :class="p.enabled && !p.active || !p.available ? 'text-warning' : 'text-dim'" data-plugin-status>{{ status(p) }}</span>
          </label>
          <ul v-if="p.usage" class="mt-1 ml-6 space-y-1" data-usage-sources>
            <li v-if="!sourcesOf(p.id).length" class="text-[12px] text-dim">{{ t('No usage sources reported', '暂无用量来源') }}</li>
            <li v-for="s in sourcesOf(p.id)" :key="sourceKey(s)" :data-source="sourceKey(s)">
              <label class="flex items-center gap-2 text-[13px]">
                <input type="checkbox" class="size-4 accent-accent" data-source-toggle
                  :checked="s.enabled" :disabled="pluginSettings.pending.has(sourceKey(s))" @change="toggleSource($event, s)" />
                <span class="truncate" :class="s.enabled ? 'text-fg' : 'text-dim'">{{ sourceLabel(s) }}</span>
              </label>
            </li>
          </ul>
        </li>
      </ul>
    </template>
  </div>
</template>
