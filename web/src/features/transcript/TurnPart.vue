<script setup lang="ts">
import type { Tab } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon, Markdown } from '@/ui'
import { foldScope } from '@/ui/folds'
import type { Part } from './blocks'
import ThinkingBlock from './ThinkingBlock.vue'
import ToolGroup from './ToolGroup.vue'

const props = defineProps<{ part: Part; tab: Tab | null; session: string; readonly: boolean; previewFiles: boolean }>()
const emit = defineEmits<{ previewFile: [path: string] }>()
</script>

<template>
  <ThinkingBlock v-if="part.kind === 'thinking'" :part="part" :scope="foldScope(props)" />
  <ToolGroup v-else-if="part.kind === 'tools'" :id="part.key" :items="part.items" :indexes="part.indexes" :tab="tab" :session="session" :readonly="readonly" />
  <div v-else-if="part.item.error" class="my-2 rounded-card border border-danger/30 bg-danger-soft px-3 py-2" data-role="error">
    <p class="mb-1 flex items-center gap-1.5 text-meta font-medium text-danger">
      <Icon name="alert" :size="13" />{{ t('Response ended with an error', '回复因错误结束') }}
    </p>
    <Markdown v-if="part.item.text" :key="foldScope(props)" :id="part.item.id" :text="part.item.text" :streaming="part.item.running" compact />
  </div>
  <div v-else class="my-1" data-role="reply">
    <Markdown
      :key="foldScope(props)" :id="part.item.id" :text="part.item.text ?? ''" :streaming="part.item.running"
      :preview-files="previewFiles" @preview-file="emit('previewFile', $event)"
    />
  </div>
</template>
