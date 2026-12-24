// Explicit read-only handoff draft preparation follows internal/tui/handoff.go.
import { reactive } from 'vue'
import {
  Codes,
  HandoffReasons,
  Methods,
  type ModelRoute,
  type ModelsPreviewResult,
  type SessionHandoffParams,
  type SessionHandoffResult,
} from '@/protocol/types'
import { errorCode, errorMessage, isMoguError } from '@/protocol/errors'
import { call, isOpen } from '@/stores/connection'
import { disambiguateLabels, preferredThinking, routeLabel as oneLine } from '@/stores/routes'
import { activeTab, getTab, hasDraftInput, openHandoffDraft, sessionAction, setDraft, tabMeta, type Tab } from '@/stores/sessions'
import type { Staged } from '@/stores/sessionViews'
import { openLayer, toast } from '@/stores/ui'
import { pinned } from '@/stores/workspace'
import { ConfirmDialog } from '@/ui'
import { messages, t } from '@/lib/i18n'

/** Session views (by local id) with a handoff preparation in flight. */
export const handoffing = reactive<Record<string, string>>({})

export function handoffPending(tab: Tab) {
  return !!handoffing[tab.id] && handoffing[tab.id] === sessionAction(tab, 'handoff')?.key
}

export interface HandoffChoice {
  backendId: string
  label: string
  detail: string
}

const reasonLabel = messages({
  [HandoffReasons.Unsupported]: ['Handoff is unavailable for this session or no other backend is ready', '当前会话不支持交接，或没有其他就绪的目标后端'],
  [HandoffReasons.TargetUnavailable]: ['The selected target backend is not ready', '所选目标后端当前不可用'],
  [HandoffReasons.Busy]: ['Wait for the current turn to finish before preparing a handoff', '请等待当前轮次完成后再准备交接'],
  [HandoffReasons.Empty]: ['No exportable conversation history to hand off yet', '当前没有可导出的对话历史'],
  [HandoffReasons.Budget]: ['Required history exceeds the handoff limit; start a new session manually', '必要历史超出交接容量上限，请手动新建会话'],
  [HandoffReasons.CredentialMaterial]: ['Required history may contain sensitive data; start a new session manually', '必要历史可能含敏感信息，请手动新建会话'],
  [HandoffReasons.UnextractableText]: ['Required history has no usable text to export', '必要历史中没有可提取的文本'],
  [HandoffReasons.Unverified]: ['Cannot verify a consistent history snapshot for handoff; reopen and try again', '无法核验一致的历史快照，请重新打开会话后再试'],
  reconciliation_required: ['Resolve unconfirmed operations before preparing a handoff', '存在未确认的操作结果，请先核对回执后再交接'],
  identity_pending: ['The session is not saved yet; send a message first', '会话尚未保存，请先发送消息'],
  stale_binding: ['The session state changed meanwhile; run /handoff again', '会话状态已变化，请重新运行 /handoff'],
  unlocated_cwd: ['This session has no valid working directory for handoff', '当前会话缺少有效工作目录，无法交接'],
  cwd_changed: ['The session working directory changed on disk; reopen and verify before handoff', '会话工作目录在磁盘上已变化，请重新打开核验后再交接'],
})

export function handoffReasonText(reason: string, detail = ''): string {
  const label = reasonLabel(reason)
  if (label) return label
  const text = t('Handoff failed: could not prepare a safe history summary', '准备交接失败：无法生成安全的历史摘要')
  return detail ? text + ' · ' + detail : text
}

export function handoffFailureText(e: unknown): ['warning' | 'error', string] {
  const code = errorCode(e)
  const message = errorMessage(e)
  switch (code) {
    case Codes.ReadOnly:
      return ['warning', t('This session is read-only; cannot prepare a handoff now · ', '会话只读，暂时无法准备交接 · ') + message]
    case Codes.Unavailable:
      return ['error', handoffReasonText(isMoguError(e) ? e.reason : '', message)]
    case 'not_connected':
      return ['warning', t('Not connected to the daemon · request not sent', '未连接 daemon · 请求未发送')]
  }
  return ['error', t('Handoff failed (' + code + '): ', '准备交接失败（' + code + '）：') + message]
}

export function hasHandoffSource(tab: Tab): boolean {
  return !!sessionAction(tab, 'handoff') && getTab(tab.id) === tab
}

export function cannotHandoff(tab: Tab | null | undefined): string {
  if (pinned.value) {
    return t('Return to the workspace before preparing a handoff', '请先切回工作区后再准备交接')
  }
  if (!tab || !tab.session) {
    return t('A draft does not need a handoff; choose the target backend in /model', '草稿无需交接，请直接在 /model 中选择目标后端')
  }
  if (!hasHandoffSource(tab)) return handoffReasonText(HandoffReasons.Unsupported)
  return ''
}

/** Lists ready destination backends (excluding the owning source instance). */
export function handoffChoices(routes: ModelRoute[], sourceBackend = ''): HandoffChoice[] {
  const labels = disambiguateLabels(routes.map(r => [r.backendId, r.backendName]))
  const firstAvailable = new Map<string, ModelRoute>()
  for (const r of routes) {
    if (!r.available || !r.backendId || r.backendId === sourceBackend || firstAvailable.has(r.backendId)) continue
    firstAvailable.set(r.backendId, r)
  }
  const out: HandoffChoice[] = []
  for (const [id, label] of labels) {
    if (!id || id === sourceBackend) continue
    const first = firstAvailable.get(id)
    if (!first) continue
    const detail = [oneLine(first.provider), oneLine(first.model)].filter(Boolean).join(' · ')
    out.push({ backendId: id, label, detail })
  }
  return out
}

/** Picks the initial route and preferred thinking level on the destination backend. */
export function pickHandoffRoute(catalog: ModelsPreviewResult | null | undefined, targetBackend: string): Staged | undefined {
  const routes = catalog?.routes ?? []
  if (!routes.length || !targetBackend) return undefined
  let route: ModelRoute | undefined
  if (catalog?.defaultRoute) {
    route = routes.find(r => r.routeId === catalog.defaultRoute && r.available && r.backendId === targetBackend)
  }
  route ??= routes.find(r => r.available && r.backendId === targetBackend)
  if (!route) return undefined
  const thinking = preferredThinking(route)
  return thinking ? { routeId: route.routeId, thinking } : { routeId: route.routeId }
}

export interface HandoffDeps {
  call: (method: typeof Methods.SessionHandoff, params: SessionHandoffParams) => Promise<SessionHandoffResult>
  online: () => boolean
  openDraft: typeof openHandoffDraft
  hasDraft: () => boolean
  confirmOverwrite: (onConfirm: () => void) => void
  notify: typeof toast
}

const realDeps: HandoffDeps = {
  call: (m, p) => call(m, p),
  online: isOpen,
  openDraft: openHandoffDraft,
  hasDraft: hasDraftInput,
  confirmOverwrite: (onConfirm) => {
    openLayer(ConfirmDialog, {
      title: t('Overwrite existing draft?', '覆盖现有草稿？'),
      message: t('New session already has an unsent draft. Replace it with the handoff draft?', '「新会话」已有未发送草稿，是否用交接草稿覆盖？'),
      confirm: t('Overwrite', '覆盖'),
      defaultCancel: true,
      run: onConfirm,
    })
  },
  notify: toast,
}

/**
 * Prepares a sanitized Markdown draft via session.handoff and populates the
 * New session draft. Prompts before overwriting an existing unsent draft.
 * Never starts a destination writer, sends a prompt, or modifies the source.
 */
export async function requestHandoff(
  tab: Tab,
  targetBackend: string,
  catalog?: ModelsPreviewResult | null,
  deps: HandoffDeps = realDeps,
): Promise<SessionHandoffResult | null> {
  const refuse = (level: 'info' | 'warning', text: string) => {
    deps.notify(level, text)
    return null
  }
  if (handoffPending(tab)) return refuse('info', t('Preparing a handoff draft…', '正在准备交接草稿…'))
  const why = cannotHandoff(tab)
  if (why) return refuse('warning', why)
  const grant = sessionAction(tab, 'handoff')
  if (!grant) return refuse('warning', handoffReasonText(HandoffReasons.Unsupported))
  const source = tabMeta(tab)?.source ?? ''
  if (!targetBackend || targetBackend === source) return refuse('warning', handoffReasonText(HandoffReasons.TargetUnavailable))
  if (!deps.online()) return refuse('warning', t('Not connected to the daemon · request not sent', '未连接 daemon · 请求未发送'))
  const id = tab.id
  const owner = () => getTab(id) === tab && sessionAction(tab, 'handoff')?.key === grant.key ? tab : null
  handoffing[id] = grant.key
  try {
    const v = await deps.call(Methods.SessionHandoff, { ...grant.params, targetBackend })
    const current = owner()
    if (!current) return null
    if (!v?.targetBackend || v.targetBackend !== targetBackend || !v.text?.trim()) {
      return refuse('warning', handoffReasonText(HandoffReasons.Unverified))
    }
    const staged = pickHandoffRoute(catalog, v.targetBackend)
    const background = activeTab.value !== current
    const apply = (bg: boolean) => {
      if (pinned.value) {
        deps.notify('warning', t('Return to the workspace before preparing a handoff', '请先切回工作区后再准备交接'))
        return
      }
      deps.openDraft({ cwd: v.cwd || current.cwd, projectCwd: v.projectCwd, draft: v.text, staged, targetBackend: v.targetBackend, background: bg })
      if (getTab(id) === current && current.draft.trim() === '/handoff') setDraft(current.id, '')
      if (bg) {
        deps.notify('info', t('Handoff draft ready in New session · open it when ready', '交接草稿已准备在「新会话」中 · 切换后可核对发送'))
      } else {
        deps.notify('success', t('Handoff draft ready · review and send explicitly when ready', '交接草稿已准备 · 请核对后手动发送'))
      }
    }
    if (!deps.hasDraft()) {
      apply(background)
    } else if (background) {
      deps.notify('warning', t('New session already has an unsent draft · handoff not applied', '「新会话」已有未发送草稿 · 未覆盖交接草稿'))
    } else {
      deps.confirmOverwrite(() => apply(false))
    }
    return v
  } catch (e) {
    if (owner()) {
      const [level, text] = handoffFailureText(e)
      deps.notify(level, text)
    }
    return null
  } finally {
    if (handoffing[id] === grant.key) delete handoffing[id]
  }
}
