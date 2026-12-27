<script setup lang="ts">
import { computed, onBeforeUnmount, type ButtonHTMLAttributes } from 'vue'
import { logText, oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { DisplayAction, DisplayBlock, DisplayRow } from '@/protocol/types'
import { displayCell, displayText, inlineMarkdown, readOnlyChecklist } from './display'
import type { DisplayControls } from './cards'
import type { ToolLinks } from './toolView'
import DisplayActionRow from './DisplayActionRow.vue'
import DisplayMeter from './DisplayMeter.vue'
import DisplayTabs from './DisplayTabs.vue'
import DisplayMarker from './DisplayMarker.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'
import Icon from '@/ui/Icon.vue'
import ActivityRow, { provideActivityFolds } from './ActivityRow.vue'

// Without an opener, disclosures still work but there is no navigation.
// Compact (card) lists keep an openable row without visible blocks on one
// line: truncate the hint before the title, keep stats and opener at the end.
// Nested blocks pass their own path within the parent scope.
const props = defineProps<{
  controls?: DisplayControls
  /** Only the summary's root lists, not nested blocks. */
  summary?: boolean
  /** A one-shot view can preview a selected row instead of inlining its body. */
  browse?: (row: DisplayRow) => ButtonHTMLAttributes
  blocks?: DisplayBlock[]; links?: ToolLinks; compact?: boolean; log?: boolean; path?: string
}>()
if (props.path === undefined) provideActivityFolds()
const content = (text: string) => props.log ? logText(text) : text

const opens = (node: DisplayRow | DisplayBlock) => !!(node.key && node.action && props.links?.targets.get(node.key) === node.action.id)
const oneRow = (row: DisplayRow) => props.compact && opens(row) && !row.blocks?.length
// A list of one-line rows only: no dividers, the buttons carry the hover.
const lineLists = computed(() => props.blocks?.map(b => b.kind === 'list' && !!b.rows?.length && b.rows.every(oneRow)) ?? [])

// Optional marker (an icon left of the title, its label read out instead of
// shown) and hint (faint text a gap after the title). Without them a row
// renders as before; with them a dot separates the meta from the timer.
const hint = (row: DisplayRow) => displayText(row.hint).trim() ? displayText(row.hint) : ''
const marked = (row: DisplayRow) => !!displayText(row.marker).trim()
const splitTimer = (row: DisplayRow) => (marked(row) || !!hint(row)) && !!row.meta?.length && !!row.timer

const summaryRow = (row: DisplayRow) => props.summary && marked(row) && displayText(row.spans).trim() &&
  (row.meta?.length || row.timer) && !hint(row) && !row.blocks?.length && !row.action && !row.actions?.length

// Native <details> keeps its open state on DOM reuse. Only keyed sections
// should inherit it when a card publishes a new block array.
const cardKeys = computed(() => props.blocks?.map((b, i) => b.key ?? (b.kind === 'section' ? Symbol() : i)) ?? [])
const rowKey = (row: DisplayRow, j: number) => row.key ?? j
const blockPath = (b: DisplayBlock, i: number) => (props.path ?? '') + JSON.stringify(b.key ?? i)
const rowPath = (b: DisplayBlock, i: number, row: DisplayRow, j: number) =>
  blockPath(b, i) + '.' + JSON.stringify(rowKey(row, j))
// A pinned message's fixed projection belongs to that log entry. In a
// changing activity list only a declared row key survives a new snapshot.
const foldKey = (b: DisplayBlock, i: number, row: DisplayRow, j: number) =>
  row.key || props.path?.startsWith('message:') ? rowPath(b, i, row, j) : row
const actionRow = (row: DisplayRow) => row.checked !== undefined || !!(props.controls && (row.action || row.actions?.length))
const actionKey = (row: DisplayRow) => JSON.stringify([row.action?.id, row.actions?.map(a => a.id)])
// A view's browse index excludes checkboxes; their bodies stay inline.
const inlineBody = (row: DisplayRow) => !props.browse || row.checked !== undefined
const readOnlyLists = computed(() => !props.controls && !props.browse ? props.blocks?.map(readOnlyChecklist) : undefined)
const checklist = (b: DisplayBlock) => b.rows?.some(row => row.checked !== undefined)

// Folding unmounts the body without changing the published card snapshot.
let disposed = false
onBeforeUnmount(() => { disposed = true })
function leafClick(controls: DisplayControls, action: DisplayAction) {
  return (event: MouseEvent) => {
    event.stopPropagation()
    if (!disposed) controls.activate(action, event)
  }
}

// Keep a native button for keyboard activation. Delegate the rest of the
// row too, but leave disclosure controls and nested actions to themselves.
function openTask(event: MouseEvent, row: DisplayRow) {
  if (!opens(row)) return
  const trigger = (event.currentTarget as HTMLElement).firstElementChild
  if (!(trigger instanceof HTMLButtonElement)) return
  const control = (event.target as Element).closest('button, summary, a, input, select, textarea')
  if (control && control !== trigger) return
  event.stopPropagation()
  props.links!.open(row, trigger)
}
</script>

<template>
  <div class="min-w-0 space-y-2 [overflow-wrap:anywhere]">
    <template v-for="(b, i) in blocks" :key="controls ? cardKeys[i] : b.key ?? i">
      <details v-if="b.kind === 'section'" :open="!b.collapsed">
        <summary class="cursor-pointer font-medium hover:text-accent">{{ plainLines(b.label) }}</summary>
        <DisplayBlocks
          class="mt-1 border-l border-line pl-3" :blocks="b.blocks" :links="links" :compact="compact" :log="log"
          :controls="controls" :browse="browse" :path="blockPath(b, i) + '/'"
        />
      </details>
      <DisplayTabs v-else-if="b.kind === 'tabs' && b.tabs?.length" :tabs="b.tabs" :label="oneLine(b.label)" v-slot="{ tab }">
        <DisplayBlocks :blocks="tab.blocks" :links="links" :compact="compact" :log="log" :controls="controls"
          :path="blockPath(b, i) + ':' + JSON.stringify(tab.key) + '/'" />
      </DisplayTabs>
      <div v-else-if="b.kind === 'table' && b.table?.length" class="max-w-full overflow-x-auto">
        <table class="w-full text-left text-meta tabular-nums">
          <caption v-if="b.label" class="text-left font-medium">{{ plainLines(b.label) }}</caption>
          <thead><tr><th v-for="(cell, j) in b.table[0]" :key="j" scope="col" class="px-2 py-1 font-medium">{{ displayCell(cell) }}</th></tr></thead>
          <tbody>
            <tr v-for="(cells, j) in b.table.slice(1)" :key="j" class="border-t border-line">
              <td v-for="(cell, k) in cells" :key="k" class="whitespace-pre-wrap px-2 py-1">{{ displayCell(cell) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <ul v-else-if="b.kind === 'list' && b.rows?.length" :aria-label="oneLine(b.label) || undefined"
        :data-testid="controls && 'plugin-actions'"
        :class="readOnlyLists?.[i] || checklist(b) ? 'min-w-0 space-y-px' : lineLists[i] ? '-mx-1.5' : 'divide-y divide-line'">
        <li v-for="(row, j) in b.rows" :key="rowKey(row, j)" :class="!readOnlyLists?.[i] && !browse && !actionRow(row) && !lineLists[i] && row.collapsed !== true && [
          !oneRow(row) && 'py-1', opens(row) && 'cursor-pointer rounded-control hover:bg-hover']"
          @click="openTask($event, row)">
          <ActivityRow v-if="inlineBody(row) && row.collapsed && (!actionRow(row) || row.blocks?.length)"
            :fold-key="foldKey(b, i, row, j)" :expandable="!!row.blocks?.length" :preview="hint(row)"
            :disclosure-label="actionRow(row) ? t('Details', '详情') + ' · ' + oneLine(displayText(row.spans)) : undefined" @click.stop>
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
              <DisplayActionRow v-if="actionRow(row)" :key="actionKey(row)" class="flex-1" :row="row" :controls="controls" />
              <button v-else-if="opens(row)" type="button" :data-tool-view-key="row.key" class="shrink-0 p-1 max-md:p-3 text-accent"
                :aria-label="oneLine(row.action!.label) + ': ' + displayText(row.spans)" @click="links!.open(row, $event.currentTarget as HTMLElement)">
                <Icon name="external" :size="12" />
              </button>
            </template>
            <template #body>
              <DisplayBlocks :blocks="row.blocks" :links="links" :compact="compact" :log="log" :controls="controls" :path="rowPath(b, i, row, j) + '/'" />
            </template>
          </ActivityRow>
          <DisplayActionRow v-else-if="readOnlyLists?.[i]" :row="row" checklist />
          <DisplayActionRow v-else-if="actionRow(row)" :key="actionKey(row)" :row="row" :controls="controls" />
          <div v-else-if="summaryRow(row)" class="grid grid-cols-[fit-content(20%)_minmax(0,1fr)] items-center gap-x-2">
            <DisplayMarker class="overflow-hidden" :row="row" />
            <span data-display-title class="truncate" :title="displayText(row.spans)">
              <PluginSpans :text="displayText(row.spans)" :spans="row.spans" />
            </span>
            <div class="col-start-2 flex items-center gap-2 text-caption text-dim">
              <span v-if="row.meta?.length" data-display-meta class="min-w-0 truncate" :title="displayText(row.meta)">
                <PluginSpans :text="displayText(row.meta)" :spans="row.meta" />
              </span>
              <DisplayTimer v-if="row.timer" class="ml-auto" :timer="row.timer" />
            </div>
          </div>
          <!-- A one-line row and a wrapping row share their parts; only the title, hint and meta layout differ. -->
          <component v-else
            :is="browse || opens(row) ? 'button' : 'div'" :type="browse || opens(row) ? 'button' : undefined"
            v-bind="browse?.(row)"
            :data-tool-view-key="opens(row) ? row.key : undefined" :data-display-row="oneRow(row) ? 'line' : undefined"
            class="flex w-full min-w-0 gap-x-2 text-left"
            :class="oneRow(row) ? ['@container min-h-row items-center', lineLists[i] && 'rounded-control px-1.5 hover:bg-hover focus-visible:-outline-offset-2']
              : 'flex-wrap items-baseline data-[tool-view-key]:max-md:min-h-11'"
          >
            <DisplayMarker v-if="marked(row)" :row="row" :compact-tool="oneRow(row)" />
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
            <Icon v-if="browse && row.blocks?.length" name="chevron-right" :size="15" class="shrink-0 self-center text-dim" />
            <Icon v-if="opens(row)" name="external" :size="12" class="shrink-0 text-accent" :class="oneRow(row) && 'mr-0.5'" :title="oneLine(row.action!.label)" />
            <span v-if="oneRow(row)" class="sr-only">{{ oneLine(row.action!.label) }}</span>
          </component>
          <DisplayBlocks
            v-if="inlineBody(row) && !row.collapsed && row.blocks?.length" class="mt-1 pl-3" :blocks="row.blocks" :links="links" :compact="compact" :log="log"
            :controls="controls" :path="rowPath(b, i, row, j) + '/'"
          />
        </li>
      </ul>
      <button v-else-if="b.kind === 'button' && opens(b)" type="button" :data-tool-view-key="b.key"
        class="min-h-8 w-full rounded-control border border-line px-2 py-1 font-medium text-accent hover:bg-hover max-md:min-h-11"
        :aria-label="oneLine(b.action!.label)" @click.stop="links!.open(b, $event.currentTarget as HTMLElement)">
        {{ oneLine(b.label) || oneLine(b.action!.label) }}
      </button>
      <p v-else-if="b.kind === 'button' && !controls">{{ oneLine(b.label) || oneLine(b.action?.label) }}</p>
      <button v-else-if="controls && b.action" :key="b.action.id" type="button" :aria-label="oneLine(b.action.label)"
        class="block min-h-7 w-full min-w-0 touch-manipulation rounded-control text-left hover:bg-hover disabled:opacity-50 max-md:min-h-11"
        :class="b.kind === 'button' && 'border border-line px-2 py-1 text-center font-medium text-accent'"
        :aria-busy="controls.pending.has(b.action.id)" :disabled="controls.disabled || controls.pending.has(b.action.id)"
        :onClick="leafClick(controls, b.action)">
        <DisplayMeter v-if="b.kind === 'meter'" :block="b" />
        <template v-else>
          <span v-if="b.kind === 'field'" class="mr-2 text-muted">{{ plainLines(b.label) }}</span>
          <PluginSpans :text="displayText(b.spans, b.text) || oneLine(b.label) || oneLine(b.action.label)" :spans="b.spans" />
        </template>
      </button>
      <DisplayMeter v-else-if="b.kind === 'meter'" :block="b" />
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
