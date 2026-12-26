<script setup lang="ts">
import { computed } from 'vue'
import { draftProject, isDraft, type Tab } from '@/stores/sessions'
import { oneLine } from '@/lib/format'
import { projectName } from '@/stores/workspace'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import { inWorkspace } from '@/stores/daemons'
import { openLayer } from '@/stores/ui'
import DraftProjectPicker from './DraftProjectPicker.vue'
import WorktreePicker from './WorktreePicker.vue'

function pick(event: MouseEvent) {
  const trigger = event.currentTarget
  inWorkspace(() => openLayer(DraftProjectPicker, { trigger }))
}

const props = defineProps<{ tab: Tab }>()
const project = computed(() => isDraft(props.tab) ? draftProject(props.tab) : props.tab.cwd)
const location = computed(() => props.tab.isolated ? props.tab.cwd : project.value)
</script>

<template>
  <div class="flex h-full flex-col items-center justify-center gap-2 overflow-hidden px-6 text-center transition-opacity"
    :class="tab.draft && 'opacity-50'" data-testid="empty-session">
    <span v-if="tab.isolated" class="text-muted">{{ t('Unsent draft', '未发送草稿') }}</span>
    <button v-else-if="isDraft(tab)" class="max-w-full truncate rounded-control px-2 text-xl font-semibold hover:bg-hover"
      data-testid="draft-project" aria-haspopup="dialog" @click="pick">
      {{ projectName(project) || t('Choose project', '选择项目') }}
      <Icon name="chevron-down" :size="16" class="inline" aria-hidden="true" />
    </button>
    <span v-else class="text-muted">{{ t('No messages yet', '暂无消息') }}</span>
    <bdi class="max-w-full truncate text-sm text-muted" :title="oneLine(location)">{{ oneLine(location) }}</bdi>
    <WorktreePicker v-if="isDraft(tab)" :key="tab.id" :tab="tab" />
  </div>
</template>
