<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ToolCardProps } from '@/ext'
import { deferredCard } from '@/lib/toolStatus'
import { currentTool } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { t } from '@/lib/i18n'
import { logText, plainLines, prettyJSON } from '@/lib/format'
import FileChanges from './FileChanges.vue'
import { copy } from '@/stores/ui'
import { Button, Icon, Spinner } from '@/ui'
import { argsOf, codemodeCalls, codemodeOutput, detailsOf, num, pathOf, readSource, str, toolKind, toolStatus, statusTitle } from './util'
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
function hasPayload(v: unknown, genericDetail: boolean): boolean {
  if (v == null) return false
  if (typeof v === 'string') {
    if (!v) return false
    if (!genericDetail) return v !== '{}' && v !== 'null'
    const text = plainLines(v)
    if (!text || text === 'null') return false
    const trimmed = text.trim()
    if (trimmed.startsWith('{') && trimmed.endsWith('}') && trimmed.slice(1, -1).trim() === '') return false
    return true
  }
  if (typeof v === 'number') return Number.isFinite(v)
  if (typeof v === 'boolean' || Array.isArray(v)) return true
  if (typeof v === 'object') {
    if (typeof (v as { toJSON?: unknown }).toJSON === 'function') return true
    for (const k in v) {
      if (Object.prototype.hasOwnProperty.call(v, k)) {
        const val = (v as Record<string, unknown>)[k]
        if (val !== undefined && typeof val !== 'function' && typeof val !== 'symbol') return true
      }
    }
    return false
  }
  return true
}

const props = defineProps<ToolCardProps>()
const cur = computed(() => currentTool(props.tab, props.item))
const kind = computed(() => toolKind(cur.value.toolName))
const status = computed(() => toolStatus(cur.value))
const showArgs = ref(false)
const showDetails = ref(false)
const format = computed(() => cur.value.display?.genericDetail ? logText : prettyJSON)
const hasArgs = computed(() => hasPayload(cur.value.arguments, !!cur.value.display?.genericDetail))
const hasDetails = computed(() => hasPayload(cur.value.details, !!cur.value.display?.genericDetail))
const args = computed(() => showArgs.value ? format.value(cur.value.arguments) : '')
const details = computed(() => showDetails.value ? format.value(cur.value.details) : '')
const path = computed(() => pathOf(cur.value))
const command = computed(() => str(argsOf(cur.value), 'command', 'cmd'))
const writeContent = computed(() => kind.value === 'write' ? str(argsOf(cur.value), 'content') : '')
const change = computed(() => {
  if (kind.value === 'edit') return changeOf(cur.value)
  if (kind.value === 'write' && str(detailsOf(cur.value), 'diff', 'patch')) return changeOf(cur.value)
  return null
})
const read = computed(() => (kind.value === 'read' && cur.value.hasResult && !cur.value.error ? readSource(cur.value.text ?? '', detailsOf(cur.value)) : null))
const script = computed(() => (kind.value === 'codemode' ? str(argsOf(cur.value), 'code', 'script') : ''))
const calls = computed(() => (kind.value === 'codemode' ? codemodeCalls(detailsOf(cur.value)) : []))
const patch = computed(() => cur.value.toolName === 'fileChange')
const output = computed(() => {
  if (patch.value) return detailsOf(cur.value).summary === true ? '' : plainLines(cur.value.text)
  const text = kind.value === 'codemode' ? codemodeOutput(cur.value.text ?? '').output : (cur.value.text ?? '')
  return cur.value.display?.genericDetail ? logText(text) : plainLines(text)
})
</script>

<template>
  <ToolDetailLoad v-if="cur.toolSummary || deferredCard(cur)" :item="cur" :tab="tab" />
  <div v-else class="space-y-4 p-4 text-control" data-testid="tool-detail">
    <div class="flex flex-wrap items-center gap-2 text-meta">
      <span class="rounded-control bg-hover px-1.5 py-0.5 font-mono font-medium">{{ cur.toolName }}</span>
      <span class="flex items-center gap-1" :class="status === 'error' ? 'text-danger' : status === 'done' ? 'text-success' : 'text-muted'">
        <Spinner v-if="status === 'running'" />
        <Icon v-else :name="status === 'error' ? 'alert' : status === 'done' ? 'check' : 'stop'" :size="12" />
        {{ statusTitle(status) }}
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

    <FileChanges v-if="patch" :item="cur" class="overflow-hidden rounded-control" />
    <!-- edit / write -->
    <section v-if="(change || writeContent) && !cur.error">
      <h3 class="mb-1.5 text-caption font-semibold uppercase tracking-wider text-dim">
        {{ t('Change', '修改') }}
        <span v-if="change && !change.recorded && kind === 'edit'" class="ml-1 font-normal normal-case tracking-normal">· {{ t('preview, not a recorded diff', '预览，不是记录的差异') }}</span>
      </h3>
      <div class="overflow-hidden rounded-control bg-code">
        <DiffView v-if="change && (change.recorded || kind === 'edit')" :rows="change.rows" />
        <CodeView v-else :code="writeContent" :lang="languageForPath(path)" />
      </div>
    </section>

    <!-- read -->
    <section v-if="read">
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
    <!-- output (all tools except a successful read, whose text is above) -->
    <section v-if="!read && (!patch || output)">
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

    <section v-if="hasArgs">
      <div class="mb-1.5 flex items-center justify-between">
        <button class="flex items-center gap-1 text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted" @click="showArgs = !showArgs">
          <Icon :name="showArgs ? 'chevron-down' : 'chevron-right'" :size="12" />{{ t('Arguments', '参数') }}
        </button>
        <Button size="sm" variant="ghost" icon="copy" @click="copy(args || format(cur.arguments))">{{ t('Copy', '复制') }}</Button>
      </div>
      <pre v-if="showArgs" class="overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-3 font-mono text-meta">{{ args }}</pre>
    </section>
    <section v-if="hasDetails">
      <button class="mb-1.5 flex items-center gap-1 text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted" @click="showDetails = !showDetails">
        <Icon :name="showDetails ? 'chevron-down' : 'chevron-right'" :size="12" />{{ t('Details', '详情') }}
      </button>
      <pre v-if="showDetails" class="overflow-auto whitespace-pre-wrap break-words rounded-control bg-code p-3 font-mono text-meta text-muted">{{ details }}</pre>
    </section>
  </div>
</template>
