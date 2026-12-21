import { registerBuiltin, registerSettingsSection } from '@/ext'
import { t } from '@/lib/i18n'
import { openLayer, ui } from '@/stores/ui'
import SettingsModal from './SettingsModal.vue'
import AppearanceSection from './AppearanceSection.vue'
import SidebarSection from './SidebarSection.vue'
import ConnectionSection from './ConnectionSection.vue'
import UsageSection from './UsageSection.vue'
import BackendToolsSection from './BackendToolsSection.vue'
import PluginsSection from './PluginsSection.vue'
import { installPluginSettings } from './plugins'

function openSettings(): void {
  if (ui.layers.some((l) => l.component === SettingsModal)) return
  openLayer(SettingsModal)
}

/**
 * Settings: language, theme, sidebar side and the daemon connection, plus
 * the sections other features register (the dashboard adds its own).
 * Command: /setting.
 */
export function install(): void {
  registerBuiltin('setting', ['Settings: language, theme, sidebar, dashboard, plan quota, backend tools, plugins, connection', '设置：语言、主题、侧栏、首页、套餐额度、后端工具、插件、连接'],
    openSettings)
  registerSettingsSection({ id: 'appearance', title: () => t('Appearance', '外观'), component: AppearanceSection, order: 0 })
  registerSettingsSection({ id: 'sidebar', title: () => t('Sidebar', '侧栏'), component: SidebarSection, order: 10 })
  registerSettingsSection({ id: 'usage', title: () => t('Plan quota', '套餐额度'), component: UsageSection, order: 60 })
  registerSettingsSection({ id: 'backend-tools', title: () => t('Backend tools', '后端工具'), component: BackendToolsSection, order: 70 })
  installPluginSettings()
  registerSettingsSection({ id: 'plugins', title: () => t('Plugins', '插件'), component: PluginsSection, order: 90 })
  registerSettingsSection({ id: 'connection', title: () => t('Connection', '连接'), component: ConnectionSection, order: 100 })
}
