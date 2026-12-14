import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { LocalCodes, errorCode, isUnknownOutcome } from '@/protocol/errors'
import { Codes, Methods } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { toast } from '@/stores/ui'

/**
 * /reload asks the chat daemon to reread its own mogud.json and enabled
 * plugins (for every client). No session, no prompt, never retried. The
 * reply only shows a notice, and only while the same connection is open.
 */
export async function reloadDaemon(args: string): Promise<void> {
  if (args.trim()) {
    toast('warning', t('Usage: /reload (no arguments)', '用法：/reload（不带参数）'))
    return
  }
  const generation = connection.generation
  try {
    const r = await call(Methods.DaemonReload)
    if (connection.generation !== generation) return
    const plugins = Array.isArray(r?.plugins) ? r.plugins.length : 0
    const errors = (Array.isArray(r?.errors) ? r.errors : []).map(oneLine).filter(Boolean)
    const done = t('mogud config and plugins reloaded: ', 'mogud 配置和插件已重载：') + plugins + t(' active', ' 个插件运行中')
    if (errors.length) toast('warning', errors.join('; '), { title: done + t(' (some plugins failed to load)', '（部分插件加载失败）') })
    else toast('info', done)
  } catch (e) {
    const code = errorCode(e)
    if (code === Codes.Busy) toast('warning', t('A reload is already running', '已有重载正在进行'))
    else if (code === LocalCodes.NotConnected) toast('error', t('Not connected; nothing reloaded', '未连接，未重载'))
    else if (code === Codes.UnknownMethod) toast('error', t('This mogud does not support /reload; restart it or send SIGHUP', '此 mogud 不支持 /reload，请重启或发送 SIGHUP'))
    else if (isUnknownOutcome(e)) toast('error', t('Reload outcome unknown; not retried', '重载结果未知，未重试'))
    else if (code === Codes.Backend) toast('error', t('mogud.json is invalid or unreadable; kept the current configuration', 'mogud.json 无效或无法读取，已保留当前配置'))
    else toast('error', t('Reload failed; not retried', '重载失败，未重试'))
  }
}
