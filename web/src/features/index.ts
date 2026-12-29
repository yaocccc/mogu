import { registerBuiltin, type CommandContext } from '@/ext'
import { Events, type Notify } from '@/protocol/types'
import { liveSession } from '@/stores/daemon'
import { onEvent } from '@/stores/connection'
import { daemons, inWorkspace, openDaemonPanel, profileLabel, switchFromUI } from '@/stores/daemons'
import { abort, activeTab, sessionAction, sessions, startDraft, tabBySession, tabTitle } from '@/stores/sessions'
import { openLayer, toast, ui } from '@/stores/ui'
import { hostPort } from '@/lib/daemonurl'
import { cleanText } from '@/lib/format'
import { language, t } from '@/lib/i18n'
import { once } from '@/lib/once'
import { canCompact, compact } from './composer/actions'
import { reloadDaemon } from './composer/reload'
import { installComposerState, openPanel } from './composer/state'
import HelpModal from './help/HelpModal.vue'
import { installAnswers } from './dialogs/answers'
import { installClock } from './dialogs/clock'
import ForkPicker from './fork/ForkPicker.vue'
import { cannotFork, forkChoices, forkPending, hasForkSource } from './fork/fork'
import HandoffPicker from './handoff/HandoffPicker.vue'
import { cannotHandoff, handoffPending, hasHandoffSource } from './handoff/handoff'
import { localizedNotice, noticeLevel } from './notices/notice'
import SettingsModal from './settings/SettingsModal.vue'
import { installPluginSettings } from './settings/plugins'
import { askArchive, askDelete, askRename, openProjectPicker, openResume, renameSession, tabTarget } from './sidebar/actions'

/**
 * Ctrl+L opens the model panel of the active tab, as in the terminal
 * client, when the browser lets the page see it; /model and a click on the
 * model name always work. Dialogs and IME composition keep the key.
 */
const installModelKey = once(() => window.addEventListener('keydown', (e) => {
  if (!e.ctrlKey || e.altKey || e.metaKey || e.shiftKey || e.key.toLowerCase() !== 'l') return
  if (e.defaultPrevented || e.isComposing || ui.layers.length || !activeTab.value) return
  e.preventDefault()
  openPanel(activeTab.value)
}))

function showNotice(v: Notify | null | undefined): void {
  if (!v) return
  const text = cleanText(localizedNotice(v, language.value))
  if (!text) return
  const tab = tabBySession(v.session)
  const level = noticeLevel(v.level)
  const background = !tab || tab.id !== activeTab.value?.id
  if (background && level === 'info' && (tab?.delegatedBy || liveSession(v.session)?.delegatedBy)) return
  toast(level, text, { title: tab && background ? tabTitle(tab) : undefined })
}

function openSettings({ args }: CommandContext): void {
  if (ui.layers.some((l) => l.component === SettingsModal)) return
  openLayer(SettingsModal, args === 'delegates' ? { initialSection: args } : {})
}

/**
 * Installs app-wide state listeners, keyboard hooks and built-in /slash commands.
 */
export const installFeatures = once(() => {
  installComposerState()
  installModelKey()
  installAnswers()
  installClock()
  installPluginSettings()

  onEvent(Events.SessionEditor, (v) => {
    queueMicrotask(() => {
      if (v?.session && tabBySession(v.session)?.id === sessions.activeId) ui.inputFocus++
    })
  })
  onEvent(Events.SessionNotify, (v) => showNotice(v as Notify))

  const hasSession = ({ tab }: CommandContext) => !!tab?.session
  registerBuiltin('help', ['Keys and commands', '按键与命令'], () => void openLayer(HelpModal))
  registerBuiltin('setting', ['Settings: language, theme, sidebar, plan quota, backend tools, subagents, plugins, connection', '设置：语言、主题、侧栏、套餐额度、后端工具、子会话、插件、连接'],
    openSettings)
  registerBuiltin('new', ['New session (a local draft until the first send)', '新建会话（首次发送前只是本地草稿）'],
    () => inWorkspace(startDraft), { order: 10 })
  registerBuiltin('model', ['Open the model panel (model, thinking level, Fastmode)', '打开模型面板（模型、思考档位、Fastmode）'],
    ({ tab }) => openPanel(tab ?? activeTab.value), { order: 20, available: ({ tab }) => !!tab })
  registerBuiltin('compact', ['Compact the context', '压缩上下文'],
    ({ tab, args }) => compact(tab, args), { args: '[instructions]', order: 40, available: ({ tab, args }) => canCompact(tab, args) })
  registerBuiltin('project', ['Choose, add or manage projects in the sidebar', '在侧栏选择、添加或管理项目'], openProjectPicker, { order: 40 })
  registerBuiltin('resume', ['Browse and resume past sessions', '浏览并恢复历史会话'], openResume, { order: 41 })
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
  registerBuiltin('archive', ['Archive the current session (asks first)', '归档当前会话（需确认）'],
    ({ tab }) => { if (tab?.logicalId) askArchive(tab.logicalId) },
    { order: 43, available: ({ tab }) => !!tab?.logicalId && !tabTarget(tab, '')?.archived })
  registerBuiltin('delete', ['Delete the current session permanently (asks first)', '永久删除当前会话（需确认）'],
    ({ tab }) => askDelete(tabTarget(tab, tab ? tabTitle(tab) : '')), { order: 44 })
  registerBuiltin('abort', ['Stop the current run', '中止当前运行'],
    ({ tab }) => { if (tab) void abort(tab.id) }, { order: 50, available: hasSession })
  registerBuiltin('daemon', ['Switch to another saved daemon, or add one', '切换到其他已保存的 daemon，或添加一个'], async ({ args }) => {
    const name = args.trim()
    if (!name) return openDaemonPanel()
    const want = name.toLowerCase()
    // Only fall back to case-insensitive names when no label or address matches exactly.
    const exact = daemons.profiles.filter(q => profileLabel(q) === name || hostPort(q.url) === want || q.url === name)
    const matches = exact.length ? exact : daemons.profiles.filter(q => profileLabel(q).toLowerCase() === want)
    if (matches.length === 1) return switchFromUI(matches[0].id)
    if (!matches.length) toast('warning', t('No saved daemon is called ', '没有名为 ') + name + t('', ' 的已保存 daemon'))
    openDaemonPanel()
  }, { args: '[name]', order: 60 })
  registerBuiltin('fork', ['Fork a new session from one of this session’s turns', '从本会话的某一轮分叉出新会话并查看它'], ({ tab }) => {
    const cur = tab ?? activeTab.value
    const why = cannotFork(cur)
    if (why || !cur) toast('warning', why)
    else if (forkPending(cur)) toast('info', t('A fork is already being created', '正在创建分支'))
    else if (!forkChoices(cur.snapshot?.items ?? []).length) toast('warning', t('No turn to fork from yet', '还没有可分叉的轮次'))
    else openLayer(ForkPicker, { tabId: cur.id, session: cur.session, actionKey: sessionAction(cur, 'fork')!.key })
  }, { order: 60, available: ({ tab }) => !!tab && hasForkSource(tab) && !forkPending(tab) })
  registerBuiltin(
    'handoff',
    ['Prepare a handoff draft for another backend', '为其他后端准备交接草稿'],
    ({ tab, args }) => {
      if (args.trim()) {
        toast('warning', t('/handoff takes no arguments · draft kept', '/handoff 不接受参数 · 草稿已保留'))
        return
      }
      const cur = tab ?? activeTab.value
      const why = cannotHandoff(cur)
      if (why || !cur) toast('warning', why)
      else if (handoffPending(cur)) toast('info', t('Preparing a handoff draft…', '正在准备交接草稿…'))
      else openLayer(HandoffPicker, { tabId: cur.id, session: cur.session, actionKey: sessionAction(cur, 'handoff')!.key })
    },
    { order: 65, available: ({ tab, args }) => !args.trim() && !!tab && hasHandoffSource(tab) && !handoffPending(tab) },
  )
  registerBuiltin('reload', ['Reload mogud plugins and config for every client (listen and backends need a restart)', '为所有客户端重载 mogud 插件与配置（监听地址和后端需重启）'],
    ({ args }) => reloadDaemon(args), { order: 70 })
})
