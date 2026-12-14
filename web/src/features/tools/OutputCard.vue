<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { oneLine, prettyJSON, tokenBadge } from '@/lib/format'
import { argsOf, codemodeCalls, codemodeOutput, detailsOf, lineCount, num, str } from './util'
import { headPreview, toolSummary } from './summary'
import { isWorkerCall } from './workercall'
import ToolShell from './ToolShell.vue'
import OutputView from './OutputView.vue'
import CallList from './CallList.vue'

// Preview a command, recent script calls or generic arguments above the output tail.
// Match the registry's exact names. An unfamiliar namespaced tool uses the fallback.
const props = defineProps<ToolCardProps>()
const card = computed(() => {
  const { item } = props
  if (item.toolName === 'bash') {
    const command = str(argsOf(item), 'command', 'cmd')
    const lines = lineCount(item.text?.trimEnd())
    const exit = num(detailsOf(item), 'exitCode')
    const meta = [lines && t(lines + ' lines', lines + ' 行'), exit && t('exit ' + exit, '退出码 ' + exit)].filter(Boolean).join(' · ')
    return { icon: 'terminal', summary: oneLine(command), meta, command, output: item.text }
  }
  if (item.toolName === 'codemode') {
    const code = str(argsOf(item), 'code', 'script')
    const summary = oneLine(code.split('\n').find(l => l.trim() && !l.trim().startsWith('//')) ?? '')
    const calls = codemodeCalls(detailsOf(item))
    const workers = calls.filter(c => isWorkerCall(c.name)).length
    const { seconds, status, output } = codemodeOutput(item.text ?? '')
    const meta = [
      calls.length && t(calls.length + ' calls', calls.length + ' 次调用'),
      workers && workers + ' worker', seconds && seconds + 's',
    ].filter(Boolean).join(' · ')
    return { icon: 'sparkles', summary, meta, duration: seconds && seconds + 's', calls, output, failed: status === 'failed' }
  }
  return { icon: 'tool', summary: toolSummary(item.arguments), meta: tokenBadge(item.estimatedTokens), output: item.text }
})
const command = computed(() => headPreview(card.value.command, 3))
const args = computed(() => {
  if (card.value.command !== undefined || card.value.calls) return ''
  const json = prettyJSON(props.item.arguments)
  return json === '{}' || json === 'null' ? '' : json
})
</script>

<template>
  <ToolShell v-bind="props" :icon="card.icon" :summary="card.summary" :meta="card.meta" :duration="card.duration">
    <div v-if="card.command" class="border-b border-line px-3 py-1.5">
      <pre class="mg-log"><span class="select-none text-dim">$ </span>{{ command.text }}<span v-if="command.hidden" class="text-dim"> …</span></pre>
    </div>
    <CallList v-else-if="card.calls?.length" :calls="card.calls" :limit="4" class="border-b border-line" />
    <div v-else-if="args" class="border-b border-line">
      <OutputView :text="args" :head="4" class="[&_pre]:text-muted" />
    </div>
    <OutputView
      :text="card.output" :error="item.error || card.failed" :tail="item.toolName === 'bash' ? 6 : 4"
      :empty="item.hasResult ? t('(no output)', '（无输出）') : item.running ? t('Running…', '运行中…') : ''"
    />
  </ToolShell>
</template>
