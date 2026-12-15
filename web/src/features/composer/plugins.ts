import { markRaw, watch } from 'vue'
import { panelDocument } from '@/features/plugins/panel'
import PluginPanelModal from '@/features/plugins/PluginPanelModal.vue'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { isUnknownOutcome } from '@/protocol/errors'
import { Methods } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon, pluginCommands, wasPluginCommand } from '@/stores/daemon'
import { bindingKey } from '@/stores/routes'
import { activeTab, getTab, setDraft, type Tab } from '@/stores/sessions'
import { closeLayer, openLayer, toast, ui } from '@/stores/ui'
import { attachmentsOf, composer } from './state'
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

let latestRun = 0

export async function runPlugin(tab: Tab, text: string, command: string): Promise<void> {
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
  const run = ++latestRun
  const current = () => activeTab.value === tab && sameTab() && connection.state === 'open' &&
    daemon.info?.features?.includes('pluginPanelsV1') === true
  const scope = current() && tab.phase === 'ready' && tab.session && tab.snapshot
    ? { session: tab.session, bindingEpoch: tab.snapshot.meta.bindingEpoch ?? 0 } : undefined
  // Switching away and back, or opening another dialog during the request,
  // permanently retires this opportunity to present a panel.
  const available = () => current() && !composer.panelTab && !ui.layers.length
  let pending = available()
  const retire = pending && watch(available, () => { pending = false }, { flush: 'sync', once: true })
  setDraft(tab.id, '')
  // Even if the user erases their next draft (or runs another command), the
  // old reply no longer owns the empty editor.
  let edited = false
  const canInsert = () => !edited && !tab.draft && !attachmentsOf(tab.id).length
  const stop = watch(() => tab.draft, () => { edited = true }, { flush: 'sync', once: true })
  try {
    const args = text.trim().slice(command.length + 1).trim()
    const result = await call(Methods.PluginsRun, { name, args, ...scope })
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
    if (result.panel && draftAvailable && pending && run === latestRun && available()) {
      const panel = panelDocument(result.panel)
      if (panel) {
        const id = openLayer(PluginPanelModal, { panel: markRaw(panel) })
        // Stop tracking on dismissal; never close a different layer.
        watch(() => current() && !composer.panelTab && ui.layers.length === 1 && ui.layers[0].id === id,
          () => closeLayer(id), { flush: 'sync', once: true })
      }
    }
    if (editor && !ui.layers.length) ui.inputFocus++
  } catch (e) {
    // A transport loss rejects the request after leaving the open state.
    // Only restore the original text; never repeat a possibly executed command.
    if (!sameTab()) return
    if (canInsert()) setDraft(tab.id, text)
    toast('error', isUnknownOutcome(e)
      ? t('Plugin command outcome unknown; not retried', '插件命令结果未知，未重试')
      : t('Plugin command failed; not retried', '插件命令执行失败，未重试'))
  } finally {
    if (retire) retire()
    stop()
  }
}
