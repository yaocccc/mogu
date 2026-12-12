import { registerBuiltin, registerRegion, registerSettingsSection, runCommand } from '@/ext'
import { openLayer } from '@/stores/ui'
import { t } from '@/lib/i18n'
import EmptyMain from './EmptyMain.vue'
import DashboardSection from './DashboardSection.vue'
import HelpModal from './HelpModal.vue'
import { loadDashboardPrefs } from './layout'
import { installDashboardState } from './state'

/**
 * The dashboard (home view of empty tabs), its settings section and help.
 * Commands: /dashboard (opens its settings), /help.
 */
export function install(): void {
  loadDashboardPrefs()
  installDashboardState()
  registerRegion('main.empty', EmptyMain)
  registerSettingsSection({ id: 'dashboard', title: () => t('Dashboard', '首页'), component: DashboardSection, order: 50 })
  registerBuiltin('dashboard', ['Choose and order the dashboard widgets', '选择并排列首页组件'],
    ({ tab }) => void runCommand('/setting dashboard', tab))
  registerBuiltin('help', ['Keys and commands', '按键与命令'], () => void openLayer(HelpModal))
}
