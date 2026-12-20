<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { PluginInfo } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { type ConfigurableWidget, pluginWidgets, sidebarVisible, toggleSidebarWidget, widgetTitle } from '@/stores/pluginWidgets'
import { enabled, toggleWidget } from '../dashboard/layout'
import {
  pluginKey, pluginSettings, refreshPluginSettings, reloadPlugin, setPluginEnabled, setPluginSettingsVisible,
} from './plugins'

/**
 * Plugin state changes are daemon-wide (saved in
 * the daemon's mogud.json), so they affect every client of that daemon.
 * Widget switches are local. Dashboard switches share the layout setting.
 */
onMounted(() => setPluginSettingsVisible(true))
onBeforeUnmount(() => setPluginSettingsVisible(false))

const open = computed(() => connection.state === 'open')
const host = computed(() => oneLine(daemon.info?.hostname))

function status(p: PluginInfo): string {
  if (p.active && p.loadError) return t('Previous version running', '仍在运行旧版')
  if (p.active && !p.available) return t('Running without source', '缺源 · 仍在运行')
  if (!p.available) return t('Source missing', '源文件缺失')
  if (p.active && !p.enabled) return t('Running · disabled in config', '运行中 · 配置已停用')
  if (p.sourceChanged || p.configChanged) return t('Reload needed', '待重载')
  if (p.active) return t('Running', '运行中')
  return p.enabled ? t('Not running', '未运行') : t('Off', '已停用')
}
const warn = (p: PluginInfo) => !p.available || p.enabled !== p.active || p.sourceChanged || p.configChanged || p.loadError
const versionLabel = (value: unknown) => typeof value === 'string' && oneLine(value) || '—'

function problem(p: PluginInfo) {
  switch (p.loadError) {
    case 'source': return t('Check the source and file permissions.', '请检查源码和文件权限。')
    case 'config': return t('Check plugins/config.json.', '请检查 plugins/config.json。')
    case 'compile': return t('Lua syntax error.', 'Lua 语法错误。')
    case 'setup': return t('Setup failed.', '初始化失败。')
    default: return p.loadError ? t('Load failed.', '加载失败。') : ''
  }
}

// A running plugin counts as on, so its switch turns it off; a plugin
// without a source cannot be turned on.
const isOn = (p: PluginInfo) => p.enabled || p.active
const canToggle = (p: PluginInfo) => p.available || isOn(p)
const pluginName = (p: PluginInfo) => (typeof p.name === 'string' && oneLine(p.name)) || oneLine(p.id)
function description(p: PluginInfo) {
  const text = typeof p.description === 'string' ? oneLine(p.description) : ''
  const zh = typeof p.descriptionZh === 'string' ? oneLine(p.descriptionZh) : ''
  return t(text, zh || text) || t('No description', '暂无描述')
}


const widgetControls = computed(() => {
  const groups = new Map<string, ConfigurableWidget[]>()
  for (const w of pluginWidgets.value.values()) {
    const id = w.id.split('.')[0]
    if (!groups.has(id)) groups.set(id, [])
    groups.get(id)!.push(w)
  }

  return groups
})

function widgetLabel(plugin: string, widget: ConfigurableWidget) {
  const side = widget.kind === 'sidebar'
  const label = side ? t('Show in sidebar', '在侧栏显示') : t('Show on Dashboard', '在首页显示')
  const rows = (widgetControls.value.get(plugin) ?? []).filter(w => (w.kind === 'sidebar') === side)
  if (rows.length <= 1 && widget.kind !== 'meter') return label
  const title = widgetTitle(widget)
  const clash = rows.some(w => w.id !== widget.id && widgetTitle(w) === title)
  return [label, clash ? widget.id : '', title].filter(Boolean).join(' · ')
}

// The box shows the daemon's value until the reply replaces it.
function togglePlugin(e: Event, p: PluginInfo) {
  ;(e.target as HTMLInputElement).checked = isOn(p)
  if (canToggle(p)) void setPluginEnabled(p.id, !isOn(p))
}

</script>

<template>
  <div class="space-y-3 text-sm" data-testid="settings-plugins">
    <p v-if="!open" class="text-[13px] text-dim">{{ t('Not connected', '未连接') }}</p>
    <div v-else class="flex items-start gap-3">
      <div class="min-w-0 flex-1 space-y-1 text-[12px] text-warning [overflow-wrap:anywhere]">
        <p data-testid="plugins-scope">
          {{ t('Plugin switches affect all clients of ' + (host || 'this daemon') + '. Dashboard and sidebar visibility settings only affect this browser.',
               '插件开关会影响连接到 ' + (host || '此 daemon') + ' 的所有客户端。首页和侧栏的显示设置只影响本浏览器。') }}
        </p>
        <p v-if="pluginSettings.error" data-testid="plugins-error">{{ oneLine(pluginSettings.error) }}</p>
      </div>
      <button type="button" class="shrink-0 text-[12px] text-accent hover:underline" data-plugins-refresh
        @click="refreshPluginSettings()">{{ t('Refresh', '刷新') }}</button>
    </div>
    <template v-if="open">
      <p v-if="!pluginSettings.loaded" class="text-[13px] text-dim">{{ t('Loading…', '加载中…') }}</p>
      <div v-else-if="!pluginSettings.plugins.length" class="space-y-1" data-testid="plugins-empty">
        <p class="text-[13px] text-dim">{{ t('No plugins found', '未发现插件') }}</p>
        <p class="text-[12px] text-dim">{{ t('Place trusted scripts in <state-dir>/plugins/ on the daemon host, then refresh.', '在 daemon 主机的 <状态目录>/plugins/ 放入可信脚本后刷新。') }}</p>
      </div>
      <ul v-else class="space-y-3">
        <li v-for="p in pluginSettings.plugins" :key="pluginKey(p.id)" :data-plugin="p.id">
          <label class="flex items-center gap-2">
            <input type="checkbox" class="size-4 accent-accent" data-plugin-toggle
              :checked="isOn(p)" :disabled="!canToggle(p) || pluginSettings.pending.has(pluginKey(p.id))" @change="togglePlugin($event, p)" />
            <span class="min-w-0 truncate text-[13px] font-medium" :class="isOn(p) ? 'text-fg' : 'text-dim'"
              :title="oneLine(p.id)" data-plugin-name>{{ pluginName(p) }}</span>
            <span v-if="pluginName(p).toLowerCase() !== p.id.toLowerCase()" class="truncate font-mono text-[12px] text-dim">{{ oneLine(p.id) }}</span>
            <span class="ml-auto shrink-0 text-[12px]" :class="warn(p) ? 'text-warning' : 'text-dim'" data-plugin-status>{{ status(p) }}</span>
          </label>
          <div class="ml-6 mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-meta">
            <span v-if="p.active" class="text-muted [overflow-wrap:anywhere]" data-running-version>{{ t('Running', '运行') }} {{ versionLabel(p.activeVersion) }}</span>
            <span v-if="p.available" class="text-muted [overflow-wrap:anywhere]" data-file-version>{{ t('File', '文件') }} {{ versionLabel(p.version) }}</span>
            <button v-if="p.enabled && p.available" type="button" data-plugin-reload
              class="ml-auto rounded-control border border-line px-2 py-1 text-fg enabled:hover:bg-hover disabled:opacity-50 max-md:min-h-10"
              :disabled="!open || pluginSettings.pending.has(pluginKey(p.id))"
              :title="t('Reload only this plugin for all clients', '仅重载此插件，影响所有客户端')"
              @click="reloadPlugin(p.id)">{{ t('Reload plugin', '重新加载插件') }}</button>
          </div>
          <p v-if="p.sourceChanged || p.configChanged || p.loadError" class="mt-1 ml-6 text-meta text-warning" data-plugin-diagnostic>
            {{ [problem(p), p.sourceChanged && t('Source changed', '源码已更改'), p.configChanged && t('Check configuration', '配置有变化或无法读取')].filter(Boolean).join(' · ') }}
          </p>
          <p class="mt-0.5 ml-6 text-[12px] text-dim [overflow-wrap:anywhere]" data-plugin-description>{{ description(p) }}</p>
          <p v-if="p.toolViews?.length" class="mt-1 ml-6 text-meta text-muted [overflow-wrap:anywhere]" data-tool-views>
            {{ t('Tool views', '工具视图') }}: <code>{{ p.toolViews.map(v => oneLine(v)).join(', ') }}</code>
          </p>
          <p v-if="p.toolViewRPCs?.length" class="mt-0.5 ml-6 text-meta text-muted [overflow-wrap:anywhere]" data-tool-view-rpcs>
            {{ t('Subsession RPC', '子会话 RPC') }}: <code>{{ p.toolViewRPCs.map(v => oneLine(v)).join(', ') }}</code>
          </p>
          <label v-for="w in widgetControls.get(p.id)" :key="w.kind + ':' + w.id"
            class="ml-6 flex min-h-8 cursor-pointer items-center gap-2 text-[13px] max-md:min-h-11" :title="w.id">
            <input type="checkbox" class="size-4 shrink-0 accent-accent"
              :data-widget-toggle="w.kind + ':' + w.id" :data-meter-toggle="w.kind === 'meter' ? '' : undefined"
              :checked="w.kind === 'sidebar' ? sidebarVisible(w.id) : enabled(`${w.kind}:${w.id}`)"
              @change="w.kind === 'sidebar' ? toggleSidebarWidget(w.id) : toggleWidget(`${w.kind}:${w.id}`)" />
            <span class="[overflow-wrap:anywhere]">{{ widgetLabel(p.id, w) }}</span>
          </label>
        </li>
      </ul>
    </template>
  </div>
</template>
