<script setup lang="ts">
import { computed, reactive } from 'vue'
import type { ToolCardProps } from '@/ext'
import { countByKind, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import { MAX_SCAN, findWorkerResults, pairResults, scriptOutput, workerCalls, type CodemodeWorkerCall } from './codemode'
import type { Contract } from './format'
import { statusStyle } from './model'
import ContractPanel from './ContractPanel.vue'
import WorkerBatchReport from './WorkerBatchReport.vue'

/**
 * The worker() calls of a codemode script on its details page (region
 * 'tool.codemode.detail'): each call's task contracts, from its argument
 * preview, and its result, found in the script's output. Either side may
 * be missing (a cut preview, a script that printed nothing of the result):
 * what is not there is not shown. "Raw" shows the recorded text as is.
 */
const props = defineProps<ToolCardProps>()

const view = computed(() => {
  const calls = workerCalls(props.item.details)
  if (!calls.length) return { calls, left: [], skipped: false }
  const found = findWorkerResults(scriptOutput(props.item.text ?? ''))
  const left = pairResults(calls, found.results)
  return { calls, left, skipped: found.skipped }
})
const raw = reactive<Record<number, boolean>>({})
const TONE: Record<string, string> = { success: 'text-success', warning: 'text-warning', danger: 'text-danger', muted: 'text-dim' }

function callState(c: CodemodeWorkerCall): 'running' | 'error' | 'cancelled' | 'done' {
  const s = c.status.toLowerCase()
  if (s === 'cancelled' || s === 'canceled') return 'cancelled'
  if (c.error || s === 'error' || s === 'failed') return 'error'
  if (s === 'running' || s === 'pending') return 'running'
  return 'done'
}
function contractMode(c: Contract): string {
  const f = c.fields.find((x) => x.key === 'mode')
  return f && 'text' in f ? oneLine(f.text) : ''
}
function callLabel(c: CodemodeWorkerCall): string {
  if (c.cancel) return t('Cancel batch', '取消批次')
  if (c.batchId && !c.contracts.length) return t('Wait for batch', '等待批次')
  const n = c.contracts.length
  if (!n) return c.cut ? t('Tasks (arguments cut)', '任务（参数已截断）') : ''
  const modes = c.cut ? [] : c.contracts.map((x) => contractMode(x))
  const count = (c.cut ? '≥' : '') + n
  return countByKind(modes) || t(count + (n === 1 && !c.cut ? ' task' : ' tasks'), count + ' 个任务')
}
function seconds(ms?: number): string {
  if (ms === undefined || ms < 0) return ''
  return ms < 1000 ? Math.round(ms) + 'ms' : (ms / 1000).toFixed(1) + 's'
}
function titleOf(k: Contract): string {
  for (const key of ['title', 'objective']) {
    const f = k.fields.find((x) => x.key === key)
    if (f && (f.kind === 'inline' || f.kind === 'text')) return f.text.split('\n')[0]
  }
  return ''
}
function prettyArgs(c: CodemodeWorkerCall): string {
  if (c.cut) return c.args
  try {
    return JSON.stringify(JSON.parse(c.args), null, 2)
  } catch {
    return c.args
  }
}
function headIcon(c: CodemodeWorkerCall): { icon: string; tone: string } {
  const s = callState(c)
  if (s === 'error') return { icon: '✗', tone: 'danger' }
  if (s === 'cancelled') return { icon: '■', tone: 'muted' }
  if (c.result?.status) return statusStyle(c.result.status)
  return { icon: '✓', tone: 'success' }
}
</script>

<template>
  <section v-if="view.calls.length" class="space-y-2" data-testid="codemode-workers">
    <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">Worker</h3>
    <p v-if="view.skipped" class="text-meta text-dim">
      {{ t('The output is over ' + MAX_SCAN / 1e6 + ' MB, so it was not searched for Worker results; it is shown as is below.', '输出超过 ' + MAX_SCAN / 1e6 + ' MB，未查找 Worker 结果；原文见下方输出。') }}
    </p>
    <div
      v-for="c in view.calls"
      :key="c.position"
      class="overflow-hidden rounded-control border border-line bg-surface"
      data-testid="codemode-worker"
      :data-status="callState(c)"
    >
      <div class="flex min-w-0 items-center gap-2 border-b border-line bg-panel/60 px-3 py-1.5 text-meta">
        <Spinner v-if="callState(c) === 'running'" class="text-warning" />
        <span v-else class="w-3 shrink-0 text-center font-mono" :class="TONE[headIcon(c).tone]">{{ headIcon(c).icon }}</span>
        <span class="shrink-0 font-mono font-medium">worker</span>
        <span class="min-w-0 flex-1 truncate text-muted">{{ callLabel(c) }}</span>
        <span v-if="seconds(c.durationMs)" class="shrink-0 font-mono text-caption text-dim tabular-nums">{{ seconds(c.durationMs) }}</span>
        <span class="flex shrink-0 overflow-hidden rounded-control border border-line text-caption" role="group" :aria-label="t('View', '视图')">
          <button
            class="px-1.5 py-0.5"
            :class="!raw[c.position] ? 'bg-selected text-selected-fg font-medium' : 'text-dim hover:bg-hover'"
            :aria-pressed="!raw[c.position]"
            data-testid="worker-formatted"
            @click="raw[c.position] = false"
          >
            {{ t('Formatted', '格式化') }}
          </button>
          <button
            class="border-l border-line px-1.5 py-0.5"
            :class="raw[c.position] ? 'bg-selected text-selected-fg font-medium' : 'text-dim hover:bg-hover'"
            :aria-pressed="!!raw[c.position]"
            data-testid="worker-raw"
            @click="raw[c.position] = true"
          >
            {{ t('Raw', '原文') }}
          </button>
        </span>
      </div>
      <p v-if="c.error" class="whitespace-pre-wrap break-words px-3 py-1.5 font-mono text-meta text-danger">{{ c.error }}</p>

      <template v-if="!raw[c.position]">
        <p v-if="c.cut" class="px-3 pt-1.5 text-caption text-dim" data-testid="worker-args-cut">
          <Icon name="alert" :size="11" class="mr-0.5 inline align-[-1px]" />
          {{ t('Pi records only the first 200 characters of the arguments; what could be read is shown.', 'Pi 只记录参数的前 200 个字符，这里显示能读出的部分。') }}
        </p>
        <ContractPanel v-for="(k, i) in c.contracts" :key="'k' + i" :contract="k" />
        <WorkerBatchReport v-if="c.result" :result="c.result" :titles="c.contracts.map(titleOf)" />
        <p v-else-if="callState(c) === 'done'" class="px-3 py-2 text-meta text-dim" data-testid="worker-no-result">
          {{ t('The script output has no result of this call.', '脚本输出里没有这次调用的结果。') }}
        </p>
      </template>
      <div v-else class="space-y-2 p-3" data-testid="worker-raw-view">
        <div>
          <h4 class="mb-1 text-caption font-medium text-dim">{{ t('Arguments (as recorded)', '参数（按记录）') }}</h4>
          <pre class="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-2 font-mono text-meta">{{ prettyArgs(c) || '—' }}</pre>
        </div>
        <div>
          <h4 class="mb-1 text-caption font-medium text-dim">{{ t('Result (from the output)', '结果（取自输出）') }}</h4>
          <pre class="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-2 font-mono text-meta">{{ c.result?.raw || '—' }}</pre>
        </div>
      </div>
    </div>

    <template v-if="view.left.length">
      <h4 class="pt-1 text-meta font-medium text-muted">{{ t('Other Worker results in the output', '输出中的其他 Worker 结果') }}</h4>
      <div v-for="(r, i) in view.left" :key="'left' + i" class="overflow-hidden rounded-control border border-line bg-surface" data-testid="worker-unpaired">
        <WorkerBatchReport :result="r" />
      </div>
    </template>
  </section>
</template>
