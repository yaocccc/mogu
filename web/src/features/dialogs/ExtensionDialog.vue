<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import type { Dialog, DialogResponse } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'
import Countdown from './Countdown.vue'
import DialogCard from './DialogCard.vue'
import { dialogDraft } from './drafts'

/**
 * A Pi extension dialog: select, confirm, input or editor (any other
 * method is shown as input, like the TUI), as a card at the end of the
 * transcript. Nothing forces an answer: the card stays until it is
 * answered, cancelled or expires, and what was typed or chosen survives
 * switching tabs (drafts.ts). Esc inside the card and the close button
 * cancel. Titles, messages and options are shown as plain text.
 */
const props = defineProps<{ dialog: Dialog; now: number; draftKey: string; disabled?: boolean; focus?: boolean }>()
const emit = defineEmits<{ answer: [reply: Omit<DialogResponse, 'session' | 'dialog'>] }>()

const method = computed(() => (['select', 'confirm', 'editor'].includes(props.dialog.method) ? props.dialog.method : 'input'))
const title = computed(() => props.dialog.title || t('Extension request', '扩展请求'))
const draft = dialogDraft(props.draftKey, 'dialog', () => reactive({ value: props.dialog.prefill ?? '', filter: '', choice: 0 }))
const list = ref<HTMLElement | null>(null)
const card = ref<{ root: HTMLElement | null } | null>(null)
let done = false

const options = computed(() => props.dialog.options ?? [])
/** Long lists get a filter field, as in pi-goui ("Type to filter…"). */
const filtering = computed(() => method.value === 'select' && options.value.length > 6)
const shown = computed(() => {
  const q = draft.filter.trim().toLowerCase()
  const all = options.value.map((label, index) => ({ label, index }))
  return q ? all.filter((o) => o.label.toLowerCase().includes(q)) : all
})

function reply(r: Omit<DialogResponse, 'session' | 'dialog'>) {
  if (done || props.disabled) return
  done = true
  emit('answer', r)
}
const cancel = () => reply({ cancelled: true })
const submit = () => reply({ value: draft.value })
function choose(i: number) {
  const o = shown.value[i]
  if (o) reply({ value: o.label })
}

function el(selector: string): HTMLElement | null {
  return card.value?.root?.querySelector<HTMLElement>(selector) ?? null
}
function focusChoice() {
  void nextTick(() => list.value?.querySelector<HTMLElement>(`[data-index="${draft.choice}"]`)?.focus({ preventScroll: true }))
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || props.disabled) return
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    cancel()
    return
  }
  const m = method.value
  if (m === 'select') {
    const n = shown.value.length
    if (!n) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      draft.choice = (draft.choice + (e.key === 'ArrowDown' ? 1 : -1) + n) % n
      if (!filtering.value) focusChoice()
    } else if (e.key === 'Enter' && filtering.value && (e.target as HTMLElement)?.tagName === 'INPUT') {
      e.preventDefault()
      choose(draft.choice)
    }
  } else if (m === 'confirm' && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (e.key === 'y' || e.key === 'Y') reply({ confirmed: true })
    else if (e.key === 'n' || e.key === 'N') reply({ confirmed: false })
  } else if (m === 'editor' && e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
    e.preventDefault()
    submit()
  } else if (m === 'input' && e.key === 'Enter' && (e.target as HTMLElement)?.tagName === 'INPUT') {
    e.preventDefault()
    submit()
  }
}

/** takeFocus puts the keyboard on the card's first control (the host decides when). */
function takeFocus() {
  const m = method.value
  if (m === 'select' && !filtering.value) return focusChoice()
  // Like the TUI, a confirm starts on "No".
  const target = m === 'confirm' ? el('[data-testid="dialog-no"]') : el('[data-autofocus]')
  target?.focus({ preventScroll: true })
}
defineExpose({ takeFocus })
onMounted(() => {
  if (props.focus) takeFocus()
})
</script>

<template>
  <DialogCard ref="card" :label="title" :disabled="disabled" data-testid="extension-dialog" :data-method="method" @keydown="onKey">
    <template #header>
      <Icon name="question" :size="15" class="shrink-0 text-accent" />
      <h2 class="min-w-0 flex-1 truncate text-control font-semibold" :title="title">{{ title }}</h2>
      <Countdown :dialog="dialog" :now="now" />
      <button data-close type="button" class="rounded-control p-1 text-muted hover:bg-hover hover:text-fg" :title="t('Cancel', '取消')" @click="cancel">
        <Icon name="x" />
      </button>
    </template>

    <p v-if="dialog.message" class="mb-3 whitespace-pre-wrap break-words text-control text-muted">{{ dialog.message }}</p>

    <template v-if="method === 'select'">
      <input
        v-if="filtering"
        v-model="draft.filter"
        data-autofocus
        :placeholder="t('Type to filter…', '输入以筛选…')"
        class="mb-2 h-9 w-full rounded-control border border-line bg-bg px-3 text-control outline-none placeholder:text-dim focus:border-accent"
        @input="draft.choice = 0"
      />
      <div ref="list" role="listbox" class="max-h-80 space-y-1 overflow-y-auto">
        <button
          v-for="(o, i) in shown"
          :key="o.index"
          type="button"
          role="option"
          :data-index="i"
          :aria-selected="i === draft.choice"
          class="flex w-full items-center gap-2 rounded-control border px-3 py-2 text-left text-control outline-none transition-colors"
          :class="i === draft.choice ? 'border-accent bg-selected text-selected-fg font-medium' : 'border-line text-fg hover:bg-hover'"
          @mouseenter="draft.choice = i"
          @focus="draft.choice = i"
          @click="choose(i)"
        >
          <span class="min-w-0 flex-1 whitespace-pre-wrap break-words">{{ o.label }}</span>
          <Icon v-if="i === draft.choice" name="chevron-right" :size="14" class="text-accent" />
        </button>
        <p v-if="!shown.length" class="px-1 py-2 text-control text-dim">{{ t('No matching option', '没有匹配的选项') }}</p>
      </div>
    </template>

    <input
      v-else-if="method === 'input'"
      v-model="draft.value"
      data-autofocus
      :placeholder="dialog.placeholder"
      class="h-10 w-full rounded-control border border-line bg-bg px-3 text-control outline-none placeholder:text-dim focus:border-accent"
      data-testid="dialog-input"
    />

    <template v-else-if="method === 'editor'">
      <textarea
        v-model="draft.value"
        data-autofocus
        rows="8"
        spellcheck="false"
        class="block w-full resize-y rounded-control border border-line bg-bg p-3 font-mono text-ui leading-relaxed outline-none focus:border-accent"
        data-testid="dialog-editor"
      />
      <p class="mt-1.5 text-meta text-dim">{{ t('Ctrl+Enter to submit · Enter for a new line', 'Ctrl+Enter 提交 · Enter 换行') }}</p>
    </template>

    <template #footer>
      <span v-if="!dialog.timeoutMs" class="mr-auto hidden min-w-0 truncate text-meta text-dim sm:inline">{{ t('You can answer later; the session waits.', '可以稍后回答，会话会一直等待。') }}</span>
      <template v-if="method === 'confirm'">
        <Button data-testid="dialog-no" @click="reply({ confirmed: false })">{{ t('No', '否') }}</Button>
        <Button variant="primary" data-testid="dialog-yes" @click="reply({ confirmed: true })">{{ t('Yes', '是') }}</Button>
      </template>
      <template v-else>
        <Button data-testid="dialog-cancel" @click="cancel">{{ t('Cancel', '取消') }}</Button>
        <Button v-if="method !== 'select'" variant="primary" data-testid="dialog-submit" @click="submit">{{ t('Submit', '提交') }}</Button>
      </template>
    </template>
  </DialogCard>
</template>
