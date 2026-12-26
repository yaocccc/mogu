<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { t } from '@/lib/i18n'
import { errorCode } from '@/protocol/errors'
import { Codes, Methods } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { draftProject, setDraftWorktree, type Tab } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { rememberWorktree } from '@/stores/worktrees'
import { Icon } from '@/ui'

const props = defineProps<{ tab: Tab; exists: boolean }>()
const name = defineModel<string>({ required: true })
const emit = defineEmits<{ created: [] }>()
const busy = ref(false)
const error = ref('')
defineExpose({ busy })

let closed = false
onBeforeUnmount(() => {
  closed = true
  if (busy.value && connection.state !== 'open') toast('warning', unknownOutcome())
})

function unknownOutcome() {
  return t('Could not confirm creation. Check the worktrees and branches before trying again.', '无法确认创建结果。请先检查工作树和分支，再决定是否重试。')
}

function failure(e: unknown) {
  switch (errorCode(e)) {
    case Codes.Conflict:
      return t('That name is already in use. Choose another name.', '名称已被占用，请换一个名称。')
    case Codes.BadRequest:
    case Codes.NotFound:
      return t('Check the worktree name and try again.', '请检查工作树名称后重试。')
    default:
      return unknownOutcome()
  }
}

async function create() {
  if (busy.value || props.exists || !name.value.trim()) return
  const { tab } = props
  const cwd = tab.cwd
  const project = draftProject(tab)
  const generation = connection.generation
  busy.value = true
  error.value = ''
  try {
    // The daemon uses the main workspace HEAD and a branch named after the worktree.
    const tree = await call(Methods.WorktreesCreate, { cwd: project, name: name.value.trim() })
    if (closed || props.tab !== tab || tab.cwd !== cwd || draftProject(tab) !== project ||
      connection.generation !== generation) return
    rememberWorktree(project, tree)
    if (!setDraftWorktree(tab, tree.cwd)) {
      error.value = t('Created but not selected. Reopen the worktree picker.', '已创建但未选用，请重新打开工作树列表。')
      return
    }
    emit('created')
  } catch (e) {
    error.value = failure(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="flex items-center gap-2 px-2 py-1">
    <Icon name="search" :size="16" class="shrink-0 text-muted" />
    <input v-model="name" :readonly="busy" autocomplete="off" autocapitalize="off" spellcheck="false"
      data-testid="worktree-name" class="min-w-0 flex-1 bg-transparent py-1.5 text-sm outline-none placeholder:text-muted"
      :aria-label="t('Worktree name', '工作树名称')" :placeholder="t('Search or enter a new name', '搜索或输入新工作树名称')"
      @input="error = ''" />
    <button type="button" data-testid="worktree-create" :disabled="busy || exists || !name.trim()" @click="create"
      class="flex shrink-0 items-center gap-1 rounded-lg px-2 py-1.5 text-sm text-accent enabled:hover:bg-hover disabled:text-muted max-md:min-h-10">
      <Icon name="plus" :size="15" />{{ busy ? t('Creating…', '正在创建…') : t('Create', '新建') }}
    </button>
  </div>
  <p v-if="error" role="alert" class="px-3 py-1 text-sm text-danger">{{ error }}</p>
</template>
