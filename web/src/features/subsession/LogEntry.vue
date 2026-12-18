<script setup lang="ts">
import { computed } from 'vue'
import { logText, oneLine, plainLines, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { statusTitle, toolStatus, type ToolStatus } from '@/lib/toolStatus'
import type { Item } from '@/protocol/types'
import { callArgs } from '@/lib/values'
import { ui } from '@/stores/ui'
import { Region, Spinner } from '@/ui'
import ActivityRow from '@/features/plugins/ActivityRow.vue'
import LogValue from './LogValue.vue'

const props = defineProps<{ item: Item; stopped: boolean; foldKey: string; collapseTools: boolean }>()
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
const projection = computed(() => {
  const { role, display } = props.item
  if ((role === 'user' || role === 'assistant') && display?.detail?.length) return display.detail
})
const message = computed(() => {
  if (tool.value || projection.value || props.item.role === 'thinking') return ''
  return logText(props.item.text) || (props.item.error ? t('Failed', '失败') : '')
})

// Status is a visible glyph, its name is read out.
const glyphs: Record<ToolStatus, string> = { running: '○', done: '✓', error: '✗', interrupted: '–' }
const tones: Record<ToolStatus, string> = { running: 'text-accent', done: 'text-success', error: 'text-danger', interrupted: 'text-warning' }

const args = computed(() => props.item.arguments ?? props.item.toolHint)
const present = (v: unknown) => v !== undefined && v !== null && (typeof v !== 'string' || v.trim() !== '')
const expandable = computed(() => [args.value, props.item.text, props.item.details].some(present))

const preview = computed(() => {
  const hint = oneLine(props.item.toolHint)
  if (hint) return truncate(hint, 200)
  if (status.value === 'running') return t('Waiting for output…', '等待输出…')
  const value = oneLine(callArgs(props.item.arguments ?? '').slice(0, 1000))
  if (value) return truncate(value, 200)
  return status.value === 'interrupted' ? statusTitle(status.value) : ''
})
</script>

<template>
  <div v-if="thinking || tool || projection || message" class="min-w-0 space-y-2" :data-role="item.role">
    <div v-if="thinking" class="border-l-2 border-line pl-3 text-meta text-muted" data-testid="subsession-thinking">
      <span class="text-caption text-dim">{{ t('Thinking', '思考') }}</span>
      <p class="whitespace-pre-wrap" data-testid="thinking-text">{{ thinking }}</p>
    </div>
    <div v-if="tool && collapseTools" class="text-meta" data-testid="subsession-tool" :data-tool="oneLine(item.toolName)" :data-status="status">
      <ActivityRow :fold-key="foldKey" :expandable="expandable" :preview="preview">
        <span :class="tones[status]" :title="statusTitle(status)">{{ glyphs[status] }}</span>
        <strong class="ml-[1ch] font-mono font-semibold">{{ oneLine(item.toolName) || item.role }}</strong>
        <span class="sr-only">{{ statusTitle(status) }}</span>
        <template #body>
          <LogValue unclipped data-log-value="arguments" :label="t('Arguments', '参数')" :value="args" />
          <LogValue unclipped data-log-value="output" :label="t('Output', '输出')" :value="item.text" :class="item.error && 'text-danger'" />
          <LogValue unclipped data-log-value="details" :label="t('Details', '详情')" :value="item.details" class="text-muted" />
        </template>
      </ActivityRow>
    </div>
    <div v-else-if="tool" class="space-y-1.5 border-l-2 border-line pl-3" data-testid="subsession-tool" :data-tool="oneLine(item.toolName)" :data-status="status">
      <div class="flex flex-wrap items-center gap-2 text-meta">
        <strong class="font-mono font-semibold">{{ oneLine(item.toolName) || item.role }}</strong>
        <Spinner v-if="status === 'running'" />
        <span v-if="status !== 'done'" :class="status === 'error' ? 'text-danger' : 'text-muted'">{{ statusTitle(status) }}</span>
      </div>
      <LogValue data-log-value="arguments" :label="t('Arguments', '参数')" :value="item.arguments ?? item.toolHint" />
      <LogValue data-log-value="output" :label="t('Output', '输出')" :value="item.text" :class="item.error && 'text-danger'" />
      <LogValue data-log-value="details" :label="t('Details', '详情')" :value="item.details" class="text-muted" />
    </div>
    <div v-else-if="projection" class="space-y-2" :class="item.error && 'text-danger'">
      <Region id="tool.display.blocks" single :blocks="projection" :path="'message:' + foldKey + '/'" />
      <ActivityRow v-if="item.text" class="text-meta text-muted" :fold-key="'original:' + foldKey" expandable>
        {{ t('Original', '原文') }}
        <template #body>
          <pre class="whitespace-pre-wrap font-mono">{{ plainLines(item.text) }}</pre>
        </template>
      </ActivityRow>
    </div>
    <p v-else-if="message" class="whitespace-pre-wrap" :class="item.error && 'text-danger'">{{ message }}</p>
  </div>
</template>
