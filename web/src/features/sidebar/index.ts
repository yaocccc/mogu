import { registerBuiltin, registerRegion } from '@/ext'
import { tabTitle } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import Sidebar from './Sidebar.vue'
import TodoPanel from './TodoPanel.vue'
import { askDelete, askRename, openProjectPicker, openResume, renameSession, tabTarget } from './actions'

/**
 * The sidebar: projects, New session, open sessions, history (RECENTS)
 * with fork threads and live state, and the plan above the composer. Commands:
 * /project, /resume, /name, /delete.
 */
export function install(): void {
  registerRegion('sidebar', Sidebar)
  // TodoPanel selects the active session's view directly above WorkingLine (200).
  registerRegion('composer.above', TodoPanel, { order: 195 })

  registerBuiltin('project', ['Choose, add or manage projects in the sidebar', '在侧栏选择、添加或管理项目'], openProjectPicker, { order: 40 })
  registerBuiltin('resume', ['Browse and resume past sessions of this project', '浏览并恢复当前项目的历史会话'], openResume, { order: 41 })
  registerBuiltin('name', ['Rename the current session', '重命名当前会话'], async ({ tab, args }) => {
    const target = tabTarget(tab, tab ? tabTitle(tab) : '')
    if (!target) return
    if (!args || (!target.file && !target.logicalId)) return askRename(target)
    try {
      await renameSession(target, args.replace(/\s+/g, ' '))
    } catch (e) {
      toast('error', t('Cannot rename: ', '无法重命名：') + (e instanceof Error ? e.message : String(e)))
    }
  }, { args: '[name]', order: 42 })
  registerBuiltin('delete', ['Delete the current session permanently (asks first)', '永久删除当前会话（需确认）'],
    ({ tab }) => askDelete(tabTarget(tab, tab ? tabTitle(tab) : '')), { order: 43 })
}
