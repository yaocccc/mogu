import { onMounted, ref, shallowRef, watch } from 'vue'
import { once } from '@/lib/once'
import { registerTestReset } from '@/lib/testReset'
import { Codes, Methods, type Dialog, type DialogResponse } from '@/protocol/types'
import { errorCode, errorMessage, isUnknownOutcome } from '@/protocol/errors'
import { call, connection, onReset } from '@/stores/connection'
import { sessions } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { dialogKey, forgetAnswered } from './pending'

/**
 * Answers this client sent. A dialog hides as soon as it is answered here;
 * the daemon removes it from meta.dialogs when the backend takes the answer. Whoever
 * answers first wins: not_found means another client answered (or it
 * expired), and the dialog just stays closed.
 */
export const answered = shallowRef<ReadonlySet<string>>(new Set())

function mark(key: string, on: boolean): void {
  const next = new Set(answered.value)
  if (on) next.add(key)
  else next.delete(key)
  answered.value = next
}

export interface DialogProps {
  dialog: Dialog
  now: number
  draftKey: string
  disabled?: boolean
  focus?: boolean
}
export type Reply = Omit<DialogResponse, 'session' | 'dialog'>

/** The first response closes this instance, even before its parent re-renders. */
export function useDialog(props: DialogProps, emit: (event: 'answer', reply: Reply) => void, focus: () => void) {
  const card = ref<{ root: HTMLElement | null } | null>(null)
  let done = false
  function reply(body: Reply) {
    if (done || props.disabled) return
    done = true
    emit('answer', body)
  }
  onMounted(() => { if (props.focus) focus() })
  return { card, reply, cancel: () => reply({ cancelled: true }) }
}

export type AnswerResult = 'sent' | 'gone' | 'unknown' | 'failed'

/** answerDialog sends one reply (never retried). */
export async function answerDialog(session: string, dialog: string, reply: Reply): Promise<AnswerResult> {
  if (!session || !dialog) return 'failed'
  const gen = connection.generation
  const key = dialogKey(session, dialog)
  mark(key, true)
  try {
    await call(Methods.SessionDialog, { session, dialog, ...reply })
    return 'sent'
  } catch (e) {
    if (errorCode(e) === Codes.NotFound) return 'gone' // answered elsewhere or expired
    if (isUnknownOutcome(e)) {
      // It may have arrived: do not ask again on this connection. After a
      // reconnect the fresh snapshot shows it again if it is still pending.
      if (gen === connection.generation) {
        toast('warning', t('The answer may not have reached the daemon; it was not sent again', '应答可能未送达 daemon，没有重新发送'))
      }
      return 'unknown'
    }
    if (gen === connection.generation) {
      mark(key, false)
      toast('error', t('Reply failed: ', '应答失败：') + errorMessage(e))
    }
    return 'failed'
  }
}

/** installAnswers keeps the answered set small and resets it on reconnect. */
export const installAnswers = once(() => {
  // A new connection brings fresh snapshots: show whatever is still pending.
  const clear = () => {
    answered.value = new Set()
  }
  watch(() => connection.generation, clear)
  onReset(clear)
  watch(
    () => answered.value.size
      ? sessions.tabs.map((tab) => [tab.session, tab.snapshot?.meta?.dialogs] as const)
      : null,
    (list) => {
      if (!list) return
      let cur = answered.value
      for (const [session, dialogs] of list) {
        // Without a snapshot (resubscribing) nothing is known yet.
        if (!session || dialogs === undefined) continue
        cur = forgetAnswered(cur, session, dialogs) ?? cur
      }
      if (cur !== answered.value) answered.value = cur
    },
  )
})

registerTestReset(() => {
  answered.value = new Set()
})
