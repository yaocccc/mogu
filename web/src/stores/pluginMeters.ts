import { reactive } from 'vue'
import { loadPref, savePref } from './prefs'

/**
 * Per-plugin Dashboard meter preferences of this browser. The dashboard's
 * "plugin-meters" widget stays the global switch; hiding a plugin here only
 * filters its meter cards on this client and never changes subscriptions,
 * the sidebar footer or other plugins. The dashboard feature reports which
 * plugins sent meters and whether the widget is on, so the settings can
 * offer the switch without importing the dashboard.
 */
const KEY = 'hiddenPluginMeters'

/** The local control stays available even on daemons without a plugin catalog. */
export const PLAN_USAGE_PLUGIN = 'planUsage'

function load(): string[] {
  const v = loadPref<unknown>(KEY, [])
  return Array.isArray(v) ? [...new Set(v.filter((s): s is string => typeof s === 'string' && s !== ''))] : []
}

export const pluginMeters = reactive({
  hidden: load(),
  /** Plugin IDs with meter cards in the current dashboard snapshot. */
  reported: [] as string[],
  /** The dashboard's global plugin meters widget. */
  widgetOn: true,
})

export const pluginMetersVisible = (id: string) => !pluginMeters.hidden.includes(id)

/** Whether id has (or may have) Dashboard meters. */
export const hasPluginMeters = (id: string) =>
  id === PLAN_USAGE_PLUGIN || pluginMeters.hidden.includes(id) || pluginMeters.reported.includes(id)

export function togglePluginMeters(id: string): void {
  const hidden = pluginMeters.hidden.includes(id) ? pluginMeters.hidden.filter((h) => h !== id) : [...pluginMeters.hidden, id]
  pluginMeters.hidden = hidden
  savePref(KEY, hidden)
}
