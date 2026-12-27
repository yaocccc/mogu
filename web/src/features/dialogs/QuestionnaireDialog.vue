<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useDialog, type DialogProps, type Reply } from './answers'
import { t } from '@/lib/i18n'
import { listStep } from '@/ui/keys'
import { Button, Icon } from '@/ui'
import DialogCard from './DialogCard.vue'
import { dialogDraft } from './drafts'

/**
 * Question pages adapted from the original pi-goui host UI (MIT,
 * Copyright (c) 2026 cavaldos). Only the active draft is local. Page
 * changes, saved answers and the review belong to the shared dialog.
 */
const props = defineProps<DialogProps>()
const emit = defineEmits<{ answer: [reply: Reply] }>()
const { card, reply, cancel } = useDialog(props, emit, takeFocus)
defineExpose({ takeFocus })

const { active, questions, submit, problem, message } = props.dialog.questionnaire!
const question = questions[active]
const hasReview = questions.length > 1
const onReview = hasReview && active === questions.length
const canCustom = computed(() => !!question && (!question.noCustom || !question.options?.length))
// A custom value is an alternative, not an extra answer on single-select pages.
const customField = props.explicitSubmit && !question?.multiSelect && !!question?.options?.length && canCustom.value
const tabs = computed(() => hasReview
  ? [
      ...questions.map((x, i) => ({ label: x.label || t(`Question ${i + 1}`, `问题 ${i + 1}`), done: !!x.answer })),
      { label: t('Review', '总结确认'), done: false },
    ]
  : [])

function initialSelected(): number {
  if (onReview || !question || question.multiSelect || !question.options?.length) return 0
  const savedChoice = question.answer?.choices?.[0]
  if (savedChoice) {
    const idx = question.options.indexOf(savedChoice)
    if (idx >= 0) return idx
  }
  if (!customField && question.answer?.custom?.length && canCustom.value) return question.options.length
  return 0
}

// Keep unfinished input and checks while visiting another session.
const q = dialogDraft(props.draftKey, 'question', () => reactive({
  choices: [...(question?.answer?.choices ?? [])],
  custom: [...(question?.answer?.custom ?? [])],
  input: !onReview && !question?.options?.length && !question?.multiSelect,
  text: question?.multiSelect ? '' : question?.answer?.custom?.[0] ?? '',
  selected: initialSelected(),
  note: '',
}))
const field = ref<HTMLInputElement | null>(null)

interface Row {
  label: string
  description?: string
  kind: 'option' | 'custom' | 'type'
  checked: boolean
}
const rows = computed<Row[]>(() => {
  const x = question
  if (!x) return []
  const out: Row[] = (x.options ?? []).map((o, idx) => ({
    label: o,
    description: x.optionDescriptions?.[idx] || undefined,
    kind: 'option',
    checked: q.choices.includes(o),
  }))
  if (x.multiSelect && canCustom.value) for (const c of q.custom) out.push({ label: c, kind: 'custom', checked: true })
  if (canCustom.value && !customField) {
    let type = t('Type your own…', '自己输入…')
    if (!x.multiSelect && q.custom.length) type += t(' (', '（') + q.custom[0] + t(')', '）')
    out.push({ label: type, kind: 'type', checked: !x.multiSelect && q.custom.length > 0 })
  }
  return out
})

function go(page: number) {
  if (hasReview && page !== active) reply({ page })
}

function clickRow(i: number) {
  const row = rows.value[i]
  if (!question || !row) return
  q.selected = i
  q.note = ''
  if (row.kind === 'type') {
    q.input = true
    void nextTick(() => field.value?.focus({ preventScroll: true }))
  } else if (!question.multiSelect) {
    if (props.explicitSubmit) {
      q.choices = [row.label]
      q.custom = []
      q.text = ''
    } else reply({ answer: { choices: [row.label] } })
  } else if (row.kind === 'custom') {
    q.custom.splice(q.custom.indexOf(row.label), 1)
  } else if (row.checked) {
    q.choices.splice(q.choices.indexOf(row.label), 1)
  } else {
    q.choices.push(row.label)
  }
}

function saveInput() {
  if (!q.text.trim()) {
    if (question?.optional && !question.multiSelect) reply({ answer: {} })
    return
  }
  if (!question?.multiSelect) {
    reply({ answer: { custom: [q.text] } })
    return
  }
  if (!q.custom.includes(q.text) && !q.choices.includes(q.text)) q.custom.push(q.text)
  q.selected = 0
  q.text = ''
  q.input = false
}

function submitQuestion() {
  if (customField && q.text.trim()) return saveInput()
  if (!q.choices.length && !q.custom.length) {
    if (question?.optional) {
      reply({ answer: {} })
      return
    }
    q.note = t('Choose at least one', '请至少选择一项')
    return
  }
  reply({ answer: { choices: q.choices, custom: q.custom } })
}

function skipQuestion() {
  if (question?.optional) reply({ answer: {} })
}

function backFromInput() {
  q.input = false
  q.text = question?.multiSelect ? '' : question?.answer?.custom?.[0] ?? ''
}

function onKey(e: KeyboardEvent) {
  if (e.defaultPrevented || (props.explicitSubmit && (e.ctrlKey || e.metaKey) && e.key === 'ArrowDown')) return
  if (props.explicitSubmit && e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
    e.preventDefault()
    if (q.input) saveInput()
    else if (onReview && submit) reply({ value: submit })
    else if (question) submitQuestion()
    return
  }
  if (q.input || e.target instanceof HTMLTextAreaElement) return
  const step = listStep(e)
  if (step) {
    e.preventDefault()
    const count = onReview ? questions.length + Number(!!submit) : rows.value.length
    q.selected = Math.min(count - 1, Math.max(0, q.selected + step))
    void nextTick(() => {
      takeFocus()
      document.activeElement?.scrollIntoView?.({ block: 'nearest' })
    })
  } else if (hasReview && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
    e.preventDefault()
    const count = questions.length + 1
    go((active + (e.key === 'ArrowRight' ? 1 : -1) + count) % count)
  }
}

// The keyboard stays on the highlighted row of the current page.
const focused = () => !!card.value?.root?.contains(document.activeElement)
function takeFocus() {
  const el = card.value?.root
  const opts = { preventScroll: true }
  if (q.input) field.value?.focus(opts)
  else if (onReview && q.selected >= questions.length) el?.querySelector<HTMLElement>('[data-testid="quest-submit"]')?.focus(opts)
  else el?.querySelector<HTMLElement>(`[data-testid="quest-row-${q.selected}"], [data-testid="review-row-${q.selected}"]`)?.focus(opts)
}
watch(() => q.input, () => {
  if (focused() || document.activeElement === document.body) void nextTick(takeFocus)
})
</script>

<template>
  <DialogCard
    ref="card" :dialog="dialog" :now="now"
    :label="explicitSubmit ? t('Waiting for your reply', '等待回复') : hasReview ? t('Answer questions', '回答问题') : (question?.label || t('Answer question', '回答问题'))"
    :disabled="disabled"
    data-testid="questionnaire" @control="onKey" @cancel="cancel" @escape="q.input ? backFromInput() : cancel()"
  >
    <p v-if="message" class="mb-3 whitespace-pre-wrap break-words text-control text-muted" data-testid="quest-message">{{ message }}</p>
    <nav v-if="tabs.length > 1" class="-mx-1 mb-4 flex gap-1 overflow-x-auto pb-1" role="tablist">
      <button
        v-for="(tab, i) in tabs"
        :key="i"
        role="tab"
        :aria-selected="i === active"
        class="flex max-w-[11rem] shrink-0 items-center gap-1 rounded-full border px-3 py-1 text-meta transition-colors"
        :class="i === active ? 'border-accent bg-selected text-selected-fg font-medium' : 'border-line text-muted hover:bg-hover hover:text-fg'"
        :data-testid="'quest-tab-' + i"
        @click="go(i)"
      >
        <span class="truncate">{{ tab.label }}</span>
        <Icon v-if="tab.done" name="check" :size="12" class="text-success" />
      </button>
    </nav>

    <!-- Review page -->
    <template v-if="onReview">
      <p v-if="!submit" class="mb-3 text-control text-warning" role="alert">{{ problem || t('Complete the remaining questions before submitting.', '请先回答剩余问题。') }}</p>
      <p v-else class="mb-3 text-control text-muted">{{ t('Check your answers; choose a question to change it, or Submit to finish.', '请检查答案；选择问题可返回修改，选择确认提交完成。') }}</p>
      <ol class="space-y-1.5">
        <li v-for="(x, i) in questions" :key="i">
          <button
            class="flex w-full items-start gap-3 rounded-control border px-3 py-2.5 text-left text-control transition-colors"
            :class="i === q.selected ? 'border-accent bg-selected text-selected-fg font-medium' : 'border-line hover:bg-hover'"
            :data-testid="'review-row-' + i"
            @mouseenter="q.selected = i"
            @click="go(i)"
          >
            <span class="mt-px w-5 shrink-0 text-meta tabular-nums text-dim">{{ i + 1 }}.</span>
            <span class="min-w-0 flex-1">
              <span class="block whitespace-pre-wrap break-words text-fg">{{ x.question }}</span>
              <span v-if="x.answer" class="mt-0.5 block text-accent">
                <span v-for="(value, n) in [...(x.answer.choices ?? []), ...(x.answer.custom ?? [])]" :key="n" class="block whitespace-pre-wrap break-words">{{ value }}</span>
              </span>
              <span v-else-if="x.optional" class="mt-0.5 block text-dim">{{ t('skipped (optional)', '已跳过（可选）') }}</span>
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
      <p v-if="question.multiSelect || question.optional" class="mt-0.5 text-meta text-dim">
        {{ [question.multiSelect ? t('Choose one or more', '可多选') : '', question.optional ? t('Optional', '可选') : ''].filter(Boolean).join(' · ') }}
      </p>
      <p v-if="problem" class="mt-1.5 text-meta font-medium text-warning" role="alert" data-testid="quest-problem">{{ problem }}</p>
      <p v-if="q.note" class="mt-1.5 text-meta font-medium text-warning" role="alert">{{ q.note }}</p>

      <form v-if="q.input" class="mt-3 flex gap-2" @submit.prevent="saveInput">
        <input
          ref="field"
          v-model="q.text"
          :placeholder="t('Type your answer', '请输入你的答案')"
          class="h-10 min-w-0 flex-1 rounded-control border border-line bg-bg px-3 text-control outline-none placeholder:text-dim focus:border-accent"
          data-testid="quest-input"
          @keydown.enter.prevent="!$event.isComposing && saveInput()"
        />
        <Button type="button" @click="backFromInput">{{ t('Back', '返回') }}</Button>
        <Button type="submit" variant="primary" :disabled="!q.text.trim()">{{ question?.multiSelect ? t('Add', '添加') : (hasReview ? t('Save', '保存') : t('Submit', '提交')) }}</Button>
      </form>

      <div v-else class="mt-3 space-y-1" role="listbox" :aria-multiselectable="question.multiSelect">
        <button
          v-for="(row, i) in rows"
          :key="i"
          role="option"
          :aria-selected="row.checked"
          class="flex w-full items-start gap-2.5 rounded-control border px-3 py-2 text-left text-control transition-colors"
          :class="[i === q.selected ? 'border-accent' : 'border-line', row.checked ? 'bg-selected' : 'hover:bg-hover']"
          :data-testid="'quest-row-' + i"
          @mouseenter="q.selected = i"
          @click="clickRow(i)"
        >
          <span
            v-if="row.kind !== 'type'"
            class="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center border"
            :class="[question.multiSelect ? 'rounded' : 'rounded-full', row.checked ? 'border-accent bg-accent text-on-accent' : 'border-line-strong']"
          >
            <Icon v-if="row.checked" name="check" :size="11" :stroke="3" />
          </span>
          <Icon v-else name="edit" :size="15" class="mt-0.5 text-dim" />
          <span class="min-w-0 flex-1">
            <span class="block whitespace-pre-wrap break-words" :class="row.kind === 'type' && 'text-muted'">{{ row.label }}</span>
            <span v-if="row.description" class="mt-0.5 block whitespace-pre-wrap break-words text-meta text-dim">{{ row.description }}</span>
          </span>
        </button>
      </div>
      <label v-if="customField" class="mt-4 block text-control">
        {{ t('Or write your own answer', '或填写自定义回答') }}
        <textarea v-model="q.text" rows="3" data-testid="quest-custom"
          class="mt-2 block w-full resize-y rounded-control border border-line bg-bg px-3 py-2 focus:border-accent max-md:text-base"
          :placeholder="t('Type a different answer…', '输入选项以外的回答…')"
          @input="q.choices = []; q.custom = []; q.note = ''" />
      </label>
    </template>

    <template #footer>
      <span v-if="!explicitSubmit" class="mr-auto hidden min-w-0 truncate text-meta text-dim lg:inline">
        {{ q.input
          ? (question?.multiSelect
              ? t('Enter add · Esc back', 'Enter 添加 · Esc 返回')
              : (hasReview ? t('Enter save · Esc back', 'Enter 保存 · Esc 返回') : t('Enter submit · Esc back', 'Enter 提交 · Esc 返回')))
          : (hasReview ? t('←→ question · ↑↓ move · Enter choose · Esc cancel', '←→ 切题 · ↑↓ 移动 · Enter 选择 · Esc 取消') : t('↑↓ move · Enter choose · Esc cancel', '↑↓ 移动 · Enter 选择 · Esc 取消')) }}
      </span>
      <slot name="actions" />
      <Button v-if="!explicitSubmit" data-testid="quest-cancel" @click="cancel">{{ t('Cancel', '取消') }}</Button>
      <Button v-if="!onReview && question?.optional" data-testid="quest-skip" @click="skipQuestion">{{ t('Skip', '跳过') }}</Button>
      <Button v-if="onReview && submit" variant="primary" data-testid="quest-submit" @click="reply({ value: submit })">{{ t('Submit', '确认提交') }}</Button>
      <Button v-else-if="question && (question.multiSelect || explicitSubmit) && !q.input" variant="primary" data-testid="quest-submit"
        :disabled="explicitSubmit && !question.optional && !q.choices.length && !q.text.trim() && !q.custom.length" @click="submitQuestion()">
        {{ hasReview ? t('Submit answer', '提交本题') : explicitSubmit ? t('Submit answer', '提交回答') : t('Submit', '确认提交') }}
      </Button>
    </template>
  </DialogCard>
</template>
