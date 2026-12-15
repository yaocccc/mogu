import { reactive } from 'vue'
import { once } from '@/lib/once'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { errorMessage } from '@/protocol/errors'
import { Events, Methods } from '@/protocol/types'
import type { PluginInfo, PluginList, PluginUsageSource } from '@/protocol/types'
import { call, connection, onEvent, onReady, onReset } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { toast } from '@/stores/ui'

/**
 * Plugin settings (pluginSettingsV1): the daemon's plugins and the usage
 * sources of usage plugins. The list is fetched only while the settings
 * section is on screen, refetched on plugins.changed and on every new
 * connection; replies from an older request or connection are dropped.
 * Writes are never resent: a toggle stays disabled until its reply.
 */
export const pluginSettings = reactive({
  plugins: [] as PluginInfo[],
  sources: [] as PluginUsageSource[],
  loaded: false,
  error: '',
  /** Keys (pluginKey / sourceKey) of writes waiting for their reply. */
  pending: new Set<string>(),
})

export const supportsPluginSettings = () =>
  connection.state === 'open' && daemon.info?.features?.includes('pluginSettingsV1') === true

export const pluginKey = (id: string) => JSON.stringify([id])
export const sourceKey = (s: Pick<PluginUsageSource, 'id' | 'instanceId' | 'provider' | 'item'>) =>
  JSON.stringify([s.id, s.instanceId, s.provider, s.item])

/** Display text of a source: the daemon's label as one line of plain text. */
export function sourceLabel(s: PluginUsageSource): string {
  return oneLine(s.label) || [s.instanceId, s.provider, s.item].map((p) => oneLine(p)).filter(Boolean).join(' · ')
}

let viewers = 0
// Bumped on every connection change: replies of an older epoch are ignored.
let epoch = 0
// Every request takes a number; a reply older than the last applied one is stale.
let issued = 0
let applied = 0

const str = (v: unknown): v is string => typeof v === 'string'

function apply(v: PluginList | undefined, ver: number, ep: number): boolean {
  if (ep !== epoch || ver < applied || !supportsPluginSettings()) return false
  applied = ver
  const plugins = (Array.isArray(v?.plugins) ? v.plugins : []).filter((p) => p && str(p.id) && p.id !== '')
  const ids = new Set(plugins.map((p) => p.id))
  const seen = new Set<string>()
  const sources: PluginUsageSource[] = []
  for (const s of Array.isArray(v?.usageSources) ? v.usageSources : []) {
    if (!s || !str(s.id) || !str(s.instanceId) || !str(s.provider) || !str(s.item) || !ids.has(s.id)) continue
    const key = sourceKey(s)
    if (seen.has(key)) continue
    seen.add(key)
    sources.push(s)
  }
  pluginSettings.plugins = plugins
  pluginSettings.sources = sources
  pluginSettings.loaded = true
  pluginSettings.error = ''
  return true
}

/** refreshPluginSettings fetches the list, if the section is shown. */
export async function refreshPluginSettings(): Promise<void> {
  if (!viewers || !supportsPluginSettings()) return
  const ep = epoch
  const ver = ++issued
  try {
    apply(await call(Methods.PluginsList), ver, ep)
  } catch (e) {
    if (ep === epoch && ver >= applied) pluginSettings.error = errorMessage(e)
  }
}

async function write(key: string, send: () => Promise<PluginList>, reload = false): Promise<void> {
  if (pluginSettings.pending.has(key) || !supportsPluginSettings()) return
  const ep = epoch
  const ver = ++issued
  pluginSettings.pending.add(key)
  try {
    apply(await send(), ver, ep)
    if (reload && ep === epoch) toast('info', t('Plugin reloaded', '插件已重载'))
  } catch (e) {
    if (ep !== epoch) return
    toast('warning', reload ? t('Reload not confirmed. Refreshing status.', '重载未确认，正在刷新状态。')
      : t('Plugin setting not changed: ', '插件设置未更改：') + errorMessage(e))
    void refreshPluginSettings()
  } finally {
    if (ep === epoch) pluginSettings.pending.delete(key)
  }
}

export function reloadPlugin(id: string): Promise<void> {
  if (!daemon.info?.features?.includes('pluginReloadV1') ||
      !pluginSettings.plugins.some(p => p.id === id && p.enabled && p.available)) return Promise.resolve()
  return write(pluginKey(id), () => call(Methods.PluginsReload, { id }), true)
}

export function setPluginEnabled(id: string, enabled: boolean): Promise<void> {
  return write(pluginKey(id), () => call(Methods.PluginsSetEnabled, { id, enabled }))
}

export function setUsageSource(s: PluginUsageSource, enabled: boolean): Promise<void> {
  const { id, instanceId, provider, item } = s
  return write(sourceKey(s), () => call(Methods.PluginsSetUsageSource, { id, instanceId, provider, item, enabled }))
}

/** The settings section calls this when it mounts (true) and unmounts (false). */
export function setPluginSettingsVisible(on: boolean): void {
  viewers = Math.max(0, viewers + (on ? 1 : -1))
  if (on && viewers === 1) void refreshPluginSettings()
}

function clear() {
  epoch++
  pluginSettings.plugins = []
  pluginSettings.sources = []
  pluginSettings.loaded = false
  pluginSettings.error = ''
  pluginSettings.pending.clear()
}

export const installPluginSettings = once(() => {
  onReady(() => {
    clear()
    // After every ready hook ran: the daemon store sets the new info.
    queueMicrotask(() => void refreshPluginSettings())
  })
  onReset(clear)
  onEvent(Events.PluginsChanged, () => void refreshPluginSettings())
})
