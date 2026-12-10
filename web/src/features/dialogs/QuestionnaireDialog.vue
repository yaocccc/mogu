<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import type { Dialog, DialogResponse } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'
import Countdown from './Countdown.vue'
import DialogCard from './DialogCard.vue'
import { dialogDraft } from './drafts'
import { Questionnaire } from './questionnaire'

/**
 * The ask-question questionnaire (one page per question, then a review
 * page). The flow follows the TUI: picking a single-choice option submits
 * that question; multiple choice is checked and then submitted; "Type your
 * own…" adds a custom answer. The reply is encoded exactly like the TUI's.
 *
 * It is a card at the end of the transcript, not a modal: it can wait while
 * you work elsewhere. The questionnaire object (the host keeps it per
 * dialog) and the answer being typed survive switching tabs.
 */
const props = defineProps<{ dialog: Dialog; now: number; questionnaire: Questionnaire; draftKey: string; disabled?: boolean; focus?: boolean }>()
const emit = defineEmits<{ answer: [reply: Omit<DialogResponse, 'session' | 'dialog'>] }>()

const q = reactive(props.questionnaire) as Questionnaire
const typed = dialogDraft(props.draftKey, 'typed', () => ref(''))
const text = typed
const field = ref<HTMLInputElement | null>(null)
let done = false

function finish(value: string | null) {
  if (value === null || done || props.disabled) return
  done = true
  emit('answer', { value })
}
function cancel() {
  if (done || props.disabled) return
  done = true
  emit('answer', { cancelled: true })
}

const question = computed(() => q.current)
const answer = computed(() => q.answers[q.active])
const tabs = computed(() => {
  const list = q.questions.map((x, i) => ({ label: x.label || t(`Question ${i + 1}`, `问题 ${i + 1}`), done: q.answers[i].completed }))
  if (q.hasReview) list.push({ label: t('Review', '总结确认'), done: false })
  return list
})
const note = computed(() => (q.note === 'submit-first' ? t('Submit this question first', '请先提交本题') : q.note === 'choose-one' ? t('Choose at least one', '请至少选择一项') : ''))
const join = (list: string[]) => list.join(t(', ', '、'))

interface Row {
  label: string
  kind: 'option' | 'custom' | 'type'
  checked: boolean
}
const rows = computed<Row[]>(() => {
  const x = question.value
  if (!x) return []
  const a = answer.value
  const out: Row[] = x.options.map((o) => ({ label: o, kind: 'option', checked: a.answers.includes(o) && (x.multiSelect || a.completed) }))
  if (x.multiSelect) for (const c of a.customAnswers) out.push({ label: c, kind: 'custom', checked: true })
  let type = t('Type your own…', '自己输入…')
  if (!x.multiSelect && a.customAnswers.length) type += t(' (', '（') + join(a.customAnswers) + t(')', '）')
  out.push({ label: type, kind: 'type', checked: !x.multiSelect && a.completed && a.wasCustom })
  return out
})

function openInput() {
  q.openInput()
  text.value = ''
  void nextTick(() => field.value?.focus({ preventScroll: true }))
}

function clickRow(i: number) {
  q.selected = i
  if (question.value?.multiSelect) {
    if (i === q.inputRow()) openInput()
    else q.toggle()
    return
  }
  if (i === q.inputRow()) {
    openInput()
    return
  }
  finish(q.submit())
}

function saveInput() {
  const out = q.submit(text.value)
  if (!q.input) text.value = ''
  finish(out)
}

function backFromInput() {
  q.cancelInput()
  text.value = ''
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || props.disabled) return
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    if (q.input) backFromInput()
    else cancel()
    return
  }
  // The answer field handles its own keys (and has just saved on Enter).
  if (q.input || e.defaultPrevented) return
  const tag = (e.target as HTMLElement | null)?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA') return
  const onButton = (e.target as HTMLElement | null)?.tagName === 'BUTTON'
  switch (e.key) {
    case 'ArrowDown':
    case 'ArrowUp':
      e.preventDefault()
      q.move(e.key === 'ArrowDown' ? 1 : -1)
      void nextTick(focusPage) // Enter then acts on the highlighted row
      break
    case 'ArrowLeft':
    case 'ArrowRight':
      e.preventDefault()
      q.step(e.key === 'ArrowRight' ? 1 : -1)
      break
    case ' ':
      if (onButton || !question.value?.multiSelect) return
      e.preventDefault()
      q.toggle()
      if (q.input) openInput()
      break
    case 'Enter':
      if (onButton) return // the button's own click
      e.preventDefault()
      finish(q.submit())
      if (q.input) openInput()
      break
  }
}

// The keyboard stays on the highlighted row of the current page.
const card = ref<{ root: HTMLElement | null } | null>(null)
const focused = () => !!card.value?.root?.contains(document.activeElement)
function focusPage() {
  const el = card.value?.root
  const opts = { preventScroll: true }
  if (q.input) field.value?.focus(opts)
  else if (q.onReview && q.selected >= q.questions.length) el?.querySelector<HTMLElement>('[data-testid="quest-submit"]')?.focus(opts)
  else el?.querySelector<HTMLElement>(`[data-testid="quest-row-${q.selected}"], [data-testid="review-row-${q.selected}"]`)?.focus(opts)
}
/** takeFocus puts the keyboard on the card (the host decides when). */
const takeFocus = () => focusPage()
defineExpose({ takeFocus })
onMounted(() => {
  if (props.focus) focusPage()
})
// A new page replaces the focused button: keep the keys in the card, but
// only if they were there (never pull the focus from elsewhere).
watch(
  () => [q.active, q.input] as const,
  () => {
    if (focused() || document.activeElement === document.body) void nextTick(focusPage)
  },
)

function submitReview() {
  q.selected = q.questions.length
  finish(q.submit())
}
</script>

<template>
  <DialogCard ref="card" :label="t('Answer questions', '回答问题')" :disabled="disabled" data-testid="questionnaire" @keydown="onKey">
    <template #header>
      <Icon name="question" :size="15" class="shrink-0 text-accent" />
      <h2 class="min-w-0 flex-1 truncate text-control font-semibold">{{ t('Answer questions', '回答问题') }}</h2>
      <Countdown :dialog="dialog" :now="now" />
      <button data-close type="button" class="rounded-control p-1 text-muted hover:bg-hover hover:text-fg" :title="t('Cancel', '取消')" @click="cancel">
        <Icon name="x" />
      </button>
    </template>

    <nav v-if="tabs.length > 1" class="-mx-1 mb-4 flex gap-1 overflow-x-auto pb-1" role="tablist">
      <button
        v-for="(tab, i) in tabs"
        :key="i"
        role="tab"
        :aria-selected="i === q.active"
        class="flex max-w-[11rem] shrink-0 items-center gap-1 rounded-full border px-3 py-1 text-meta transition-colors"
        :class="i === q.active ? 'border-accent bg-selected text-selected-fg font-medium' : 'border-line text-muted hover:bg-hover hover:text-fg'"
        :data-testid="'quest-tab-' + i"
        @click="q.go(i)"
      >
        <span class="truncate">{{ tab.label }}</span>
        <Icon v-if="tab.done" name="check" :size="12" class="text-success" />
      </button>
    </nav>

    <!-- Review page -->
    <template v-if="q.onReview">
      <p class="mb-3 text-control text-muted">{{ t('Check your answers; choose a question to change it, or Submit to finish.', '请检查答案；选择问题可返回修改，选择确认提交完成。') }}</p>
      <ol class="space-y-1.5">
        <li v-for="(x, i) in q.questions" :key="i">
          <button
            class="flex w-full items-start gap-3 rounded-control border px-3 py-2.5 text-left text-control transition-colors"
            :class="i === q.selected ? 'border-accent bg-selected text-selected-fg font-medium' : 'border-line hover:bg-hover'"
            :data-testid="'review-row-' + i"
            @mouseenter="q.selected = i"
            @click="q.choose(i)"
          >
            <span class="mt-px w-5 shrink-0 text-meta tabular-nums text-dim">{{ i + 1 }}.</span>
            <span class="min-w-0 flex-1">
              <span class="block whitespace-pre-wrap break-words text-fg">{{ x.question }}</span>
              <span v-if="q.answers[i].completed" class="mt-0.5 block whitespace-pre-wrap break-words text-accent">{{ join(q.answers[i].answers) }}</span>
              <span v-else class="mt-0.5 block text-warning">{{ t('not submitted', '未提交') }}</span>
            </span>
            <Icon name="chevron-right" :size="14" class="mt-0.5 text-dim" />
          </button>
        </li>
      </ol>
    </template>

    <!-- A question -->
    <template v-else-if="question">
      <p class="whitespace-pre-wrap break-words text-body font-medium text-fg" data-testid="quest-question">{{ question.question }}</p>
      <p v-if="question.multiSelect" class="mt-0.5 text-meta text-dim">{{ t('Choose one or more', '可多选') }}</p>
      <p v-if="note" class="mt-1.5 text-meta font-medium text-warning" role="alert">{{ note }}</p>

      <form v-if="q.input" class="mt-3 flex gap-2" @submit.prevent="saveInput">
        <input
          ref="field"
          v-model="text"
          :placeholder="t('Type your answer', '请输入你的答案')"
          class="h-10 min-w-0 flex-1 rounded-control border border-line bg-bg px-3 text-control outline-none placeholder:text-dim focus:border-accent"
          data-testid="quest-input"
          @keydown.enter.prevent="!$event.isComposing && saveInput()"
        />
        <Button type="button" @click="backFromInput">{{ t('Back', '返回') }}</Button>
        <Button type="submit" variant="primary" :disabled="!text.trim()">{{ t('Save', '保存') }}</Button>
      </form>

      <div v-else class="mt-3 space-y-1" role="listbox" :aria-multiselectable="question.multiSelect">
        <button
          v-for="(row, i) in rows"
          :key="i"
          role="option"
          :aria-selected="row.checked"
          class="flex w-full items-center gap-2.5 rounded-control border px-3 py-2 text-left text-control transition-colors"
          :class="[i === q.selected ? 'border-accent' : 'border-line', row.checked ? 'bg-selected' : 'hover:bg-hover']"
          :data-testid="'quest-row-' + i"
          @mouseenter="q.selected = i"
          @click="clickRow(i)"
        >
          <span
            v-if="row.kind !== 'type'"
            class="flex h-4 w-4 shrink-0 items-center justify-center border"
            :class="[question.multiSelect ? 'rounded' : 'rounded-full', row.checked ? 'border-accent bg-accent text-on-accent' : 'border-line-strong']"
          >
            <Icon v-if="row.checked" name="check" :size="11" :stroke="3" />
          </span>
          <Icon v-else name="edit" :size="15" class="text-dim" />
          <span class="min-w-0 flex-1 whitespace-pre-wrap break-words" :class="row.kind === 'type' && 'text-muted'">{{ row.label }}</span>
        </button>
      </div>
    </template>

    <template #footer>
      <span class="mr-auto hidden min-w-0 truncate text-meta text-dim lg:inline">
        {{ q.input ? t('Enter save · Esc back', 'Enter 保存 · Esc 返回') : t('←→ question · ↑↓ move · Enter choose · Esc cancel', '←→ 切题 · ↑↓ 移动 · Enter 选择 · Esc 取消') }}
      </span>
      <Button data-testid="quest-cancel" @click="cancel">{{ t('Cancel', '取消') }}</Button>
      <Button v-if="q.onReview" variant="primary" data-testid="quest-submit" @click="submitReview">{{ t('Submit', '确认提交') }}</Button>
      <Button v-else-if="question?.multiSelect && !q.input" variant="primary" data-testid="quest-submit" @click="finish(q.submitQuestion())">
        {{ t('Submit answer', '提交本题') }}
      </Button>
    </template>
  </DialogCard>
</template>
