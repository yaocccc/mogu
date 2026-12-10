<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { argsOf, detailsOf, lineCount, num, str } from './util'
import { headPreview } from './summary'
import ToolShell from './ToolShell.vue'
import OutputView from './OutputView.vue'

/**
 * bash (and user "!command" runs). Unfolded, a short preview: the command
 * (its first lines) and the last lines of its output. The whole output is on
 * the details page.
 */
const props = defineProps<ToolCardProps>()
const command = computed(() => str(argsOf(props.item), 'command', 'cmd'))
const cmd = computed(() => headPreview(command.value, 3))
const exitCode = computed(() => num(detailsOf(props.item), 'exitCode'))
const lines = computed(() => lineCount(props.item.text?.replace(/\s+$/, '')))
const meta = computed(() => {
  const parts: string[] = []
  if (lines.value) parts.push(t(lines.value + ' lines', lines.value + ' 行'))
  if (exitCode.value !== undefined && exitCode.value !== 0) parts.push(t('exit ' + exitCode.value, '退出码 ' + exitCode.value))
  return parts.join(' · ')
})
const empty = computed(() => (props.item.hasResult ? t('(no output)', '（无输出）') : props.item.running ? t('Running…', '运行中…') : ''))
</script>

<template>
  <ToolShell v-bind="props" icon="terminal" :summary="oneLine(command)" :meta="meta">
    <div v-if="command" class="border-b border-line px-3 py-1.5">
      <pre class="whitespace-pre-wrap break-words font-mono text-xs"><span class="select-none text-dim">$ </span>{{ cmd.text }}<span v-if="cmd.hidden" class="text-dim"> …</span></pre>
    </div>
    <OutputView :text="item.text" :error="item.error" :empty="empty" :tail="6" />
  </ToolShell>
</template>
