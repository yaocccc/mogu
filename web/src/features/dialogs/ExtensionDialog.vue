<script setup lang="ts">
import { computed, nextTick, reactive, ref } from 'vue'
import { useDialog, type DialogProps, type Reply } from './answers'
import { t } from '@/lib/i18n'
import { baseName } from '@/lib/format'
import { listStep } from '@/ui/keys'
import { Button, Icon } from '@/ui'
import DialogCard from './DialogCard.vue'
import { dialogDraft } from './drafts'

/**
 * An extension dialog: select, confirm, input or editor (any other
 * method is shown as input, like the TUI), as a card at the end of the
 * transcript. Nothing forces an answer: the card stays until it is
 * answered, cancelled or expires, and what was typed or chosen survives
 * switching tabs (drafts.ts). Esc inside the card and the close button
 * cancel. Titles, messages and options are shown as plain text.
 */
const props = defineProps<DialogProps>()
const emit = defineEmits<{ answer: [reply: Reply] }>()
const { card, reply, cancel } = useDialog(props, emit, takeFocus)
defineExpose({ takeFocus })

const method = computed(() => (['select', 'confirm', 'editor'].includes(props.dialog.method) ? props.dialog.method : 'input'))
const title = computed(() => props.dialog.title || t('Extension request', '扩展请求'))
const draft = dialogDraft(props.draftKey, 'dialog', () => reactive({ value: props.dialog.prefill ?? '', filter: '', choice: 0 }))
const list = ref<HTMLElement | null>(null)

const options = computed(() => props.dialog.options ?? [])
/** Long lists get a filter field. */
const filtering = computed(() => method.value === 'select' && options.value.length > 6)
const shown = computed(() => {
  const q = draft.filter.trim().toLowerCase()
  const all = options.value.map((label, index) => ({ label, index }))
  return q ? all.filter((o) => o.label.toLowerCase().includes(q)) : all
})

const submit = () => reply({ value: draft.value })
/** Offered by the daemon for supported approvals only; never a shortcut or the default. */
const trustDirectory = computed(() => {
  const path = props.dialog.trustDirectory
  return typeof path === 'string' && (method.value === 'confirm' || method.value === 'select') ? path : ''
})
const trustName = computed(() => {
  const path = trustDirectory.value
  // On Unix a backslash is part of the directory name.
  return path.startsWith('/') ? path.slice(path.lastIndexOf('/') + 1) || path : baseName(path)
})
const trust = () => reply({ trustDirectory: true })
function choose(i: number) {
  const o = shown.value[i]
  if (o) reply({ value: o.label })
}

function focusChoice() {
  void nextTick(() => list.value?.querySelector<HTMLElement>(`[data-index="${draft.choice}"]`)?.focus({ preventScroll: true }))
}

function onKey(e: KeyboardEvent) {
  const m = method.value
  if (m === 'select') {
    const n = shown.value.length
    if (!n) return
    const step = listStep(e)
    if (step) {
      e.preventDefault()
      draft.choice = (draft.choice + step + n) % n
      if (!filtering.value) focusChoice()
    } else if (e.key === 'Enter' && filtering.value && (e.target as HTMLElement)?.tagName === 'INPUT') {
      e.preventDefault()
      choose(draft.choice)
    }
  } else if (m === 'confirm' && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (e.key === 'y' || e.key === 'Y') reply({ confirmed: true })
    else if (e.key === 'n' || e.key === 'N') reply({ confirmed: false })
  } else if (e.key === 'Enter' && (m === 'editor' ? e.ctrlKey || e.metaKey : m === 'input' && (e.target as HTMLElement)?.tagName === 'INPUT')) {
    e.preventDefault()
    submit()
  }
}

/** takeFocus puts the keyboard on the card's first control (the host decides when). */
function takeFocus() {
  const m = method.value
  if (m === 'select' && !filtering.value) return focusChoice()
  // Like the TUI, a confirm starts on "No".
  const selector = m === 'confirm' ? '[data-testid="dialog-no"]' : '[data-autofocus]'
  card.value?.root?.querySelector<HTMLElement>(selector)?.focus({ preventScroll: true })
}
</script>

<template>
  <DialogCard
    ref="card" :dialog="dialog" :now="now" tooltip :label="title" :disabled="disabled"
    data-testid="extension-dialog" :data-method="method" @control="onKey" @cancel="cancel" @escape="cancel"
  >
    <p v-if="dialog.message" class="mb-3 whitespace-pre-wrap break-words text-control text-muted">{{ dialog.message }}</p>

    <template v-if="method === 'select' || (method === 'input' && options.length)">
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

    <p v-if="trustDirectory" class="mt-3 text-meta text-dim" data-testid="dialog-trust-note">
      <bdi class="block whitespace-pre-wrap break-all">{{ trustDirectory }}</bdi>
      {{ t('Permanently auto-approve pending and future supported commands, network access, file changes and permissions across all instances of this backend type with this exact working directory. Actions can affect other paths.', '永久自动批准此类后端所有实例下工作目录完全相同的会话中待处理及后续受支持的命令、联网、文件修改及权限请求。操作可影响目录之外。') }}
    </p>

    <input
      v-else-if="method === 'input'"
      v-model="draft.value"
      data-autofocus
      :placeholder="dialog.placeholder || (options.length ? t('Or type your answer', '或输入你的回答') : '')"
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
      <Button v-if="trustDirectory" variant="danger" class="min-w-0 max-w-full" :title="trustDirectory" data-testid="dialog-trust" @click="trust">
        <span class="truncate">{{ t('Trust (', '信任(') }}<bdi>{{ trustName }}</bdi>)</span>
      </Button>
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
