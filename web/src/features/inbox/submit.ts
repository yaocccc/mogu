import { computed, onScopeDispose, reactive, ref, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { readJSON, storageKey, tryWriteJSON } from '@/lib/storage'
import { Methods, type OperationStatus, type SessionMeta } from '@/protocol/types'
import { errorMessage, isMoguError, LocalCodes } from '@/protocol/errors'
import { chooseModel, historyRoute, newOperationId, terminal, uncertain } from '@/stores/routes'
import { toast } from '@/stores/ui'
import type { PreviewChannel } from './preview'

// A board reply must never borrow or restore into the normal tab's composer.
// As with ordinary sends, keep the body and operation ID before crossing the wire.
interface Draft {
  text: string
  pending?: string
}

// Pending deliveries share one reactive record across remounts, even with
// working storage. A definitive admission refusal has no ledger receipt.
const retained = new Map<string, Draft>()

export function useReply(channel: () => PreviewChannel, meta: () => SessionMeta) {
  const peer = channel()
  const id = meta().logicalId
  const key = storageKey('inbox-input', peer.scope)
  const draft = reactive(retained.get(key) ?? readJSON<Draft>(key, { text: '' }, 'session'))
  let mounted = true
  let preparing = false
  onScopeDispose(() => {
    mounted = false
    if (preparing) toast('warning', t('Inbox follow-up not sent. Your draft was kept.', '收件箱后续消息未发送，草稿已保留。'))
  })
  const checking = ref(false)
  const sending = ref(false)
  const notice = ref('')
  const available = computed(() => id && meta().logicalId === id && !meta().readOnly && !meta().compacting)
  const current = () => mounted && peer.current() && channel() === peer && meta().logicalId === id
  const canSubmit = () => current() && available.value && !peer.meta()?.dialogs?.length && peer.meta() === meta()
  function save() {
    const body = draft.pending || draft.text ? draft : undefined
    const saved = tryWriteJSON(key, body, 'session')
    if (draft.pending || (!saved && body)) retained.set(key, draft)
    else retained.delete(key)
  }
  watch(() => draft.text, save, { flush: 'sync' })

  function settle(op: OperationStatus) {
    if (!draft.pending || op.operationId !== draft.pending || op.logicalId !== id) return
    if (uncertain(op) || (!terminal(op) && op.state !== 'accepted')) return
    draft.pending = undefined
    if (op.notDelivered) notice.value = t('Not sent. Your draft was kept.', '未送达，草稿已保留。')
    else draft.text = notice.value = ''
    save()
  }

  async function lookup() {
    if (!draft.pending || !current() || checking.value) return
    checking.value = true
    try {
      settle(await peer.call(Methods.OperationsGet, { operationId: draft.pending }))
    } catch {
      // Not found does not prove non-delivery.
    } finally {
      checking.value = false
    }
  }
  onScopeDispose(peer.onOperation(settle))
  void lookup()

  async function send() {
    if (!canSubmit() || draft.pending || sending.value || !draft.text.trim()) return
    const { session, busy, bindingEpoch, activeRoute, activeThinking, thinking, source } = meta()
    sending.value = true
    notice.value = ''
    let operationId = ''
    try {
      let routeId = activeRoute
      let level = activeThinking
      if (!busy) {
        preparing = true
        const { routes } = await peer.call(Methods.SessionModels, { session })
        preparing = false
        if (!current()) return
        const latest = meta()
        if (!canSubmit() || session !== latest.session || busy !== latest.busy || activeRoute !== latest.activeRoute ||
            source !== latest.source || bindingEpoch !== latest.bindingEpoch) {
          throw new Error(t('Session changed. Check your message before sending.', '会话已变化，请检查后再发送。'))
        }
        const owner = source || latest.backendId
        const route = activeRoute
          ? routes?.find(r => r.available && r.routeId === activeRoute && r.backendId === owner)
          : historyRoute(latest, routes)
        if (!route) throw new Error(chooseModel())
        routeId = route.routeId
        level = activeThinking || thinking
        if (level && !route.thinking?.includes(level)) level = undefined
      }
      if (!routeId) throw new Error(chooseModel())
      operationId = draft.pending = newOperationId()
      save()
      const op = await peer.call(Methods.SessionSubmit, { operationId, routeId, thinking: level || undefined, session, text: draft.text })
      settle(op)
    } catch (e) {
      if (!operationId && !current()) return
      if (!operationId || (operationId === draft.pending && isMoguError(e) &&
          (e.notDelivered || (e.local && e.code === LocalCodes.NotConnected)))) {
        draft.pending = undefined
        notice.value = oneLine(errorMessage(e))
        save()
      }
    } finally {
      preparing = false
      sending.value = false
    }
    if (draft.pending) void lookup()
  }
  return { draft, sending, checking, notice, available, lookup, send }
}
