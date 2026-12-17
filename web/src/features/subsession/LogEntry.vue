<script setup lang="ts">
import { computed } from 'vue'
import { logText, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { statusTitle, toolStatus } from '@/lib/toolStatus'
import type { Item } from '@/protocol/types'
import { ui } from '@/stores/ui'
import { Spinner } from '@/ui'
import LogValue from './LogValue.vue'

const props = defineProps<{ item: Item; stopped: boolean }>()
const thinking = computed(() => {
  if (!ui.showThinking) return ''
  const { role, text, thinking } = props.item
  return logText(role === 'thinking' ? text || thinking : thinking)
})
const tool = computed(() => ['tool', 'toolResult', 'bash'].includes(props.item.role))
const status = computed(() => {
  const state = toolStatus(props.item)
  return props.stopped && state === 'running' ? 'interrupted' : state
})
const message = computed(() => {
  if (tool.value || props.item.role === 'thinking') return ''
  return logText(props.item.text) || (props.item.error ? t('Failed', '失败') : '')
})
</script>

<template>
  <div v-if="thinking || tool || message" class="min-w-0 space-y-2" :data-role="item.role">
    <div v-if="thinking" class="border-l-2 border-line pl-3 text-meta text-muted" data-testid="subsession-thinking">
      <span class="text-caption text-dim">{{ t('Thinking', '思考') }}</span>
      <p class="whitespace-pre-wrap" data-testid="thinking-text">{{ thinking }}</p>
    </div>
    <div v-if="tool" class="space-y-1.5 border-l-2 border-line pl-3" data-testid="subsession-tool" :data-tool="oneLine(item.toolName)" :data-status="status">
      <div class="flex flex-wrap items-center gap-2 text-meta">
        <strong class="font-mono font-semibold">{{ oneLine(item.toolName) || item.role }}</strong>
        <Spinner v-if="status === 'running'" />
        <span v-if="status !== 'done'" :class="status === 'error' ? 'text-danger' : 'text-muted'">{{ statusTitle(status) }}</span>
      </div>
      <LogValue data-log-value="arguments" :label="t('Arguments', '参数')" :value="item.arguments ?? item.toolHint" />
      <LogValue data-log-value="output" :label="t('Output', '输出')" :value="item.text" :class="item.error && 'text-danger'" />
      <LogValue data-log-value="details" :label="t('Details', '详情')" :value="item.details" class="text-muted" />
    </div>
    <p v-else-if="message" class="whitespace-pre-wrap" :class="item.error && 'text-danger'">{{ message }}</p>
  </div>
</template>
