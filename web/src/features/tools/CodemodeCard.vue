<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { argsOf, codemodeCalls, codemodeOutput, detailsOf, str } from './util'
import { isWorkerCall } from './workercall'
import ToolShell from './ToolShell.vue'
import OutputView from './OutputView.vue'
import CallList from './CallList.vue'

/**
 * codemode: the script's first line in the header. Unfolded, a short
 * preview: its latest tool calls (details.calls) and the end of its output.
 * The script, every call and the whole output (with worker() results
 * formatted) are on the details page.
 */
const props = defineProps<ToolCardProps>()
const code = computed(() => str(argsOf(props.item), 'code', 'script'))
const firstLine = computed(() => oneLine(code.value.split('\n').find((l) => l.trim() && !l.trim().startsWith('//')) ?? ''))
const calls = computed(() => codemodeCalls(detailsOf(props.item)))
const workers = computed(() => calls.value.filter((c) => isWorkerCall(c.name)).length)
const out = computed(() => codemodeOutput(props.item.text ?? ''))
const meta = computed(() => {
  const parts: string[] = []
  if (calls.value.length) parts.push(t(calls.value.length + ' calls', calls.value.length + ' 次调用'))
  if (workers.value) parts.push(workers.value + ' worker')
  if (out.value.seconds) parts.push(out.value.seconds + 's')
  return parts.join(' · ')
})
const failed = computed(() => props.item.error || out.value.status === 'failed')
</script>

<template>
  <ToolShell v-bind="props" icon="sparkles" :summary="firstLine" :meta="meta">
    <CallList v-if="calls.length" :calls="calls" :limit="4" class="border-b border-line" />
    <OutputView
      :text="out.output"
      :error="failed"
      :tail="4"
      :empty="item.hasResult ? t('(no output)', '（无输出）') : item.running ? t('Running…', '运行中…') : ''"
    />
  </ToolShell>
</template>
