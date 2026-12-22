<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Methods, type GitStatus } from '@/protocol/types'
import { draftProjectCwd, isDraft, type Tab } from '@/stores/sessions'
import { projectName } from '@/stores/workspace'
import { call, connection } from '@/stores/connection'
import { displayBaseRef } from '@/stores/worktrees'
import { baseName, trimDir } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import { inWorkspace } from '@/stores/daemons'
import { openLayer } from '@/stores/ui'
import DraftProjectPicker from './DraftProjectPicker.vue'
import WorktreePicker from './WorktreePicker.vue'

const props = defineProps<{ tab: Tab }>()

const projectCwd = computed(() => draftProjectCwd(props.tab))

// The branch of the draft's directory, from the lightweight fs.git status.
const git = ref<GitStatus | null>(null)
watch(
  () => [isDraft(props.tab), props.tab.cwd, connection.state, connection.generation] as const,
  async ([draft, cwd, state], _, cleanup) => {
    git.value = null
    if (!draft || !cwd || state !== 'open') return
    let current = true
    cleanup(() => { current = false })
    try {
      const res = await call(Methods.FSGit, { cwd })
      if (current) git.value = res?.git ?? null
    } catch {
      // Older daemons and non-Git directories simply hide the selector.
    }
  },
  { immediate: true },
)

const showWorktree = computed(() => isDraft(props.tab) && (!!git.value || !!props.tab.worktree))

const worktreeLabel = computed(() => {
  const wt = props.tab.worktree
  if (wt?.mode === 'create') {
    const from = wt.base ? ` ← ${displayBaseRef(wt.base)}` : ''
    return t('New worktree · ', '新建 · ') + (wt.branch || t('Auto branch', '自动分支')) + from
  }
  const branch = git.value?.branch ? ` · ${git.value.branch}` : ''
  if (wt?.mode === 'existing' && trimDir(props.tab.cwd) !== trimDir(projectCwd.value)) {
    return 'Worktree' + (branch || ` · ${baseName(props.tab.cwd)}`)
  }
  return t('Current directory', '当前目录') + branch
})

function pick(event: MouseEvent) {
  const trigger = event.currentTarget
  inWorkspace(() => openLayer(DraftProjectPicker, { trigger }))
}

function pickWorktree(event: MouseEvent) {
  const trigger = event.currentTarget
  inWorkspace(() => openLayer(WorktreePicker, { tab: props.tab, trigger }))
}
</script>

<template>
  <div class="flex h-full flex-col items-center justify-center gap-2 overflow-hidden px-6 text-center transition-opacity"
    :class="tab.draft && 'opacity-75 hover:opacity-100 focus-within:opacity-100'" data-testid="empty-session">
    <button v-if="isDraft(tab)" class="max-w-full truncate rounded-control px-2 text-xl font-semibold hover:bg-hover"
      data-testid="draft-project" aria-haspopup="dialog" @click="pick">
      {{ projectName(projectCwd) || t('Choose project', '选择项目') }}
      <Icon name="chevron-down" :size="16" class="inline" aria-hidden="true" />
    </button>
    <span v-else class="text-muted">{{ t('No messages yet', '暂无消息') }}</span>
    <bdi class="max-w-full truncate text-sm text-muted" :class="tab.draft && 'opacity-70'" :title="tab.cwd" data-testid="empty-cwd">{{ tab.cwd }}</bdi>
    <button
      v-if="showWorktree"
      type="button"
      class="mt-1 inline-flex max-w-full items-center gap-1.5 rounded-full border px-3 py-1 text-xs transition-colors hover:bg-hover"
      :class="tab.worktree?.mode === 'create'
        ? 'border-dashed border-accent/60 bg-accent-soft/50 text-accent'
        : tab.worktree?.mode === 'existing'
          ? 'border-accent/40 bg-accent-soft/40 text-accent'
          : 'border-line bg-surface/80 text-muted hover:text-fg'"
      data-testid="draft-worktree"
      aria-haspopup="dialog"
      @click="pickWorktree"
    >
      <Icon name="branch" :size="13" class="shrink-0" aria-hidden="true" />
      <bdi class="truncate font-mono">{{ worktreeLabel }}</bdi>
      <Icon name="chevron-down" :size="13" class="shrink-0 opacity-75" aria-hidden="true" />
    </button>
  </div>
</template>
