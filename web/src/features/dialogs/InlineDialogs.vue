<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, watch } from 'vue'
import type { TranscriptAfterProps } from '@/ext'
import type { Dialog } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { activeTab, tabMeta } from '@/stores/sessions'
import ExtensionDialog from './ExtensionDialog.vue'
import QuestionnaireDialog from './QuestionnaireDialog.vue'
import { remember } from '@/lib/recent'
import { answerDialog, answered, type Reply } from './answers'
import { now } from './clock'
import { dialogDraft, dropDialogDraft, firstShow, pruneDialogDrafts } from './drafts'
import { dialogKey, pendingDialogs } from './pending'
import { ASK_QUESTION_TITLE, Questionnaire } from './questionnaire'

/**
 * The extension dialogs a session waits for, as cards at the end of its
 * transcript (region transcript.after), oldest first. Nothing blocks the
 * page: you may scroll, switch tabs or keep typing and answer later; a card
 * keeps what was chosen or typed (drafts.ts). A card leaves when it is
 * answered here, when another client answers it (not_found), when it
 * expires, or when the snapshot no longer lists it. While disconnected the
 * cards stay visible but disabled; the next snapshot decides again.
 * Read-only recordings never show them.
 */
const props = defineProps<TranscriptAfterProps>()

const session = computed(() => (props.readonly || !props.tab ? '' : props.session || props.tab.session))
const listed = computed(() => tabMeta(props.tab)?.dialogs)
const dialogs = computed<Dialog[]>(() => pendingDialogs(session.value, listed.value, answered.value, now.value))
const disabled = computed(() => connection.state !== 'open' || props.tab?.phase !== 'ready')

/** The parsed questionnaire of an ask-question input, kept per dialog (null: a plain input). */
function questionnaire(d: Dialog): Questionnaire | null {
  if (d.method !== 'input' || d.title !== ASK_QUESTION_TITLE) return null
  return dialogDraft(dialogKey(session.value, d.id), 'questionnaire', () => Questionnaire.parse(d.placeholder))
}

function answer(d: Dialog, reply: Reply) {
  const s = session.value
  void answerDialog(s, d.id, d.bindingEpoch === undefined ? reply : { ...reply, bindingEpoch: d.bindingEpoch }).then((r) => {
    if (r === 'sent' || r === 'gone') dropDialogDraft(dialogKey(s, d.id))
  })
}

// Forget the unfinished answers of dialogs the session no longer lists.
watch(
  listed,
  (list) => {
    if (session.value && list) pruneDialogDrafts(session.value, list.map((d) => d.id))
  },
  { immediate: true },
)

// ---- first appearance: scroll into view, maybe take the keyboard ----

// Plain maps: template refs must not trigger renders.
type Card = { takeFocus?: () => void; $el?: Element }
const cards = new Map<string, Card>()

/**
 * mayTakeFocus: a new card takes the keyboard only from nowhere, from the
 * transcript, or from an empty composer (the command was just sent). It
 * never pulls it away from text being typed.
 */
function mayTakeFocus(): boolean {
  // On touch screens focus would pop up the keyboard uninvited.
  if (typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches) return false
  const a = document.activeElement as HTMLElement | null
  if (!a || a === document.body) return true
  if (a.closest('[data-testid="transcript"]')) return true
  if ((a.tagName === 'TEXTAREA' || a.tagName === 'INPUT') && a.closest('[data-testid="composer"]')) return !(a as HTMLTextAreaElement).value.trim()
  return false
}

let frame = 0
function introduce(list: Dialog[]) {
  if (!session.value || props.tab?.id !== activeTab.value?.id) return
  const fresh = list.filter((d) => firstShow(dialogKey(session.value, d.id)))
  if (!fresh.length) return
  const first = fresh[0]
  // After the transcript restored its scroll position for this tab.
  cancelAnimationFrame(frame)
  frame = requestAnimationFrame(() => {
    const card = cards.get(dialogKey(session.value, first.id))
    const el = card?.$el as HTMLElement | undefined
    el?.scrollIntoView?.({ block: 'nearest', behavior: 'smooth' })
    if (!disabled.value && mayTakeFocus()) card?.takeFocus?.()
  })
}
watch(dialogs, (list) => void nextTick(() => introduce(list)), { immediate: true })
onBeforeUnmount(() => cancelAnimationFrame(frame))

const binders = new Map<string, (c: unknown) => void>()
function bind(key: string) {
  return binders.get(key) ?? remember(binders, key, (c: unknown) => {
    if (c) cards.set(key, c as Card)
    else cards.delete(key)
  }, 64)
}

const entries = computed(() => dialogs.value.map(dialog => ({
  questionnaire: questionnaire(dialog),
  input: { dialog, now: now.value, draftKey: dialogKey(session.value, dialog.id), disabled: disabled.value },
})))
</script>

<template>
  <div v-if="dialogs.length" data-testid="inline-dialogs">
    <template v-for="{ questionnaire: q, input } in entries" :key="session + '/' + input.dialog.id">
      <QuestionnaireDialog v-if="q" :ref="bind(input.draftKey)" v-bind="input" :questionnaire="q" @answer="answer(input.dialog, $event)" />
      <ExtensionDialog v-else :ref="bind(input.draftKey)" v-bind="input" @answer="answer(input.dialog, $event)" />
    </template>
  </div>
</template>
