<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Modal } from '@/ui'

const props = defineProps<{
  name: string
  path?: string
  subagentCount?: number
  subagentWorktreeCount?: number
  worktreeBranch?: boolean
  subagentBranchCount?: number
  all: boolean
  run: (removeWorktree: boolean) => void
}>()
const emit = defineEmits<{ close: [] }>()
const title = computed(() => t(`Permanently delete session “${props.name}”?`, `永久删除会话「${props.name}」？`))
const remove = ref(false)
const branchCount = computed(() =>
  (remove.value && props.path && props.worktreeBranch ? 1 : 0) + (props.subagentBranchCount ?? 0),
)
const branchNote = computed(() => {
  const n = branchCount.value
  if (!n) return t('Git branches will be kept.', 'Git 分支保留。')
  return t(
    `Up to ${n} local Git branch${n === 1 ? '' : 'es'} may also be deleted.`,
    `最多可能删除 ${n} 个本地 Git 分支。`,
  )
})
const worktreeWarning = computed(() => {
  const count = props.subagentWorktreeCount ?? 0
  if (count > 0) {
    const trees = `${count} exclusive subagent worktree${count === 1 ? '' : 's'}`
    const scope = remove.value
      ? t(`Deletes the session worktree and ${trees}.`, `将删除当前会话工作树和 ${count} 个子会话独占工作树。`)
      : t(`Deletes ${trees}.`, `将删除 ${count} 个子会话独占工作树。`)
    return scope + t(' Uncommitted changes and untracked files will be permanently lost. ', '未提交的修改和未跟踪文件将永久丢失，') + branchNote.value
  }
  return remove.value
    ? t('Session worktree: uncommitted changes and untracked files will be permanently lost. ', '当前会话工作树：未提交的修改和未跟踪文件将永久丢失，') + branchNote.value
    : ''
})
const cancel = ref<HTMLButtonElement | null>(null)
onMounted(() => cancel.value?.focus())

function confirm() {
  emit('close')
  props.run(remove.value)
}
</script>

<template>
  <Modal :title="title" width="25rem" @close="emit('close')">
    <template #header>
      <h2 class="line-clamp-2 min-w-0 flex-1 text-[15px] font-semibold [overflow-wrap:anywhere]" :title="title">{{ title }}</h2>
    </template>
    <div class="space-y-3">
      <p v-if="all" class="text-sm text-muted">
        {{ t('Permanently deletes all native histories, including subthreads.', '将永久删除全部原生会话及子线程。') }}
      </p>
      <p v-if="subagentCount" class="text-sm">
        {{ t(`Permanently deletes this session and the history of ${subagentCount} direct subagent${subagentCount === 1 ? '' : 's'}, including archived sessions and native subthreads.`,
          `将永久删除此会话和 ${subagentCount} 个直属子会话的历史，包括已归档的子会话和原生子线程。`) }}
      </p>
      <div v-if="path">
        <label class="-my-2 flex cursor-pointer items-center justify-between gap-3 py-2 text-sm font-medium">
          {{ t('Delete worktree', '删除工作树') }}
          <input v-model="remove" type="checkbox" class="size-4 shrink-0 cursor-pointer accent-danger" />
        </label>
        <p class="mt-1 font-mono text-xs leading-5 whitespace-pre-wrap text-muted [overflow-wrap:anywhere]" dir="ltr">{{ path }}</p>
      </div>
      <p v-if="worktreeWarning" role="alert" class="flex items-start gap-1.5 text-xs leading-5 text-danger">
        <Icon name="alert" :size="14" class="mt-0.5" />
        {{ worktreeWarning }}
      </p>
    </div>
    <template #footer>
      <button ref="cancel" type="button" data-testid="confirm-cancel" class="h-9 rounded-lg px-4 text-sm text-muted hover:bg-hover max-md:h-11" @click="emit('close')">
        {{ t('Cancel', '取消') }}
      </button>
      <button type="button" data-testid="confirm-yes" class="h-9 rounded-lg bg-danger-soft px-5 text-sm font-medium text-danger hover:bg-danger/20 max-md:h-11" @click="confirm">
        {{ all ? t('Delete all', '全部删除') : t('Delete', '删除') }}
      </button>
    </template>
  </Modal>
</template>
