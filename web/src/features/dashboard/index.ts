import { registerBuiltin, registerRegion, registerSettingsSection } from '@/ext'
import { openLayer } from '@/stores/ui'
import { t } from '@/lib/i18n'
import EmptyMain from './EmptyMain.vue'
import DashboardSection from './DashboardSection.vue'
import HelpModal from './HelpModal.vue'
import { loadDashboardPrefs } from './layout'
import { installDashboardState } from './state'

/**
 * The dashboard (home view of empty tabs), its settings section and help.
 * Command: /help.
 */
export function install(): void {
  loadDashboardPrefs()
  installDashboardState()
  registerRegion('main.empty', EmptyMain)
  registerSettingsSection({ id: 'dashboard', title: () => t('Dashboard', '首页'), component: DashboardSection, order: 50 })
  registerBuiltin('help', ['Keys and commands', '按键与命令'], () => void openLayer(HelpModal))
}
