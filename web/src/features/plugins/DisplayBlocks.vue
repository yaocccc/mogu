<script setup lang="ts">
import { computed } from 'vue'
import { logText, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { DisplayBlock, DisplayRow } from '@/protocol/types'
import { displayText, inlineMarkdown } from './display'
import DisplayMarker from './DisplayMarker.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'
import Icon from '@/ui/Icon.vue'
import ActivityRow, { provideActivityFolds } from './ActivityRow.vue'

// Without an opener, disclosures still work but there is no navigation.
// Compact (card) lists keep an openable row without visible blocks on one
// line: truncate the hint before the title, keep stats and opener at the end.
// Nested blocks and recording pages pass their own path within the parent scope.
const props = defineProps<{
  blocks?: DisplayBlock[]; openRow?: (row: DisplayRow) => void; compact?: boolean; log?: boolean; path?: string
}>()
if (props.path === undefined) provideActivityFolds()
const content = (text: string) => props.log ? logText(text) : text

const opens = (row: DisplayRow) => !!props.openRow && row.open?.kind === 'subsession'
const oneRow = (row: DisplayRow) => props.compact && opens(row) && !row.blocks?.length
// A list of one-line rows only: no dividers, the buttons carry the hover.
const lineLists = computed(() => props.blocks?.map(b => !!b.rows?.length && b.rows.every(oneRow)) ?? [])

// Optional marker (an icon left of the title, its label read out instead of
// shown) and hint (faint text a gap after the title). Without them a row
// renders as before; with them a dot separates the meta from the timer.
const hint = (row: DisplayRow) => displayText(row.hint).trim() ? displayText(row.hint) : ''
const marked = (row: DisplayRow) => !!displayText(row.marker).trim()
const splitTimer = (row: DisplayRow) => (marked(row) || !!hint(row)) && !!row.meta?.length && !!row.timer

const rowKey = (row: DisplayRow, j: number) => row.open ? 'task:' + row.open.task : j
const rowPath = (i: number, row: DisplayRow, j: number) => (props.path ?? '') + i + '.' + rowKey(row, j)

// Keep a native button for keyboard activation. Delegate the rest of the
// row too, but leave disclosure controls and nested actions to themselves.
function openTask(event: MouseEvent, row: DisplayRow) {
  if (!props.openRow || row.open?.kind !== 'subsession') return
  const control = (event.target as Element).closest('button, summary, a, input, select, textarea')
  if (control && control !== (event.currentTarget as Element).firstElementChild) return
  event.stopPropagation()
  props.openRow(row)
}
</script>

<template>
  <div class="min-w-0 space-y-2 [overflow-wrap:anywhere]">
    <template v-for="(b, i) in blocks" :key="i">
      <details v-if="b.kind === 'section'" :open="!b.collapsed">
        <summary class="cursor-pointer font-medium hover:text-accent">{{ plainLines(b.label) }}</summary>
        <DisplayBlocks
          class="mt-1 border-l border-line pl-3" :blocks="b.blocks" :open-row="openRow" :compact="compact" :log="log"
          :path="(path ?? '') + i + '/'"
        />
      </details>
      <ul v-else-if="b.kind === 'list'" :class="lineLists[i] ? '-mx-1.5 space-y-0.5' : 'divide-y divide-line'">
        <li v-for="(row, j) in b.rows" :key="rowKey(row, j)" :class="!lineLists[i] && row.collapsed !== true && [
          oneRow(row) ? 'py-0.5' : 'py-1', opens(row) && 'cursor-pointer rounded-control hover:bg-hover']"
          @click="openTask($event, row)">
          <ActivityRow v-if="row.collapsed === true" :fold-key="rowPath(i, row, j)" :expandable="!!row.blocks?.length" :preview="hint(row)" @click.stop>
            <template #marker><DisplayMarker v-if="marked(row)" class="max-w-[20%] overflow-hidden" :row="row" /></template>
            <PluginSpans :text="content(displayText(row.spans))" :spans="row.spans" />
            <template #preview><PluginSpans :text="hint(row)" :spans="row.hint" /></template>
            <template #meta>
              <span v-if="row.meta?.length" data-display-meta class="min-w-0 truncate text-caption text-dim" :title="displayText(row.meta)">
                <PluginSpans :text="content(displayText(row.meta))" :spans="row.meta" />
              </span>
              <span v-if="splitTimer(row)" aria-hidden="true" class="-mx-1 shrink-0 text-caption text-dim">·</span>
              <DisplayTimer v-if="row.timer" :timer="row.timer" />
            </template>
            <template #action>
              <button v-if="opens(row)" type="button" :data-subsession-task="row.open!.task" class="shrink-0 p-1 text-accent"
                :aria-label="t('Open sub-session', '打开子会话') + ': ' + displayText(row.spans)" @click="openRow!(row)">
                <Icon name="external" :size="12" />
              </button>
            </template>
            <template #body>
              <DisplayBlocks :blocks="row.blocks" :open-row="openRow" :compact="compact" :log="log" :path="rowPath(i, row, j) + '/'" />
            </template>
          </ActivityRow>
          <!-- A one-line row and a wrapping row share their parts; only the title, hint and meta layout differ. -->
          <component v-else
            :is="opens(row) ? 'button' : 'div'" :type="opens(row) ? 'button' : undefined"
            :data-subsession-task="opens(row) ? row.open!.task : undefined" :data-display-row="oneRow(row) ? 'line' : undefined"
            class="flex w-full min-w-0 gap-x-2 text-left"
            :class="oneRow(row) ? ['@container items-center', lineLists[i] && 'min-h-7 rounded-control px-1.5 hover:bg-hover focus-visible:-outline-offset-2']
              : 'flex-wrap items-baseline'"
          >
            <DisplayMarker v-if="marked(row)" :row="row" />
            <!-- On one line title and hint share the free space; the hint gives way first. -->
            <!-- The outer flex already contributes gap-x-2 before the stats. -->
            <span v-if="oneRow(row)" class="flex min-w-[40%] flex-1 items-baseline gap-x-[1ch] overflow-hidden whitespace-nowrap"
              :class="hint(row) && !!row.meta?.length && '@md:mr-[calc(3ch-0.5rem)]'">
              <span data-display-title class="min-w-0 truncate" :title="displayText(row.spans)"><PluginSpans :text="displayText(row.spans)" :spans="row.spans" /></span>
              <span v-if="hint(row)" data-display-hint class="min-w-0 shrink-[1000] truncate text-muted @max-md:hidden" :title="hint(row)"><PluginSpans :text="hint(row)" :spans="row.hint" /></span>
            </span>
            <span v-else class="min-w-0 flex-1 whitespace-pre-wrap"><PluginSpans :text="content(displayText(row.spans))" :spans="row.spans" /><span v-if="hint(row)" data-display-hint class="ml-2 text-muted"><PluginSpans :text="hint(row)" :spans="row.hint" /></span></span>
            <span
              v-if="row.meta?.length" data-display-meta class="text-caption text-dim" :class="oneRow(row) ? 'min-w-0 truncate' : 'whitespace-pre-wrap'"
              :title="displayText(row.meta)"
            ><PluginSpans :text="content(displayText(row.meta))" :spans="row.meta" /></span>
            <span v-if="splitTimer(row)" aria-hidden="true" class="-mx-1 shrink-0 text-caption text-dim">·</span>
            <DisplayTimer v-if="row.timer" :timer="row.timer" />
            <Icon v-if="opens(row)" name="external" :size="12" class="shrink-0 text-accent" :class="oneRow(row) && 'mr-0.5'" :title="t('Open sub-session', '打开子会话')" />
            <span v-if="oneRow(row)" class="sr-only">{{ t('Open sub-session', '打开子会话') }}</span>
          </component>
          <DisplayBlocks
            v-if="row.collapsed !== true && row.blocks?.length" class="mt-1 pl-3" :blocks="row.blocks" :open-row="openRow" :compact="compact" :log="log"
            :path="rowPath(i, row, j) + '/'"
          />
        </li>
      </ul>
      <pre v-else-if="b.kind === 'code' || b.kind === 'output'" class="whitespace-pre-wrap rounded-control bg-code p-2 font-mono text-meta" :class="!log && 'overflow-auto'">{{ log ? logText(b.text) : plainLines(b.text) }}</pre>
      <p v-else-if="b.kind === 'markdown'" class="whitespace-pre-wrap"><PluginSpans v-bind="inlineMarkdown(content(b.text ?? ''))" /></p>
      <component
        :is="b.kind === 'heading' ? 'h3' : 'p'"
        v-else-if="['line', 'field', 'heading', 'text'].includes(b.kind)"
        class="whitespace-pre-wrap" :class="b.kind === 'heading' && 'font-semibold'"
      >
        <span v-if="b.kind === 'field'" class="mr-2 text-muted">{{ plainLines(b.label) }}</span>
        <PluginSpans :text="content(displayText(b.spans, b.text))" :spans="b.spans" />
      </component>
      <p v-if="b.omitted && b.omitted > 0" class="text-caption text-muted">{{ t(b.omitted + ' omitted', '省略 ' + b.omitted + ' 项') }}</p>
    </template>
  </div>
</template>
