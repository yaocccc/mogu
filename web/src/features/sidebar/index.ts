import { registerCommand, registerRegion } from '@/ext'
import { tabTitle } from '@/stores/sessions'
import { setSidebarHidden, setSidebarSide, toast, ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import Sidebar from './Sidebar.vue'
import { askDelete, askRename, openProjectPicker, openResume, renameSession, revealSidebar, tabTarget } from './actions'

/**
 * The sidebar: projects, New session, open sessions, history (RECENTS)
 * with fork threads and live state, Todo and plan usage. Commands:
 * /project, /resume, /name, /delete, /sidebar.
 */
export function install(): void {
  registerRegion('sidebar', Sidebar)

  registerCommand({
    name: 'project',
    description: () => t('Choose, add or manage projects in the sidebar', '在侧栏选择、添加或管理项目'),
    run: () => openProjectPicker(),
    order: 40,
  })
  registerCommand({
    name: 'resume',
    description: () => t('Browse and resume past sessions of this project', '浏览并恢复当前项目的历史会话'),
    run: () => openResume(),
    order: 41,
  })
  registerCommand({
    name: 'name',
    args: '[name]',
    description: () => t('Rename the current session', '重命名当前会话'),
    run: async ({ tab, args }) => {
      const target = tabTarget(tab, tab ? tabTitle(tab) : '')
      if (!target) return
      if (!args || (!target.file && !target.logicalId)) return askRename(target)
      try {
        await renameSession(target, args.replace(/\s+/g, ' '))
      } catch (e) {
        toast('error', t('Cannot rename: ', '无法重命名：') + (e instanceof Error ? e.message : String(e)))
      }
    },
    order: 42,
  })
  registerCommand({
    name: 'delete',
    description: () => t('Delete the current session permanently (asks first)', '永久删除当前会话（需确认）'),
    run: ({ tab }) => askDelete(tabTarget(tab, tab ? tabTitle(tab) : '')),
    order: 43,
  })
  registerCommand({
    name: 'sidebar',
    args: '[left|right]',
    description: () => t('Show or hide the sidebar; with left or right, move it there (saved)', '显示或隐藏侧栏；带 left 或 right 时移到该侧（会保存）'),
    run: ({ args }) => {
      const a = args.toLowerCase()
      if (a === 'left' || a === 'right') {
        setSidebarSide(a)
        revealSidebar()
      } else if (a) {
        toast('warning', t('Usage: /sidebar [left|right]', '用法：/sidebar [left|right]'))
      } else if (narrow.value) {
        ui.drawerOpen = !ui.drawerOpen
      } else {
        setSidebarHidden(!ui.sidebarHidden)
      }
    },
    order: 44,
  })
}
