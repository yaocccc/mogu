// "Fork from here", following Mogu internal/tui/fork.go and pi-goui
// internal/core/ui/fork.go (MIT, Copyright (c) 2026 cavaldos).
import { reactive } from 'vue'
import { Codes, ForkReasons, Methods, type Item, type SessionForkParams, type SessionForked } from '@/protocol/types'
import { errorCode, errorMessage, isMoguError } from '@/protocol/errors'
import { call, isOpen } from '@/stores/connection'
import { logicalSessions } from '@/stores/daemon'
import { bindingKey, routed } from '@/stores/routes'
import { getTab, isBusy, openSession, tabMeta, type Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { messages, t } from '@/lib/i18n'

/**
 * The daemon copies the conversation up to the end of the chosen turn's
 * reply into a new session (session.fork); the new session is then
 * viewed cold by file or logical ID. The source session, its agent and its
 * draft are untouched. There is no confirmation; one fork per session view
 * is in flight at a time, and a fork whose result is unknown is never
 * retried automatically.
 */

/** Session views (by local id) with a fork in flight. */
export const forking = reactive<Record<string, boolean>>({})

/** lastUserId is the newest user item of a transcript. */
export function lastUserId(items: Item[]): string {
  for (let i = items.length - 1; i >= 0; i--) if (items[i].role === 'user') return items[i].id
  return ''
}

const reasonLabel = messages({
  unsupported_fork: ['This session does not support forking', '当前会话不支持分叉'],
  logical_session_required: ["Can't fork this session right now; reopen it from the history list and try again", '当前无法从此会话分叉，请从历史列表重新打开会话后再试'],
  binding_changed: ["The session's backend binding changed; reopen it from the history list before forking", '会话绑定的后端已变化，请从历史列表重新打开后再分叉'],
  identity_pending: ['The session is not saved yet; fork it after the first reply', '会话尚未保存，请在首轮回复后再分叉'],
  read_only: ['This session is read-only here and cannot be forked', '该会话在此处为只读，无法分叉'],
  [ForkReasons.BusyTurn]: ['That turn is still running; fork it after the run ends', '该轮仍在运行，请等本轮结束后再分叉'],
  [ForkReasons.IncompleteReply]: ['The reply of that turn did not finish; it cannot be forked', '该轮的助手回复未完成，无法分叉'],
  [ForkReasons.Changed]: ['The conversation changed meanwhile; choose the turn again', '对话已变化，请重新选择要分叉的轮次'],
  [ForkReasons.NoTurn]: ['That turn is not in the current conversation', '当前对话中找不到该轮'],
})

/** reasonText explains a session.fork Error.reason (Go forkReason). */
export function reasonText(reason: string, detail = ''): string {
  const label = reasonLabel(reason)
  if (label) return label
  const text = t('Fork failed: reading or writing the session failed', '创建分支失败：读取或写入会话失败')
  return detail ? text + ' · ' + detail : text
}

function unknownFork() {
  return t('Fork result unknown; not retried. Check the history list before trying again', '分叉结果未知，未自动重试；请先查看历史列表再决定是否重试')
}

/** failureText is the toast of a refused fork: [level, text] (Go forkFailed). */
export function failureText(e: unknown): ['warning' | 'error', string] {
  const code = errorCode(e)
  const message = errorMessage(e)
  if (code === Codes.Unknown || (isMoguError(e) && e.reason === 'delivery_unknown')) {
    return ['error', unknownFork() + ' · ' + message]
  }
  switch (code) {
    case Codes.UnknownMethod:
      return ['warning', t('This daemon does not support forking; upgrade mogud', '当前 daemon 不支持分叉，请升级 mogud')]
    case Codes.ReadOnly:
      return ['warning', t('This session is read-only; it cannot be forked now · ', '会话只读，暂时无法分叉 · ') + message]
    case Codes.Unavailable:
      return ['error', reasonText(isMoguError(e) ? e.reason : '', message)]
    case 'not_connected':
      return ['warning', t('Not connected to the daemon · request not sent', '未连接 daemon · 请求未发送')]
  }
  return ['error', t('Fork failed (' + code + '): ', '创建分支失败（' + code + '）：') + message]
}

// Always prefer the legacy file protocol for Pi, even with logical sessions.
function logicalSource(tab: Tab) {
  const meta = tabMeta(tab)
  if (tab.file || meta?.file || !logicalSessions() || !routed()) return ''
  return tab.logicalId && (!meta?.logicalId || meta.logicalId === tab.logicalId) ? tab.logicalId : ''
}

export function hasForkSource(tab: Tab): boolean {
  return !!(tab.file || tabMeta(tab)?.file || logicalSource(tab))
}

/** canFork: why the session cannot fork now ('' when it can). */
export function cannotFork(tab: Tab | null | undefined): string {
  if (!tab || !tab.session) return t('A draft cannot be forked; send a message to create the session first', '草稿无法分叉，请先发送消息创建会话')
  if (tab.snapshot?.items.some(i => i.segmentId)) return t('Cannot fork a segmented native history', '不能分叉分段原生历史')
  if (!hasForkSource(tab)) return t('This session is not saved yet and cannot be forked', '当前会话尚未保存，无法创建分支')
  return ''
}

export interface ForkDeps {
  call: (method: typeof Methods.SessionFork, params: SessionForkParams) => Promise<SessionForked>
  online: () => boolean
  open: typeof openSession
  notify: typeof toast
}

const realDeps: ForkDeps = {
  call: (m, p) => call(m, p),
  online: isOpen,
  open: openSession,
  notify: toast,
}

/**
 * requestFork forks the session at the user item `entry`. On success the
 * new session is viewed at once (listed under its source); a reply for a
 * view released or re-bound meanwhile only leaves the fork in the history.
 */
export async function requestFork(tab: Tab, entry: string, deps: ForkDeps = realDeps): Promise<SessionForked | null> {
  const refuse = (level: 'info' | 'warning', text: string) => {
    deps.notify(level, text)
    return null
  }
  if (forking[tab.id]) return refuse('info', t('A fork is already being created', '正在创建分支'))
  const why = cannotFork(tab)
  if (why) return refuse('warning', why)
  // Only the daemon can resolve the native Codex turn for a user item.
  const parent = logicalSource(tab)
  if (!parent && isBusy(tab) && entry === lastUserId(tab.snapshot?.items ?? [])) return refuse('warning', reasonText(ForkReasons.BusyTurn))
  if (!deps.online()) return refuse('warning', t('Not connected to the daemon · request not sent', '未连接 daemon · 请求未发送'))
  const id = tab.id
  const session = tab.session
  const binding = bindingKey(tab)
  function owner() {
    const current = getTab(id)
    return current && current.session === session && bindingKey(current) === binding && logicalSource(current) === parent ? current : null
  }
  forking[id] = true
  try {
    const v = await deps.call(Methods.SessionFork, { session, entry, ...(parent && { allowLogical: true }) })
    const current = owner()
    if (!current) return null
    if (parent) {
      const source = tabMeta(current)
      if (v?.parentLogicalId !== parent || typeof v.logicalId !== 'string' || !v.logicalId ||
          v.logicalId.trim() !== v.logicalId || v.logicalId === parent || v.file !== '' || v.parentFile !== '' ||
          typeof v.nativeId !== 'string' || !v.nativeId || v.nativeId.trim() !== v.nativeId || v.nativeId === source?.nativeId ||
          !Number.isSafeInteger(v.turn) || v.turn < 1 || !v.cwd || v.cwd !== (source?.cwd || current.cwd)) {
        return refuse('warning', unknownFork())
      }
    } else if (!v.file || v.logicalId) return null
    if (v.turn > 0) deps.notify('success', t('Forked from turn ' + v.turn, '已从第 ' + v.turn + ' 轮创建分支'))
    deps.open({ ...(parent ? { logicalId: v.logicalId } : { file: v.file }), cwd: v.cwd || current.cwd })
    return v
  } catch (e) {
    if (owner()) {
      const [level, text] = failureText(e)
      deps.notify(level, text)
    }
    return null
  } finally {
    delete forking[id]
  }
}

export interface ForkChoice {
  id: string
  text: string
  reply: string
  turn: number
}

/** forkChoices lists the user turns, newest first, with each turn's latest reply. */
export function forkChoices(items: Item[]): ForkChoice[] {
  const out: ForkChoice[] = []
  for (const it of items) {
    if (it.role === 'user') out.push({ id: it.id, text: it.text ?? '', reply: '', turn: out.length + 1 })
    else if (it.role === 'assistant' && out.length && (it.text ?? '').trim()) out[out.length - 1].reply = it.text ?? ''
  }
  return out.reverse()
}
