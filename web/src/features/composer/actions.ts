import { reactive } from 'vue'
import { Methods } from '@/protocol/types'
import { errorCode, errorMessage } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { needsNextTurn } from '@/stores/routes'
import { applySpeed } from '@/stores/daemon'
import type { FastRow } from './models'
import { actionOwner, getTab, isBusy, send, sessionAction, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { attachmentsOf, updateImages } from './state'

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
 * the daemon does not advertise it. Routed input
 * belongs to its operation once submitted, not to the editable draft.
 * Receipt recovery never sends it.
 */
export async function submit(tab: Tab, text: string, next = false): Promise<boolean> {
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
  const intent = next ? 'next' : busyIntent(tab)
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

const compactRequests = reactive(new Map<string, number>())

function compactKey(tab: Tab) {
  return `${tab.id}\0${tab.session ?? ''}`
}

function compactGrant(tab: Tab | null, instructions: string) {
  if (!tab || getTab(tab.id) !== tab || tabMeta(tab)?.compacting) return
  if (compactRequests.get(compactKey(tab)) === connection.generation) return
  return sessionAction(tab, instructions ? 'compactInstructions' : 'compact')
}

export function canCompact(tab: Tab | null, instructions: string) {
  return !!compactGrant(tab, instructions)
}

function sameColdOpenTarget(
  initial: { bindingEpoch: number; phase: string; selectionVersion: number },
  current: { bindingEpoch: number; phase: string; selectionVersion: number },
) {
  if (initial.phase !== 'cold' || current.selectionVersion !== initial.selectionVersion) return false
  const epoch = initial.bindingEpoch
  if (current.phase === 'cold' || current.phase === 'starting') {
    return current.bindingEpoch === epoch || current.bindingEpoch === epoch + 1
  }
  return current.phase === 'live' && current.bindingEpoch === epoch + 1
}

function sameCompactBusyTarget(
  tab: Tab,
  action: 'compact' | 'compactInstructions',
  grant: NonNullable<ReturnType<typeof actionOwner>>,
) {
  if (getTab(tab.id) !== tab) return false
  const now = tabMeta(tab)
  if (!(now?.compacting || now?.busy)) return false
  const owner = actionOwner(tab, action)
  if (!owner || owner.baseKey !== grant.baseKey) return false
  return owner.key === grant.key || sameColdOpenTarget(grant.params.target, owner.params.target)
}

/** compact compacts the session's context. */
export async function compact(tab: Tab | null, instructions: string): Promise<void> {
  const action = instructions ? 'compactInstructions' : 'compact'
  const grant = compactGrant(tab, instructions)
  if (!grant || !tab) return
  const key = compactKey(tab)
  const gen = connection.generation
  compactRequests.set(key, gen)
  try {
    await call(Methods.SessionCompact, { ...grant.params, instructions: instructions || undefined })
  } catch (e) {
    if (compactRequests.get(key) === gen) compactRequests.delete(key)
    const current = compactGrant(tab, instructions)?.key === grant.key
    const busySameTarget = !current && errorCode(e) === 'busy' && sameCompactBusyTarget(tab, action, grant)
    if (current || busySameTarget) {
      const msg = errorCode(e) === 'busy'
        ? t('Session is busy; wait for the current operation to finish before compacting', '会话正忙，请等待当前操作完成后再压缩')
        : errorMessage(e)
      toast('error', t('Compaction failed: ', '压缩失败：') + msg)
    }
  } finally {
    if (compactRequests.get(key) === gen) compactRequests.delete(key)
  }
}
