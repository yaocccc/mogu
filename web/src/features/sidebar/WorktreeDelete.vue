<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Modal } from '@/ui'

const props = defineProps<{
  name: string
  path: string
  all: boolean
  run: (removeWorktree: boolean) => void
}>()
const emit = defineEmits<{ close: [] }>()
const title = computed(() => t(`Delete session “${props.name}”?`, `删除会话「${props.name}」？`))
const remove = ref(false)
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
    <p v-if="all" class="mb-3 text-sm text-muted">
      {{ t('Permanently deletes all native histories, including subthreads.', '将永久删除全部原生会话及子线程。') }}
    </p>
    <label class="-my-2 flex cursor-pointer items-center justify-between gap-3 py-2 text-sm font-medium">
      {{ t('Also delete worktree', '同时删除工作树') }}
      <input
        v-model="remove" type="checkbox" role="switch"
        class="h-5 w-9 shrink-0 cursor-pointer appearance-none rounded-full bg-line-strong p-0.5 transition-colors checked:bg-danger before:block before:size-4 before:rounded-full before:bg-white before:shadow-sm before:transition-transform checked:before:translate-x-4"
      />
    </label>
    <p class="mt-1 font-mono text-xs leading-5 whitespace-pre-wrap text-muted [overflow-wrap:anywhere]" dir="ltr">{{ path }}</p>
    <p v-if="remove" role="alert" class="mt-2 flex items-start gap-1.5 text-xs leading-5 text-danger">
      <Icon name="alert" :size="14" class="mt-0.5" />
      {{ t('Uncommitted changes and untracked files will be lost. The branch is kept.', '未提交的修改和未跟踪文件会丢失，保留分支。') }}
    </p>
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
