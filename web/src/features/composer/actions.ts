import { Methods } from '@/protocol/types'
import type { ModelInfo } from '@/protocol/types'
import { errorCode, errorMessage, isUnknownMethod } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { bindingKey, chooseRoute, needsNextTurn, routed } from '@/stores/routes'
import { daemon } from '@/stores/daemon'
import { getTab, isBusy, pendingOperations, send, setDraft, setStaged, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { attachmentsOf, composer, loadPreview, selectedModelRoute, updateImages } from './state'
import { isOnline } from './models'
import { mergeDraft } from './queue'

/**
 * A plain busy Enter uses the daemon's intents; the Steer button is strict.
 * Routed input belongs to its operation once submitted, not to the editable
 * draft. Receipt recovery never sends it.
 */
export async function submit(tab: Tab, text: string, next = false, explicitSteer = false): Promise<boolean> {
  const id = tab.id
  const attachments = attachmentsOf(id)
  const images = attachments.map(({ data, mimeType }) => ({ data, mimeType }))
  if (!text.trim() && !images.length) return false
  if (tab.sending) {
    toast('warning', t('The previous message is still being sent', '上一条消息仍在发送'))
    return false
  }
  const meta = tabMeta(tab)
  let behavior: 'steer' | 'followUp' | undefined
  if (isBusy(tab) && !next && !needsNextTurn(tab)) {
    if (explicitSteer || !routed()) behavior = 'steer'
    else if (meta?.intents) {
      if (meta.intents.includes('steer')) behavior = 'steer'
      else if (!meta.intents.includes('next')) {
        if (meta.intents.includes('followUp')) behavior = 'followUp'
        else { toast('warning', t('No input intent available', '当前不能提交输入')); return false }
      }
    } else if (meta?.file && meta.activeRoute && meta.activeRoute === meta.selectedRoute &&
      !pendingOperations(tab).some(o => o.state === 'queued' && (!o.intent || o.intent === 'next'))) behavior = 'steer'
  }
  // Remove only these attachments, not later edits or returned queue entries.
  const detach = () => {
    if (images.length) updateImages(tab, attachmentsOf(id).filter(a => !attachments.some(sent => sent.id === a.id)))
  }
  const ok = await send(id, text, { images: images.length ? images : undefined, behavior, onSubmit: detach })
  if (ok && !routed()) detach()
  return ok
}

/** dequeue moves the session's queued messages back into the input. */
export async function dequeue(tab: Tab): Promise<void> {
  if (!tab.session) return
  try {
    const v = await call(Methods.SessionDequeue, { session: tab.session })
    const cur = getTab(tab.id)
    if (!cur) return
    const merged = mergeDraft(v, cur.draft)
    if (merged !== cur.draft) setDraft(cur.id, merged)
    composer.focus++
  } catch (e) {
    toast('error', t('Cannot take back queued messages: ', '无法取回排队消息：') + errorMessage(e))
  }
}

/** chooseModel switches a running session's model, or stages it for the first send. */
export async function chooseModel(tab: Tab, model: ModelInfo): Promise<boolean> {
  if (isOnline(tab, tabMeta(tab)?.phase)) {
    try {
      await call(Methods.SessionSetModel, { session: tab.session, provider: model.provider ?? '', id: model.id })
      return true
    } catch (e) {
      toast('error', t('Cannot switch the model: ', '无法切换模型：') + errorMessage(e))
      return false
    }
  }
  setStaged(tab.id, { provider: model.provider ?? '', modelId: model.id })
  toast('info', t('Model ', '模型 ') + model.id + t(' · applies on first send', ' · 首次发送时生效'))
  return true
}

/** chooseThinking sets a running session's thinking level, or stages it. */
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
  if (isOnline(tab, tabMeta(tab)?.phase)) {
    try {
      await call(Methods.SessionSetThinking, { session: tab.session, level })
      return true
    } catch (e) {
      toast('error', t('Cannot set the thinking level: ', '无法设置思考档位：') + errorMessage(e))
      return false
    }
  }
  setStaged(tab.id, { thinking: level })
  toast('info', t('Thinking level ', '思考档位 ') + level + t(' · applies on first send', ' · 首次发送时生效'))
  return true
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
