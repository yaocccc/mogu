import { registerRegion } from '@/ext'
import InlineDialogs from './InlineDialogs.vue'
import PendingHint from './PendingHint.vue'
import { installAnswers } from './answers'
import { installClock } from './clock'

/**
 * Pi extension dialogs (select, confirm, input, editor and the ask-question
 * questionnaire) as cards at the end of their session's transcript, with
 * time limits, and a hint for other sessions that wait for an answer.
 * Nothing pops up over the page: a dialog waits until it is answered.
 */
export function install(): void {
  installAnswers()
  installClock()
  registerRegion('transcript.after', InlineDialogs)
  registerRegion('main.header', PendingHint, { order: 10 })
}
