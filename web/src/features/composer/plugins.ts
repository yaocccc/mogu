import { watch } from 'vue'
import { viewRequest } from '@/features/plugins/views'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { isUnknownOutcome } from '@/protocol/errors'
import { Methods } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { pluginCommands, wasPluginCommand } from '@/stores/daemon'
import { bindingKey, needsNextTurn } from '@/stores/routes'
import { activeTab, getTab, sessionAction, setDraft, tabMeta, type Tab } from '@/stores/sessions'
import { toast, ui } from '@/stores/ui'
import { submit } from './actions'
import { attachmentsOf, composer, loadCommands, ownerCommands } from './state'
import type { SlashSource } from './completion'

export const pluginPrefix = 'plugin:'

export function isPluginCommand(name: string): boolean {
  return name.startsWith(pluginPrefix) || pluginCommands.value.has(name) || wasPluginCommand(name)
}

export function pluginSources(query: string, builtins: Set<string>): SlashSource[] {
  const out: SlashSource[] = []
  for (const [name, full] of pluginCommands.value) {
    if (name !== full) continue
    const [id, short] = name.split('.')
    const qualify = query.startsWith(id + '.') || builtins.has(short) || !pluginCommands.value.get(short)
    out.push({
      name: query.startsWith(pluginPrefix) ? pluginPrefix + name : qualify ? name : short,
      description: t('Plugin command', '插件命令'), source: 'plugin · ' + id, runnable: true,
    })
  }
  return out
}

export async function runPlugin(tab: Tab, text: string, command: string, next?: boolean): Promise<void> {
  const full = command.startsWith(pluginPrefix)
  const name = full ? command.slice(pluginPrefix.length) : pluginCommands.value.get(command)
  if (name === null) {
    toast('warning', t('Multiple plugins: use /id.' + command, '多个插件同名，请使用 /id.' + command))
    return
  }
  if (!name || pluginCommands.value.get(name) !== name) {
    toast('warning', t('Plugin command unavailable', '插件命令不可用'))
    return
  }
  if (attachmentsOf(tab.id).length) {
    toast('warning', t('Plugin commands accept text only', '插件命令只接受文本'))
    return
  }
  const { cwd, logicalId } = tab
  const key = bindingKey(tab)
  const sameTab = () => getTab(tab.id) === tab && bindingKey(tab) === key && tab.cwd === cwd && tab.logicalId === logicalId
  const request = viewRequest(() => sameTab() && connection.state === 'open' && pluginCommands.value.has(name) &&
    !composer.panelTab)
  const scope = tab.phase === 'ready' && tab.session && tab.snapshot
    ? { session: tab.session, bindingEpoch: tab.snapshot.meta.bindingEpoch ?? 0 } : undefined
  setDraft(tab.id, '')
  // Even if the user erases their next draft (or runs another command), the
  // old reply no longer owns the empty editor.
  let edited = false
  const canInsert = () => !edited && !tab.draft && !attachmentsOf(tab.id).length
  const stop = watch(() => tab.draft, () => { edited = true }, { flush: 'sync', once: true })
  // Only the typed slash path supplies a send intent. Pin its owner before Lua runs.
  const owner = sessionAction(tab, 'commands')?.key
  const route = tabMeta(tab)?.activeRoute
  const eligible = () => {
    const meta = tabMeta(tab)
    return next !== undefined && !!owner && request.active() && activeTab.value === tab && canInsert() &&
      pluginCommands.value.get(full ? name : command) === name && sessionAction(tab, 'commands')?.key === owner &&
      !!logicalId && meta?.logicalId === logicalId &&
      !!route && meta.activeRoute === route && meta.selectedRoute === route && !needsNextTurn(tab)
  }
  let valid = eligible()
  const stopForward = watch(eligible, () => { valid = false }, { flush: 'sync', once: true })
  let submitted = false
  try {
    const args = text.trim().slice(command.length + 1).trim()
    const result = await call(Methods.PluginsRun, { name, args, ...scope })
    if (result.forwardNative === true) {
      const local = name.split('.')[1]
      const markerOnly = !result.editor && !result.notify && result.open == null
      if (markerOnly && valid && eligible()) await loadCommands(tab)
      const current = () => markerOnly && valid && eligible() &&
        ownerCommands(tab).some(c => c.name === local && c.source === 'extension')
      if (owner && current()) {
        // Bypass slash dispatch. Once submitted, only normal receipt handling may recover input.
        await submit(tab, '/' + local + (args ? ' ' + args : ''), next, {
          owner, current, onSubmit: () => { submitted = true },
        })
        if (submitted) return
      } else toast('warning', t('Native command unavailable; not sent', '原生命令不可用，未发送'))
      if (sameTab() && canInsert()) setDraft(tab.id, text)
      return
    }
    if (activeTab.value !== tab || !sameTab() || !pluginCommands.value.has(name)) return
    const editor = plainLines(result.editor)
    const draftAvailable = canInsert()
    if (editor && !draftAvailable) {
      toast('warning', t('Plugin result not inserted: draft changed', '草稿已修改，未填入插件结果'))
      return
    }
    const message = oneLine(result.notify)
    if (message) toast('info', message, { title: name })
    if (editor) setDraft(tab.id, editor)
    const opened = draftAvailable && request.present(result)
    if (editor && !opened && !ui.layers.length) ui.inputFocus++
  } catch (e) {
    // A transport loss rejects the request after leaving the open state.
    // Only restore the original text; never repeat a possibly executed command.
    if (submitted || !sameTab()) return
    if (canInsert()) setDraft(tab.id, text)
    toast('error', isUnknownOutcome(e)
      ? t('Plugin command outcome unknown; not retried', '插件命令结果未知，未重试')
      : t('Plugin command failed; not retried', '插件命令执行失败，未重试'))
  } finally {
    request.stop()
    stopForward()
    stop()
  }
}
