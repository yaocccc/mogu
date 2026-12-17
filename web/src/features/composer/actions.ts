import { Methods } from '@/protocol/types'
import type { ModelInfo } from '@/protocol/types'
import { errorCode, errorMessage, isUnknownMethod } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { bindingKey, chooseRoute, needsNextTurn, routed } from '@/stores/routes'
import { daemon } from '@/stores/daemon'
import { isBusy, pendingOperations, send, setStaged, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { attachmentsOf, loadPreview, selectedModelRoute, updateImages } from './state'
import { isOnline } from './models'
import { MAX_IMAGE_BYTES, totalBytes } from './images'

export function warnImageLimit() {
  toast('warning', t('Images are limited to 8 MiB in total', '图片总大小不能超过 8 MiB'))
}

/**
 * busyIntent is what a plain send (Enter or the Send button) submits while
 * the session runs: undefined when idle, null when the daemon advertises no
 * usable intent. A staged route or thinking change is always the next turn.
 * Without advertised intents (older daemon) only a matching pure Pi file
 * session without a queued next turn steers.
 */
export function busyIntent(tab: Tab | null): 'steer' | 'followUp' | 'next' | null | undefined {
  if (!tab || !isBusy(tab)) return undefined
  if (needsNextTurn(tab)) return 'next'
  if (!routed()) return 'steer'
  const meta = tabMeta(tab)
  if (meta?.intents) return (['steer', 'next', 'followUp'] as const).find(i => meta.intents!.includes(i)) ?? null
  return meta?.file && meta.activeRoute && meta.activeRoute === meta.selectedRoute &&
    !pendingOperations(tab).some(o => o.state === 'queued' && (!o.intent || o.intent === 'next')) ? 'steer' : 'next'
}

/** nextTurnChoice: the plain send steers but the next turn is also advertised. */
export function nextTurnChoice(tab: Tab | null): boolean {
  return busyIntent(tab) === 'steer' && routed() && !!tabMeta(tab)?.intents?.includes('next')
}

/**
 * Enter and the Send button share busyIntent; `next` (Alt+Enter or the Next
 * turn option) asks for the next turn and is refused on the same route when
 * the daemon does not advertise it. `explicitSteer` is a strict steer that
 * the daemon may refuse; the composer no longer uses it. Routed input
 * belongs to its operation once submitted, not to the editable draft.
 * Receipt recovery never sends it.
 */
export async function submit(tab: Tab, text: string, next = false, explicitSteer = false): Promise<boolean> {
  const id = tab.id
  const attachments = attachmentsOf(id)
  // Returned inputs must stay recoverable even when the combined draft is too large.
  if (totalBytes(attachments) > MAX_IMAGE_BYTES) {
    warnImageLimit()
    return false
  }
  const images = attachments.map(({ data, mimeType }) => ({ data, mimeType }))
  if (!text.trim() && !images.length) return false
  if (tab.sending) {
    toast('warning', t('The previous message is still being sent', '上一条消息仍在发送'))
    return false
  }
  const intents = tabMeta(tab)?.intents
  const intent = next ? 'next' : explicitSteer && isBusy(tab) && !needsNextTurn(tab) ? 'steer' : busyIntent(tab)
  if (intent === null || (next && isBusy(tab) && !needsNextTurn(tab) && intents && !intents.includes('next'))) {
    toast('warning', t('No input intent available', '当前不能提交输入'))
    return false
  }
  const behavior = intent === 'steer' || intent === 'followUp' ? intent : undefined
  // Remove only these attachments, not later edits or returned queue entries.
  const detach = () => {
    if (images.length) updateImages(tab, attachmentsOf(id).filter(a => !attachments.some(sent => sent.id === a.id)))
  }
  const ok = await send(id, text, { images: images.length ? images : undefined, behavior, onSubmit: detach })
  if (ok && !routed()) detach()
  return ok
}

/** chooseModel switches a running session's model, or stages it for the first send. */
export const chooseModel = (tab: Tab, model: ModelInfo) => chooseLegacy(tab, model)

async function chooseLegacy(tab: Tab, value: ModelInfo | string): Promise<boolean> {
  const thinking = typeof value === 'string'
  const session = tab.session
  if (isOnline(tab, tabMeta(tab)?.phase)) {
    try {
      if (thinking) await call(Methods.SessionSetThinking, { session, level: value })
      else await call(Methods.SessionSetModel, { session, provider: value.provider ?? '', id: value.id })
      return true
    } catch (e) {
      const message = thinking ? t('Cannot set the thinking level: ', '无法设置思考档位：') : t('Cannot switch the model: ', '无法切换模型：')
      toast('error', message + errorMessage(e))
      return false
    }
  }
  setStaged(tab.id, thinking ? { thinking: value } : { provider: value.provider ?? '', modelId: value.id, thinking: undefined })
  const label = thinking ? t('Thinking level ', '思考档位 ') + value : t('Model ', '模型 ') + value.id
  toast('info', label + t(' · applies on first send', ' · 首次发送时生效'))
  return true
}

export async function chooseThinking(tab: Tab, level: string): Promise<boolean> {
  if (routed()) {
    const key = bindingKey(tab)
    await loadPreview(tab)
    const r = selectedModelRoute(tab)
    if (key !== bindingKey(tab) || !r || !r.thinking?.includes(level)) {
      toast('warning',t('Cannot confirm this thinking level for the selected route', '所选路由未确认支持该思考档位'))
      return false
    }
    return chooseRoute(tab,r,level)
  }
  return chooseLegacy(tab, level)
}

let fastSetting = false

/** chooseFast sets the daemon's Fastmode; an older daemon hides the row. */
export async function chooseFast(level: string): Promise<boolean> {
  if (fastSetting) return false
  fastSetting = true
  try {
    const gen = connection.generation
    const value = await call(Methods.FastSet, { level })
    if (gen !== connection.generation) return false
    daemon.fast = value
    return true
  } catch (e) {
    if (isUnknownMethod(e)) {
      daemon.fast = null
      daemon.fastSupported = false
      toast('warning', t('The daemon does not support Fastmode', 'daemon 不支持 Fastmode'))
    } else {
      toast('error', t('Cannot set Fastmode (', '无法设置 Fastmode（') + errorCode(e) + t('): ', '）：') + errorMessage(e))
    }
    return false
  } finally {
    fastSetting = false
  }
}

/** compact compacts the session's context. */
export async function compact(tab: Tab | null, instructions: string): Promise<void> {
  if (!tab?.session) {
    toast('warning', t('No session yet: send a message first', '还没有会话：请先发送一条消息'))
    return
  }
  try {
    await call(Methods.SessionCompact, { session: tab.session, instructions: instructions || undefined })
  } catch (e) {
    toast('error', t('Compaction failed: ', '压缩失败：') + errorMessage(e))
  }
}
