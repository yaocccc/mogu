<script setup lang="ts">
import type { Project } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { inWorkspace } from '@/stores/daemons'
import { activeTab, setDraftWorktree, startDraft } from '@/stores/sessions'
import { closeDrawer } from '@/stores/ui'
import { ActionMenu, Icon, IconButton } from '@/ui'
import { chooseProject, projectMenu } from './actions'

defineProps<{ project?: Project; name: string; cwd: string; folded: boolean; waiting?: boolean }>()
const emit = defineEmits<{ toggle: []; draft: [] }>()

function openDraft(project: Project) {
  inWorkspace(() => {
    void chooseProject(project)
    startDraft()
    // Selecting the same project normally retains its previous checkout.
    if (activeTab.value?.projectCwd) setDraftWorktree(activeTab.value, project.cwd)
    closeDrawer()
    emit('draft')
  })
}
</script>

<template>
  <div class="group flex items-center rounded-control pr-1 hover:bg-hover focus-within:bg-hover" data-testid="project-heading">
    <button class="flex h-9 min-w-0 flex-1 items-center gap-2 px-3 text-control max-md:h-11"
      :aria-expanded="!folded" :title="cwd" data-testid="project-toggle" @click="emit('toggle')">
      <Icon name="folder" :size="16" class="shrink-0 text-muted" />
      <bdi class="truncate">{{ name }}</bdi>
      <span v-if="folded && waiting" class="size-2 shrink-0 rounded-full bg-warning" role="img"
        :aria-label="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark" />
    </button>
    <template v-if="project">
      <ActionMenu class="[&>button]:grid [&>button]:size-8 [&>button]:place-items-center max-md:[&>button]:size-10 pointer-coarse:[&>button]:opacity-100"
        :entries="projectMenu(project)" :label="t('Project actions', '项目操作') + ' · ' + name" testid="project-actions" />
      <IconButton icon="plus" :size="16" :label="t('New session', '新会话') + ' · ' + name"
        class="grid size-8 shrink-0 place-items-center rounded-control text-muted opacity-0 hover:bg-line hover:text-fg group-hover:opacity-100 group-focus-within:opacity-100 max-md:size-10 max-md:opacity-100 pointer-coarse:opacity-100"
        data-testid="project-new-session" @click="openDraft(project)" />
    </template>
  </div>
</template>
