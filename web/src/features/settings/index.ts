import { registerCommand, registerSettingsSection } from '@/ext'
import { language, t } from '@/lib/i18n'
import { COLUMN_WIDTHS, isColumnWidth, openLayer, setColumnWidth, setLanguage, setTheme, toast, ui } from '@/stores/ui'
import SettingsModal from './SettingsModal.vue'
import AppearanceSection from './AppearanceSection.vue'
import ConnectionSection from './ConnectionSection.vue'
import { parseLanguage, parseTheme } from './args'
import { THEMES } from '@/styles/themes'

/** Opens the settings dialog, optionally scrolled to one section. */
function openSettings(section = ''): void {
  if (ui.layers.some((l) => l.component === SettingsModal)) return
  openLayer(SettingsModal, section ? { section } : {})
}

/**
 * Settings: language, theme, sidebar side and the daemon connection, plus
 * the sections other features register (the dashboard adds its own).
 * Commands: /setting [section], /theme [system|<theme>|list], /language [en|zh],
 * /width [760|900|1200].
 */
export function install(): void {
  registerCommand({
    name: 'setting',
    args: '[section]',
    description: () => t('Settings: language, theme, sidebar, dashboard, connection', '设置：语言、主题、侧栏、首页、连接'),
    run: (ctx) => openSettings(ctx.args),
  })
  registerCommand({
    name: 'theme',
    args: '[system|<theme>|list]',
    description: () => t('Change the color theme (/theme list names them all)', '切换配色主题（/theme list 列出全部）'),
    run: (ctx) => {
      if (!ctx.args) return openSettings('appearance')
      if (/^(list|ls|列表)$/i.test(ctx.args.trim())) {
        const names = ['system', ...THEMES.map((th) => th.id)].join(', ')
        return void toast('info', t('Themes: ', '主题：') + names, { ms: 12000 })
      }
      const theme = parseTheme(ctx.args)
      if (!theme) return void toast('warning', t('Unknown theme: ', '未知主题：') + ctx.args + t(' (see /theme list)', '（见 /theme list）'))
      setTheme(theme)
    },
  })
  registerCommand({
    name: 'language',
    args: '[en|zh]',
    description: () => t('Switch the interface language', '切换界面语言'),
    run: (ctx) => {
      if (!ctx.args) return setLanguage(language.value === 'zh' ? 'en' : 'zh')
      const l = parseLanguage(ctx.args)
      if (!l) return void toast('warning', t('Unknown language: ', '未知语言：') + ctx.args)
      setLanguage(l)
    },
  })
  registerCommand({
    name: 'width',
    args: '[760|900|1200]',
    description: () => t('Widest the conversation gets: 760, 900 or 1200 px (saved)', '对话区最大宽度：760、900 或 1200 px（会保存）'),
    run: (ctx) => {
      const n = ctx.args ? Number(ctx.args.replace(/px$/i, '')) : NaN
      if (!ctx.args) {
        // No argument: the next width, round.
        const i = COLUMN_WIDTHS.indexOf(ui.columnWidth)
        setColumnWidth(COLUMN_WIDTHS[(i + 1) % COLUMN_WIDTHS.length])
      } else if (isColumnWidth(n)) {
        setColumnWidth(n)
      } else {
        return void toast('warning', t('Usage: /width 760|900|1200', '用法：/width 760|900|1200'))
      }
      toast('info', t('Content width: ', '内容宽度：') + ui.columnWidth + 'px', { ms: 1800 })
    },
  })
  registerSettingsSection({ id: 'appearance', title: () => t('Appearance', '外观'), component: AppearanceSection, order: 0 })
  registerSettingsSection({ id: 'connection', title: () => t('Connection', '连接'), component: ConnectionSection, order: 100 })
}
