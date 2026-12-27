// Recover the original editor on uncertainty or refusal. Correlate by daemon,
// author, logical session and operation ID, never by text or active tab.
import { updateImages } from './attachments'
import { connection } from './connection'
import { loadPref, savePref } from './prefs'
import { toast } from './ui'
import { t } from '@/lib/i18n'
import { matchesSession, routeOwner, terminal } from './routes'
import type { Image, OperationStatus } from '@/protocol/types'
import type { Tab } from './sessions'

interface Saved { logicalId: string; text: string; owner?: string; handoff?: boolean }
const memory = new Map<string, Map<string, Saved & { images?: Image[] }>>()
const receiptKey = 'submissions'
const saved = () => loadPref<Record<string, Saved>>(receiptKey, {}, 'daemon') || {}
const accessible = (v?: Saved) => v && (!v.owner || v.owner === routeOwner)

export function submissionIds(logicalId: string) {
  return [...new Map([...Object.entries(saved()), ...memory.get(connection.url) ?? []])]
    .filter(([, v]) => accessible(v) && v.logicalId === logicalId).map(([id]) => id)
}

export function keepSubmission(op: OperationStatus, text: string, images?: Image[], handoff?: boolean) {
  const body: Saved = { logicalId: op.logicalId, text, owner: routeOwner, ...(handoff ? { handoff: true } : {}) }
  if (!memory.has(connection.url)) memory.set(connection.url, new Map())
  memory.get(connection.url)!.set(op.operationId, { ...body, images })
  savePref(receiptKey, { ...saved(), [op.operationId]: body }, 'daemon')
  if (!saved()[op.operationId]) toast('warning', t('Input copy available only on this page; browser storage unavailable', '浏览器存储不可用；输入副本仅在当前页面保留'))
}

export function forgetSubmission(id: string) {
  const all = saved()
  if (id in all) { delete all[id]; savePref(receiptKey, all, 'daemon') }
  memory.get(connection.url)?.delete(id)
}

export function restoreInput(tab: Tab, text: string, images?: Image[], handoff?: boolean) {
  tab.draft = text
  tab.handoff = handoff || undefined
  updateImages(tab, images ?? [])
}

// Only a live local send can report new uncertainty. Retain the original
// until a definitive receipt arrives; a lookup never submits this draft.
export function restoreUnconfirmed(tab: Tab, id: string) {
  const body = memory.get(connection.url)?.get(id)
  if (!body || !accessible(body) || body.logicalId !== tab.logicalId) return false
  restoreInput(tab, body.text, body.images, body.handoff)
  return true
}

export function resolveSubmission(tab: Tab, op: OperationStatus) {
  const ram = memory.get(connection.url)?.get(op.operationId)
  const body = ram ?? saved()[op.operationId]
  if (!tab.logicalId || !body || !accessible(body) || !matchesSession(op, tab.logicalId) || op.logicalId !== body.logicalId) return
  const restored = op.notDelivered === true && (op.state === 'failed' || op.state === 'interrupted_unsent')
  if (restored) {
    restoreInput(tab, body.text, ram?.images, body.handoff)
    if (op.state === 'interrupted_unsent') {
      toast('warning', t('Daemon restarted · input not sent · draft restored', '服务已重启 · 输入未发送 · 已恢复草稿'))
    }
  } else if (!terminal(op) && op.state !== 'accepted') {
    return
  }
  forgetSubmission(op.operationId)
  return restored
}
