import { watch } from 'vue'
import { registerBuiltin, registerRegion, registerSettingsSection } from '@/ext'
import { pluginMeters } from '@/stores/pluginMeters'
import { openLayer } from '@/stores/ui'
import { t } from '@/lib/i18n'
import EmptyMain from './EmptyMain.vue'
import DashboardSection from './DashboardSection.vue'
import HelpModal from './HelpModal.vue'
import { enabled, loadDashboardPrefs } from './layout'
import { dash, installDashboardState } from './state'

/**
 * The dashboard (home view of empty tabs), its settings section and help.
 * Command: /help.
 */
export function install(): void {
  loadDashboardPrefs()
  installDashboardState()
  // Tell the plugin settings which plugins have meters and whether the widget is on.
  watch(() => {
    const cards = dash.data?.pluginMeters
    return Array.isArray(cards) ? [...new Set(cards.flatMap((c) => (c && typeof c.id === 'string' && c.id ? [c.id] : [])))] : []
  }, (ids) => { pluginMeters.reported = ids }, { immediate: true })
  watch(() => enabled('plugin-meters'), (on) => { pluginMeters.widgetOn = on }, { immediate: true })
  registerRegion('main.empty', EmptyMain)
  registerSettingsSection({ id: 'dashboard', title: () => t('Dashboard', '首页'), component: DashboardSection, order: 50 })
  registerBuiltin('help', ['Keys and commands', '按键与命令'], () => void openLayer(HelpModal))
}
