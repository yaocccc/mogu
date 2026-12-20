import { Methods } from '@/protocol/types'
import { errorCode, errorMessage } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { bindingKey, chooseRoute, needsNextTurn, nextRoute } from '@/stores/routes'
import { applySpeed } from '@/stores/daemon'
import type { FastRow } from './models'
import { getTab, isBusy, send, sessionAction, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { attachmentsOf, loadPreview, selectedModelRoute, updateImages } from './state'

import { MAX_IMAGE_BYTES, totalBytes } from './images'

export function warnImageLimit() {
  toast('warning', t('Images are limited to 8 MiB in total', '图片总大小不能超过 8 MiB'))
}

/**
 * busyIntent is what a plain send (Enter or the Send button) submits while
 * the session runs: undefined when idle, null when the daemon advertises no
 * usable intent. A staged route or thinking change is always the next turn.

 */
export function busyIntent(tab: Tab | null): 'steer' | 'followUp' | 'next' | null | undefined {
  if (!tab || !isBusy(tab)) return undefined
  if (needsNextTurn(tab)) return 'next'
  const intents = tabMeta(tab)?.intents
  return (['steer', 'next', 'followUp'] as const).find(i => intents?.includes(i)) ?? null
}

/**
 * Enter and the Send button share busyIntent; `next` (Alt+Enter) asks for
 * the next turn and is refused on the same route when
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
  if (intent === null || (next && isBusy(tab) && !needsNextTurn(tab) && !intents?.includes('next'))) {
    toast('warning', t('No input intent available', '当前不能提交输入'))
    return false
  }
  const behavior = intent === 'steer' || intent === 'followUp' ? intent : undefined
  // Remove only these attachments, not later edits or returned queue entries.
  const detach = () => {
    if (images.length) updateImages(tab, attachmentsOf(id).filter(a => !attachments.some(sent => sent.id === a.id)))
  }
  return send(id, text, { images: images.length ? images : undefined, behavior, onSubmit: detach })
}

export async function chooseThinking(tab: Tab, level: string): Promise<boolean> {
  const key = bindingKey(tab)
  const route = nextRoute(tab).routeId
  const selection = tabMeta(tab)?.selectionVersion
  await loadPreview(tab)
  const r = selectedModelRoute(tab)
  if (getTab(tab.id) !== tab || key !== bindingKey(tab) || nextRoute(tab).routeId !== route ||
      selection !== tabMeta(tab)?.selectionVersion || !r?.available || !r.thinking?.includes(level)) {
    toast('warning',t('Cannot confirm this thinking level for the selected route', '所选路由未确认支持该思考档位'))
    return false
  }
  return chooseRoute(tab, r, level)
}

const speedRequests = new Map<string, number>()

export async function chooseFast(row: FastRow, level: string) {
  if (row.chooseNative) return row.chooseNative(level)
  const { backendId } = row
  const gen = connection.generation
  if (!backendId || !row.levels.includes(level) || speedRequests.get(backendId) === gen) return
  speedRequests.set(backendId, gen)
  try {
    const value = await call(Methods.SpeedSet, { backendId, level })
    if (gen === connection.generation && value.backendId === backendId) applySpeed(value)
  } catch (e) {
    if (gen !== connection.generation || connection.state !== 'open') return
    toast('error', t('Cannot set Fastmode (', '无法设置 Fastmode（') + errorCode(e) + t('): ', '）：') + errorMessage(e))
  } finally {
    if (speedRequests.get(backendId) === gen) speedRequests.delete(backendId)
  }
}

function compactGrant(tab: Tab | null, instructions: string) {
  if (!tab || getTab(tab.id) !== tab) return
  return sessionAction(tab, instructions ? 'compactInstructions' : 'compact')
}

export function canCompact(tab: Tab | null, instructions: string) {
  return !!compactGrant(tab, instructions)
}

/** compact compacts the session's context. */
export async function compact(tab: Tab | null, instructions: string): Promise<void> {
  const grant = compactGrant(tab, instructions)
  if (!grant) return
  try {
    await call(Methods.SessionCompact, { ...grant.params, instructions: instructions || undefined })
  } catch (e) {
    if (compactGrant(tab, instructions)?.key === grant.key)
      toast('error', t('Compaction failed: ', '压缩失败：') + errorMessage(e))
  }
}
