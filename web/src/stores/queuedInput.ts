// Owned by the author, keyed by daemon and operation (never by matching text).
// Keep the complete copy in RAM even when browser storage rejects writes.
import { reactive } from 'vue'
import { connection } from './connection'
import { loadPref, savePref } from './prefs'
import { toast } from './ui'
import { t } from '@/lib/i18n'
import { matchesSession, routeOwner, terminal } from './routes'
import type { Image, OperationStatus } from '@/protocol/types'
import type { Tab } from './sessions'

interface Saved { logicalId: string; text: string; owner?: string; handoff?: boolean }
const memory = new Map<string, Map<string, Saved & {images?: Image[]}>>()
const saved = () => loadPref<Record<string,Saved>>('queued-input',{},'daemon') || {}
export const returned = reactive<Record<string,Image[]>>({})
const accessible = (v?: Saved) => v && (!v.owner || v.owner === routeOwner)
export function queuedIds(logicalId: string) {
  return [...new Map([...Object.entries(saved()), ...memory.get(connection.url) ?? []])]
    .filter(([,v]) => accessible(v) && v.logicalId === logicalId).map(([id]) => id)
}
function ownedInput(op: OperationStatus) {
  const ram = memory.get(connection.url)?.get(op.operationId)
  const body = ram ?? saved()[op.operationId]
  if (body?.owner === routeOwner && body.logicalId === op.logicalId) return {body, images:ram?.images}
}
export const ownsSubmission = (op: OperationStatus) => !!ownedInput(op)

// Only current queue membership authorizes a bubble. Local copies also exist
// for unresolved submissions, and matching by text would collapse repeats.
export function queuedInputs(logicalId: string | undefined, pending: OperationStatus[]) {
  const ram = memory.get(connection.url)
  let disk: Record<string, Saved> | undefined
  return pending.flatMap(op => {
    if (!logicalId || !matchesSession(op, logicalId) || op.state !== 'queued') return []
    const id = op.operationId
    const local = ram?.get(id)
    const body = local ?? (disk ??= saved())[id]
    if (!accessible(body) || body?.logicalId !== op.logicalId || typeof body.text !== 'string') return [{ id, text: '', images: undefined }]
    return [{ id, text: body.text, images: local?.images }]
  })
}

export function keepQueued(op: OperationStatus, text: string, images?: Image[], handoff?: boolean) {
  const body: Saved = { logicalId: op.logicalId, text, owner: routeOwner, ...(handoff ? { handoff: true } : {}) }
  if (!memory.has(connection.url)) memory.set(connection.url, new Map())
  memory.get(connection.url)!.set(op.operationId, {...body, images})
  savePref('queued-input',{...saved(), [op.operationId]: body},'daemon')
  if (!saved()[op.operationId]) toast('warning', t('Input copy available only on this page; browser storage unavailable', '浏览器存储不可用；输入副本仅在当前页面保留'))
}
export function forgetQueued(id: string) {
  const all = saved()
  if (id in all) { delete all[id]; savePref('queued-input',all,'daemon') }
  memory.get(connection.url)?.delete(id)
}
// Explicit no-turn proofs from route_send. In particular, turn_failed and
// interrupted describe an already delivered input. writer_closed can also
// accompany unknown; only failed is a negative proof.
const notWritten = new Set([
  'not_dispatched','not_accepted','route_unavailable','unsupported_images','binding_changed','history_unavailable',
  'cleanup_pending','writer_unavailable','preparation_failed','writer_busy','settings_unconfirmed',
  'unsupported_thinking','unsupported_speed','active_route_mismatch','model_catalog_timeout','model_catalog_unavailable','dispatch_paused',
  'handoff_required','reconciliation_required','writer_closed','dispatch_fenced',
])
function restoreBody(tab: Tab, body: Saved, images?: Image[]) {
  if (body.text) tab.draft = tab.draft ? body.text + '\n' + tab.draft : body.text
  if (body.handoff) tab.handoff = true
  if (images) returned[tab.id] = [...returned[tab.id] ?? [], ...images]
}

export function recoverMissingInput(tab: Tab, id: string) {
  if (!tab.logicalId || !tab.missingReceipts?.has(id)) return
  const ram = memory.get(connection.url)?.get(id)
  const body = ram ?? saved()[id]
  if (!body || !accessible(body) || tab.logicalId !== body.logicalId) return
  tab.missingReceipts.delete(id)
  restoreBody(tab, body, ram?.images)
  forgetQueued(id)
  toast('warning', t('Input retrieved. Check delivery before sending.', '输入已取回，再次发送前请核对是否已送达。'))
}

export function unsent(op: OperationStatus) {
  return ['cancelled','interrupted_unsent'].includes(op.state) || (op.state === 'failed' && notWritten.has(op.reason ?? ''))
}

export function resolveQueued(tab: Tab, op: OperationStatus) {
  const ram = memory.get(connection.url)?.get(op.operationId)
  const body = ram ?? saved()[op.operationId]
  if (!tab.logicalId || !body || !accessible(body) || !matchesSession(op, tab.logicalId) || op.logicalId !== body.logicalId) return
  if (unsent(op)) {
    restoreBody(tab, body, ram?.images)
  } else if (!terminal(op) && op.state !== 'accepted') {
    return
  }
  forgetQueued(op.operationId)
}
