<script setup lang="ts">
import { ref } from 'vue'
import { t } from '@/lib/i18n'
import { displayPath } from '@/lib/format'
import type { Project } from '@/protocol/types'
import { startDraft } from '@/stores/sessions'
import { browsing, workspace } from '@/stores/workspace'
import { Icon, Modal } from '@/ui'
import { chooseProject } from './actions'
import { sameProject } from './history'
import NameForm from './NameForm.vue'

const props = defineProps<{ trigger: HTMLElement }>()
const emit = defineEmits<{ close: [] }>()
const adding = ref(false)

function cancel() {
  emit('close')
  props.trigger.focus()
}

function choose(project: Project) {
  // Local selection is synchronous; marking it recently used is best effort.
  void chooseProject(project)
  emit('close')
  startDraft()
}

function navigate(event: KeyboardEvent) {
  if (!['Tab', 'ArrowUp', 'ArrowDown'].includes(event.key)) return
  const buttons = Array.from((event.currentTarget as HTMLElement).querySelectorAll('button'))
  const index = buttons.indexOf(event.target as HTMLButtonElement)
  const back = event.key === 'ArrowUp' || (event.key === 'Tab' && event.shiftKey)
  event.preventDefault()
  buttons[(index + (back ? -1 : 1) + buttons.length) % buttons.length]?.focus()
}
</script>

<template>
  <NameForm v-if="adding" @added="startDraft" @close="cancel" />
  <Modal v-else class="draft-picker" :title="t('Choose project', '选择项目')" @close="cancel" @keydown="navigate">
    <button v-for="p in browsing.projects" :key="p.name + '\u0000' + p.cwd"
      class="flex w-full items-center gap-3 rounded-control px-3 py-2 text-left hover:bg-hover aria-[current=true]:bg-selected"
      :aria-current="sameProject(workspace.project, p) || undefined" @click="choose(p)">
      <Icon name="folder" :size="16" class="shrink-0 text-muted" />
      <span class="min-w-0 flex-1">
        <bdi class="block truncate text-sm font-medium" :title="p.name">{{ p.name }}</bdi>
        <span class="block truncate text-left font-mono text-xs text-muted [direction:rtl]" :title="p.cwd">
          <bdi>{{ displayPath(p.cwd, browsing.info?.home) }}</bdi>
        </span>
      </span>
      <Icon v-if="sameProject(workspace.project, p)" name="check" :size="16" class="shrink-0 text-accent" />
    </button>
    <button class="flex w-full items-center gap-3 rounded-control px-3 py-3 text-sm text-muted hover:bg-hover hover:text-fg" @click="adding = true">
      <Icon name="plus" :size="16" />{{ t('Add project…', '添加项目…') }}
    </button>
  </Modal>
</template>

<style scoped>
/* Unlike the shared phone sheet, this picker stays centered over the draft. */
.draft-picker { align-items: center; padding: 1rem; }
.draft-picker :deep([role="dialog"]) { border-radius: 1rem; }
</style>
