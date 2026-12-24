import { Methods } from '@/protocol/types'
import { errorCode, errorMessage } from '@/protocol/errors'
import { call, connection } from '@/stores/connection'
import { getTab, send, sessionAction } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { attachmentsOf, updateImages } from './state'

import { MAX_IMAGE_BYTES, totalBytes } from './images'

export function warnImageLimit() {
  toast('warning', t('Images are limited to 8 MiB in total', '图片总大小不能超过 8 MiB'))
}

export async function submit(tab: Tab, text: string, behavior?: 'steer'): Promise<boolean> {
  if (getTab(tab.id) !== tab) return false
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
  // Remove only these attachments, not later edits or returned queue entries.
  const detach = () => {
    if (images.length) updateImages(tab, attachmentsOf(id).filter(a => !attachments.some(sent => sent.id === a.id)))
  }
  return send(id, text, { images: images.length ? images : undefined, behavior, onSubmit: detach })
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
  if (!grant || !tab) return
  const { session } = tab
  const gen = connection.generation
  try {
    await call(Methods.SessionCompact, { ...grant.params, instructions: instructions || undefined })
  } catch (e) {
    if (getTab(tab.id) === tab && tab.session === session &&
        connection.generation === gen && connection.state === 'open') {
      const msg = errorCode(e) === 'busy'
        ? t('Session is busy; wait for the current operation to finish before compacting', '会话正忙，请等待当前操作完成后再压缩')
        : errorMessage(e)
      toast('error', t('Compaction failed: ', '压缩失败：') + msg)
    }
  }
}
