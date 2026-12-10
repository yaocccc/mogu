import { registerCommand, registerRegion } from '@/ext'
import { daemons, openDaemonPanel, profileLabel, switchTo } from '@/stores/daemons'
import { hostPort } from '@/lib/daemonurl'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import DaemonConnect from './DaemonConnect.vue'
import DaemonSwitcher from './DaemonSwitcher.vue'

/**
 * Saved daemons: the switcher at the left of the sidebar footer (region
 * "sidebar.daemon") and the connect screen's list and forms (region
 * "connect"). One daemon is connected at a time. Command: /daemon.
 */
export function install(): void {
  registerRegion('sidebar.daemon', DaemonSwitcher)
  registerRegion('connect', DaemonConnect)
  registerCommand({
    name: 'daemon',
    args: '[name]',
    description: () => t('Switch to another saved daemon, or add one', '切换到其他已保存的 daemon，或添加一个'),
    run: async ({ args }) => {
      const want = args.trim().toLowerCase()
      if (!want) return openDaemonPanel()
      const p = daemons.profiles.find((q) => profileLabel(q).toLowerCase() === want || hostPort(q.url) === want || q.url === args.trim())
      if (!p) {
        toast('warning', t('No saved daemon is called ', '没有名为 ') + args.trim() + t('', ' 的已保存 daemon'))
        return openDaemonPanel()
      }
      try {
        await switchTo(p.id)
      } catch {
        /* the connect screen explains it */
      }
    },
    order: 60,
  })
}
