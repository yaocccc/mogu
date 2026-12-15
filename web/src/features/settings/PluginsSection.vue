<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { PluginInfo, PluginUsageSource, PluginWidget } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { LEGACY_QUOTA_PLUGIN, pluginWidgets, QUOTA_PLUGIN, sidebarVisible, toggleSidebarWidget, widgetTitle } from '@/stores/pluginWidgets'
import { dashPrefs, enabled, toggleWidget } from '../dashboard/layout'
import {
  pluginKey, pluginSettings, refreshPluginSettings, setPluginEnabled, setPluginSettingsVisible, setUsageSource,
  sourceKey, sourceLabel, supportsPluginSettings,
} from './plugins'

/**
 * Plugins of the connected daemon: state, on/off, and for usage plugins one
 * switch per reported usage source. These changes are daemon-wide (saved in
 * the daemon's mogud.json), so they affect every client of that daemon.
 * Widget switches are local. Dashboard switches share the layout setting.
 */
onMounted(() => setPluginSettingsVisible(true))
onBeforeUnmount(() => setPluginSettingsVisible(false))

const open = computed(() => connection.state === 'open')
const supported = computed(supportsPluginSettings)
const host = computed(() => oneLine(daemon.info?.hostname))
// No catalog to show: offline, an older daemon or a failed first read.
const fallback = computed(() => !supported.value || (!pluginSettings.loaded && !!pluginSettings.error))
const fallbackMeter = computed(() => pluginWidgets.value.has(`meter:${LEGACY_QUOTA_PLUGIN}`) &&
  !pluginWidgets.value.has(`meter:${QUOTA_PLUGIN}`) ? LEGACY_QUOTA_PLUGIN : QUOTA_PLUGIN)

function status(p: PluginInfo): string {
  if (!p.available) return t('Source missing', '源文件缺失')
  if (p.active) return t('Running', '运行中')
  return p.enabled ? t('Not running', '未运行') : t('Off', '已停用')
}
const warn = (p: PluginInfo) => !p.available || p.enabled !== p.active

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

const sourcesOf = (id: string) => pluginSettings.sources.filter((s) => s.id === id)
const sourceId = (s: PluginUsageSource) => [s.instanceId, s.provider, s.item].map((p) => oneLine(p)).join(' / ')

const widgetControls = computed(() => {
  const groups = new Map<string, PluginWidget[]>()
  for (const w of pluginWidgets.value.values()) {
    const id = w.id.split('.')[0]
    if (!groups.has(id)) groups.set(id, [])
    groups.get(id)!.push(w)
  }
  // Quota can be configured while inactive. Preserve the local
  // switches for previously hidden meters on a legacy daemon as well.
  for (const { id } of pluginSettings.plugins) {
    const rows = groups.get(id) ?? []
    const quota = id === QUOTA_PLUGIN || id === LEGACY_QUOTA_PLUGIN
    if (!rows.some(w => w.kind === 'meter') && (quota ||
        (!daemon.info?.pluginWidgets && dashPrefs.layout.some(w => w.id === `meter:${id}` && w.hidden)))) {
      rows.push({ id, kind: 'meter', title: quota ? 'QUOTA' : id })
      groups.set(id, rows)
    }
  }
  return groups
})

function widgetLabel(plugin: string, widget: PluginWidget) {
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
function toggleSource(e: Event, s: PluginUsageSource) {
  ;(e.target as HTMLInputElement).checked = s.enabled
  void setUsageSource(s, !s.enabled)
}
</script>

<template>
  <div class="space-y-3 text-sm" data-testid="settings-plugins">
    <p v-if="!open" class="text-[13px] text-dim">{{ t('Not connected', '未连接') }}</p>
    <p v-else-if="!supported" class="text-[13px] text-dim">{{ t('This daemon cannot manage plugins here. Update mogud to enable this feature.', '此 daemon 不支持在这里管理插件，请升级 mogud。') }}</p>
    <div v-else class="flex items-start gap-3">
      <div class="min-w-0 flex-1 space-y-1 text-[12px] text-warning [overflow-wrap:anywhere]">
        <p v-if="!fallback" data-testid="plugins-scope">
          {{ t('Plugin and usage source switches affect all clients of ' + (host || 'this daemon') + '. Dashboard and sidebar visibility settings only affect this browser.',
               '插件和用量来源开关会影响连接到 ' + (host || '此 daemon') + ' 的所有客户端。首页和侧栏的显示设置只影响本浏览器。') }}
        </p>
        <p v-if="pluginSettings.error" data-testid="plugins-error">{{ oneLine(pluginSettings.error) }}</p>
      </div>
      <button type="button" class="shrink-0 text-[12px] text-accent hover:underline" data-plugins-refresh
        @click="refreshPluginSettings()">{{ t('Refresh', '刷新') }}</button>
    </div>
    <template v-if="!fallback">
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
          <p class="mt-0.5 ml-6 text-[12px] text-dim [overflow-wrap:anywhere]" data-plugin-description>{{ description(p) }}</p>
          <label v-for="w in widgetControls.get(p.id)" :key="w.kind + ':' + w.id"
            class="ml-6 flex min-h-8 cursor-pointer items-center gap-2 text-[13px] max-md:min-h-11" :title="w.id">
            <input type="checkbox" class="size-4 shrink-0 accent-accent"
              :data-widget-toggle="w.kind + ':' + w.id" :data-meter-toggle="w.kind === 'meter' ? '' : undefined"
              :checked="w.kind === 'sidebar' ? sidebarVisible(w.id) : enabled(`${w.kind}:${w.id}`)"
              @change="w.kind === 'sidebar' ? toggleSidebarWidget(w.id) : toggleWidget(`${w.kind}:${w.id}`)" />
            <span class="[overflow-wrap:anywhere]">{{ widgetLabel(p.id, w) }}</span>
          </label>
          <ul v-if="p.usage" class="mt-1 ml-6 space-y-1" data-usage-sources>
            <li v-if="!sourcesOf(p.id).length" class="text-[12px] text-dim">{{ t('No usage sources reported', '暂无用量来源') }}</li>
            <li v-for="s in sourcesOf(p.id)" :key="sourceKey(s)" :data-source="sourceKey(s)">
              <label class="flex items-center gap-2 text-[13px]" :title="sourceId(s)">
                <input type="checkbox" class="size-4 shrink-0 accent-accent" data-source-toggle
                  :checked="s.enabled" :disabled="pluginSettings.pending.has(sourceKey(s))" @change="toggleSource($event, s)" />
                <span class="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3 [overflow-wrap:anywhere]">
                  <span :class="s.enabled ? 'text-fg' : 'text-dim'" data-source-label>{{ sourceLabel(s) }}</span>
                  <span class="font-mono text-[11px] text-dim" data-source-id>{{ sourceId(s) }}</span>
                </span>
              </label>
            </li>
          </ul>
        </li>
      </ul>
    </template>
    <div v-else class="space-y-0.5" data-plugin-fallback>
      <label class="flex items-center gap-2 text-[13px]">
        <input type="checkbox" class="size-4 accent-accent" data-meter-toggle
          :checked="enabled(`meter:${fallbackMeter}`)" @change="toggleWidget(`meter:${fallbackMeter}`)" />
        <span>{{ t('Show QUOTA on Dashboard (this browser)', '在首页显示 QUOTA（本浏览器）') }}</span>
      </label>
    </div>
  </div>
</template>
