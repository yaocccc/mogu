<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { errorCode } from '@/protocol/errors'
import { Codes, Methods, type WorktreeCreateParams } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { toast } from '@/stores/ui'
import { setDraftWorktree, type Tab } from '@/stores/sessions'
import { rememberWorktree, worktrees } from '@/stores/worktrees'
import { Button, Icon, Modal } from '@/ui'

const props = defineProps<{ tab: Tab; project: string; trigger: HTMLElement; current: () => boolean }>()
const emit = defineEmits<{ close: []; created: [base: string] }>()
const name = ref('')
const advanced = ref(false)
const options = reactive({ base: '', branch: '', path: '' })
const busy = ref(false)
const error = ref('')
const head = computed(() => {
  const branch = oneLine(worktrees.value.worktrees[0]?.branch)
  return branch ? `${branch} · HEAD` : 'HEAD'
})
const defaultPath = computed(() => {
  const dir = worktrees.value.defaultDir
  if (!dir) return ''
  const separator = dir.startsWith('/') ? '/' : '\\'
  return oneLine(dir + separator + name.value.trim())
})
const fields = computed(() => [
  { id: 'base', label: t('Starting commit', '起始提交'), placeholder: head.value },
  { id: 'branch', label: t('New branch', '新分支'), placeholder: name.value.trim() },
  { id: 'path', label: t('Worktree directory (absolute path)', '工作树目录（绝对路径）'), placeholder: defaultPath.value },
] as const)

let closed = false
onBeforeUnmount(() => { closed = true })
watch(props.current, valid => {
  if (valid) return
  if (busy.value && connection.state !== 'open') toast('warning', unknownOutcome())
  emit('close')
}, { immediate: true })

function close() {
  emit('close')
  props.trigger.focus()
}

function focusNext(event: KeyboardEvent) {
  const fields = Array.from((event.currentTarget as HTMLElement).querySelectorAll<HTMLElement>('input, button:enabled'))
  const i = fields.indexOf(document.activeElement as HTMLElement)
  event.preventDefault()
  fields[(i + (event.shiftKey ? -1 : 1) + fields.length) % fields.length]?.focus()
}

function unknownOutcome() {
  return t('Could not confirm creation. Check the worktrees and branches before trying again.', '无法确认创建结果。请先检查工作树和分支，再决定是否重试。')
}

function failure(e: unknown) {
  switch (errorCode(e)) {
    case Codes.Conflict:
      return t('Choose an unused branch name and directory.', '请选择未被占用的分支名和目录。')
    case Codes.BadRequest:
    case Codes.NotFound:
      return t('Check the name, new branch, starting commit and absolute directory path.', '请检查名称、新分支、起始提交和目录绝对路径。')
    default:
      return unknownOutcome()
  }
}

async function create() {
  if (busy.value || !name.value.trim() || !props.current()) return
  const params: WorktreeCreateParams = { cwd: props.project, name: name.value.trim() }
  for (const { id } of fields.value) {
    if (options[id].trim()) params[id] = options[id].trim()
  }
  if (params.path && !/^(?:\/|[A-Za-z]:[\\/]|\\\\)/.test(params.path)) {
    advanced.value = true
    error.value = t('Enter an absolute path on the daemon host.', '请输入 daemon 主机上的绝对路径。')
    return
  }
  const base = oneLine(params.base || worktrees.value.worktrees[0]?.branch) || 'HEAD'
  busy.value = true
  error.value = ''
  try {
    const tree = await call(Methods.WorktreesCreate, params)
    if (closed || !props.current()) return
    rememberWorktree(props.project, tree)
    if (!setDraftWorktree(props.tab, tree.cwd)) {
      error.value = t('Created but not selected. Reopen the worktree picker.', '已创建但未选用，请重新打开工作树列表。')
      return
    }
    emit('created', base)
    close()
  } catch (e) {
    error.value = failure(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :title="t('New worktree', '新建工作树')" :dismissable="!busy" @close="close" @keydown.tab="focusNext" @keydown.esc.stop>
    <form id="worktree-form" class="space-y-4 text-sm" autocomplete="off" spellcheck="false" @input="error = ''" @submit.prevent="create">
      <label class="block space-y-1.5">
        <span class="font-medium">{{ t('Name', '名称') }}</span>
        <input v-model="name" :readonly="busy" autofocus required placeholder="fix-login" data-testid="worktree-name"
          class="w-full rounded-lg border border-line bg-surface px-3 py-2 outline-none focus:border-accent" />
      </label>
      <div class="space-y-2 text-muted [overflow-wrap:anywhere]" data-testid="worktree-preview">
        <p>
          {{ t('New branch', '新分支') }} <code class="text-fg">{{ options.branch.trim() || name.trim() || '…' }}</code>
          {{ options.base.trim() ? t('from', '基于') : t('from the main workspace at', '基于主工作区当前提交') }}
          <code class="text-fg">{{ options.base.trim() || head }}</code>
        </p>
        <p class="flex items-start gap-2 rounded-lg bg-surface px-3 py-2">
          <Icon name="folder" :size="16" class="mt-0.5 shrink-0" />
          <code>{{ options.path.trim() || defaultPath || t('Default directory', '默认目录') }}</code>
        </p>
      </div>
      <button type="button" :aria-expanded="advanced" class="flex items-center gap-1 text-muted hover:text-fg"
        data-testid="worktree-advanced" @click="advanced = !advanced">
        <Icon :name="advanced ? 'chevron-down' : 'chevron-right'" :size="14" />{{ t('Advanced options', '高级选项') }}
      </button>
      <div v-if="advanced" class="space-y-3">
        <label v-for="field in fields" :key="field.id" class="block space-y-1.5">
          <span class="text-xs font-medium text-muted">{{ field.label }}</span>
          <input v-model="options[field.id]" :readonly="busy" :placeholder="field.placeholder" :data-testid="`worktree-${field.id}`"
            class="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-sm outline-none focus:border-accent" />
        </label>
      </div>
      <p class="flex items-start gap-1.5 text-sm text-muted">
        <Icon name="info" :size="15" class="mt-0.5 shrink-0" />
        {{ t('Uncommitted changes in the main workspace will not be copied.', '不会复制主工作区中未提交的改动。') }}
      </p>
      <p v-if="error" role="alert" class="text-danger">{{ error }}</p>
    </form>
    <template #footer>
      <Button :disabled="busy" @click="close">{{ t('Cancel', '取消') }}</Button>
      <Button variant="primary" type="submit" form="worktree-form" :disabled="busy || !name.trim()" data-testid="worktree-create">
        {{ busy ? t('Creating…', '正在创建…') : t('Create and use', '创建并选用') }}
      </Button>
    </template>
  </Modal>
</template>
