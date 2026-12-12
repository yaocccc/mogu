<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ToolCardProps } from '@/ext'
import { currentTool } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { prettyJSON } from '@/lib/format'
import { toast } from '@/stores/ui'
import { Button, Icon, Region, Spinner } from '@/ui'
import { argsOf, codemodeCalls, codemodeOutput, detailsOf, num, pathOf, readSource, str, toolKind, toolStatus } from './util'
import { changeOf } from './diff'
import { languageForPath } from '@/lib/highlight'
import CodeView from './CodeView.vue'
import DiffView from './DiffView.vue'
import CallList from './CallList.vue'

/**
 * The details page of a tool call (opened by "View ↗"). It follows the live
 * item while the tool still streams, shows the tool's main content in full
 * (diff, file text, command output, script) and its raw arguments and
 * details. Everything is plain text except highlighted code from renderCode.
 */
const props = defineProps<ToolCardProps>()
const cur = computed(() => currentTool(props.tab, props.item))
const kind = computed(() => toolKind(cur.value.toolName))
const status = computed(() => toolStatus(cur.value))
const args = computed(() => prettyJSON(cur.value.arguments))
const details = computed(() => prettyJSON(cur.value.details))
const path = computed(() => pathOf(cur.value))
const command = computed(() => str(argsOf(cur.value), 'command', 'cmd'))
const change = computed(() => (kind.value === 'edit' || kind.value === 'write' ? changeOf(cur.value) : null))
const read = computed(() => (kind.value === 'read' ? readSource(cur.value.text ?? '', detailsOf(cur.value)) : null))
const script = computed(() => (kind.value === 'codemode' ? str(argsOf(cur.value), 'code', 'script') : ''))
const calls = computed(() => (kind.value === 'codemode' ? codemodeCalls(detailsOf(cur.value)) : []))
const output = computed(() => (kind.value === 'codemode' ? codemodeOutput(cur.value.text ?? '').output : (cur.value.text ?? '')))
const showArgs = ref(false)
const showDetails = ref(false)

async function copy(text: string) {
  const ok = await copyText(text)
  toast(ok ? 'success' : 'error', ok ? t('Copied', '已复制') : t('Copy failed', '复制失败'), { ms: 1500 })
}
</script>

<template>
  <ToolDetailLoad v-if="cur.toolSummary" :item="cur" :tab="tab" />
  <div v-else class="space-y-4 p-4 text-control" data-testid="tool-detail">
    <div class="flex flex-wrap items-center gap-2 text-meta">
      <span class="rounded-control bg-hover px-1.5 py-0.5 font-mono font-medium">{{ cur.toolName }}</span>
      <span class="flex items-center gap-1" :class="status === 'error' ? 'text-danger' : status === 'done' ? 'text-success' : 'text-muted'">
        <Spinner v-if="status === 'running'" />
        <Icon v-else :name="status === 'error' ? 'alert' : status === 'done' ? 'check' : 'stop'" :size="12" />
        {{ status === 'running' ? t('Running', '运行中') : status === 'error' ? t('Failed', '失败') : status === 'done' ? t('Done', '完成') : t('No result (interrupted)', '没有结果（已中断）') }}
      </span>
      <span v-if="path" class="min-w-0 truncate font-mono text-muted" :title="path">{{ path }}</span>
    </div>

    <!-- bash -->
    <section v-if="command">
      <div class="mb-1.5 flex items-center justify-between">
        <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Command', '命令') }}</h3>
        <Button size="sm" variant="ghost" icon="copy" @click="copy(command)">{{ t('Copy', '复制') }}</Button>
      </div>
      <pre class="overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-3 font-mono text-meta">{{ command }}</pre>
    </section>

    <!-- edit / write -->
    <section v-if="change && !cur.error">
      <h3 class="mb-1.5 text-caption font-semibold uppercase tracking-wider text-dim">
        {{ t('Change', '修改') }}
        <span v-if="!change.recorded && kind === 'edit'" class="ml-1 font-normal normal-case tracking-normal">· {{ t('preview, not a recorded diff', '预览，不是记录的差异') }}</span>
      </h3>
      <div class="overflow-hidden rounded-control bg-code">
        <DiffView v-if="change.recorded || kind === 'edit'" :rows="change.rows" />
        <CodeView v-else :code="str(argsOf(cur), 'content')" :lang="languageForPath(path)" />
      </div>
    </section>

    <!-- read -->
    <section v-if="read && cur.hasResult && !cur.error">
      <div class="mb-1.5 flex items-center justify-between">
        <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Content', '内容') }}</h3>
        <Button size="sm" variant="ghost" icon="copy" @click="copy(read.source)">{{ t('Copy', '复制') }}</Button>
      </div>
      <div class="overflow-hidden rounded-control bg-code">
        <CodeView :code="read.source" :lang="languageForPath(path)" :start="Math.max(1, num(argsOf(cur), 'offset') ?? 1)" />
      </div>
      <p v-if="read.note" class="mt-1.5 font-mono text-caption text-dim">{{ read.note }}</p>
    </section>

    <!-- codemode -->
    <section v-if="script">
      <div class="mb-1.5 flex items-center justify-between">
        <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Script', '脚本') }}</h3>
        <Button size="sm" variant="ghost" icon="copy" @click="copy(script)">{{ t('Copy', '复制') }}</Button>
      </div>
      <div class="overflow-hidden rounded-control bg-code"><CodeView :code="script" lang="javascript" /></div>
    </section>
    <section v-if="calls.length">
      <h3 class="mb-1.5 text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Calls', '调用') }}</h3>
      <div class="rounded-control bg-code"><CallList :calls="calls" /></div>
    </section>
    <!-- worker() calls of the script, formatted by the worker feature (region
         'tool.codemode.detail', props { item, tab, session, readonly }). -->
    <Region v-if="kind === 'codemode'" id="tool.codemode.detail" :item="cur" :tab="tab" :session="session" :readonly="readonly" />

    <!-- output (all tools except a successful read, whose text is above) -->
    <section v-if="!(read && cur.hasResult && !cur.error)">
      <div class="mb-1.5 flex items-center justify-between">
        <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Output', '输出') }}</h3>
        <Button v-if="output" size="sm" variant="ghost" icon="copy" @click="copy(output)">{{ t('Copy', '复制') }}</Button>
      </div>
      <pre
        class="mg-log overflow-auto rounded-control bg-code p-3"
        :class="cur.error && 'text-danger'"
        data-testid="tool-detail-output"
      >{{ output || (cur.hasResult ? t('(no output)', '（无输出）') : cur.running ? t('Running…', '运行中…') : t('(no result)', '（没有结果）')) }}</pre>
    </section>

    <section v-if="args && args !== '{}' && args !== 'null'">
      <div class="mb-1.5 flex items-center justify-between">
        <button class="flex items-center gap-1 text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted" @click="showArgs = !showArgs">
          <Icon :name="showArgs ? 'chevron-down' : 'chevron-right'" :size="12" />{{ t('Arguments', '参数') }}
        </button>
        <Button size="sm" variant="ghost" icon="copy" @click="copy(args)">{{ t('Copy', '复制') }}</Button>
      </div>
      <pre v-if="showArgs" class="overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-3 font-mono text-meta">{{ args }}</pre>
    </section>
    <section v-if="details && details !== '{}' && details !== 'null'">
      <button class="mb-1.5 flex items-center gap-1 text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted" @click="showDetails = !showDetails">
        <Icon :name="showDetails ? 'chevron-down' : 'chevron-right'" :size="12" />{{ t('Details', '详情') }}
      </button>
      <pre v-if="showDetails" class="overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-3 font-mono text-meta text-muted">{{ details }}</pre>
    </section>
  </div>
</template>
