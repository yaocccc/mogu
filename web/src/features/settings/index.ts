import { registerBuiltin, registerSettingsSection } from '@/ext'
import { t } from '@/lib/i18n'
import { openLayer, ui } from '@/stores/ui'
import SettingsModal from './SettingsModal.vue'
import AppearanceSection from './AppearanceSection.vue'
import ConnectionSection from './ConnectionSection.vue'
import PluginsSection from './PluginsSection.vue'
import { installPluginSettings } from './plugins'

/** Opens the settings dialog, optionally on a specific group. */
function openSettings(section = ''): void {
  if (ui.layers.some((l) => l.component === SettingsModal)) return
  openLayer(SettingsModal, section ? { section } : {})
}

/**
 * Settings: language, theme, sidebar side and the daemon connection, plus
 * the sections other features register (the dashboard adds its own).
 * Command: /setting [section].
 */
export function install(): void {
  registerBuiltin('setting', ['Settings: language, theme, sidebar, dashboard, plugins, connection', '设置：语言、主题、侧栏、首页、插件、连接'],
    ({ args }) => openSettings(args), { args: '[section]' })
  registerSettingsSection({ id: 'appearance', title: () => t('Appearance', '外观'), component: AppearanceSection, order: 0 })
  installPluginSettings()
  registerSettingsSection({ id: 'plugins', title: () => t('Plugins', '插件'), component: PluginsSection, order: 90 })
  registerSettingsSection({ id: 'connection', title: () => t('Connection', '连接'), component: ConnectionSection, order: 100 })
}
