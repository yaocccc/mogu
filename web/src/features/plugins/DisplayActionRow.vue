<script setup lang="ts">
import { computed, onBeforeUnmount } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import type { DisplayAction, DisplayRow } from '@/protocol/types'
import { IconButton } from '@/ui'
import SidebarRowAction from '../sidebar/SidebarRowAction.vue'
import { useHoldMenu } from '../sidebar/holdMenu'
import type { DisplayControls } from './cards'
import { displayText } from './display'
import DisplayMarker from './DisplayMarker.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<{ row: DisplayRow; controls?: DisplayControls }>()
const holdMenu = useHoldMenu()
const text = computed(() => displayText(props.row.spans))
const marked = computed(() => !!displayText(props.row.marker).trim())
const label = (a?: DisplayAction) => [oneLine(a?.label), oneLine(text.value), oneLine(props.row.markerLabel)].filter(Boolean).join(' · ')
const checkbox = computed(() => props.row.checked !== undefined)
const busy = computed(() => [props.row.action, ...(props.row.actions ?? [])].some(a => a && props.controls?.pending.has(a.id)))
const disabled = computed(() => !props.controls || props.controls.disabled || busy.value)
const sidebar = computed(() => props.controls?.sidebar && checkbox.value)
const menu = computed(() => sidebar.value && !!props.row.actions?.length &&
  (narrow.value || props.row.actions.length > 1 || props.row.actions[0].icon !== 'delete'))

let disposed = false
onBeforeUnmount(() => { disposed = true })
function activate(a: DisplayAction, event: MouseEvent) {
  if (!disposed && !disabled.value) props.controls?.activate(a, event)
}
</script>

<template>
  <div
    v-bind="menu && narrow ? holdMenu : {}" class="min-w-0 rounded-control"
    :class="[sidebar ? 'group relative' : 'group/row flex flex-wrap items-center gap-1',
      checkbox && controls && !controls.sidebar && row.actions?.some(a => a.icon === 'delete') && 'md:pr-1 max-md:-mr-3.5',
      checkbox && !disabled && 'hover:bg-hover']"
  >
    <component
      :is="!checkbox ? 'div' : 'button'"
      :type="!checkbox ? undefined : 'button'"
      :role="!checkbox ? undefined : 'checkbox'" :aria-checked="row.checked"
      :aria-label="!checkbox ? undefined : label(row.action)" :title="oneLine(text)"
      :aria-busy="busy" :disabled="!checkbox ? undefined : !row.action || disabled"
      :data-testid="!checkbox ? undefined : 'plugin-check'"
      class="touch-manipulation rounded-control text-left focus-visible:outline-2 focus-visible:outline-accent"
      :class="[sidebar ? 'mg-sidebar-entry gap-2' : 'flex min-h-7 min-w-0 flex-1 items-center gap-2 py-0.5 text-ui leading-5 max-md:min-h-11 max-md:text-sm',
        row.action && 'disabled:opacity-50']"
      @click.stop="checkbox && row.action && activate(row.action, $event)"
    >
      <span
        v-if="checkbox" aria-hidden="true" class="mx-px size-3.5 shrink-0 rounded-[3px] border border-current p-0.5"
        :class="row.checked ? 'text-task-check' : 'text-dim'"
      >
        <span v-if="row.checked" class="block size-full rounded-[1px] bg-current" />
      </span>
      <DisplayMarker v-if="marked" class="max-w-[20%] overflow-hidden" :row="row" />
      <span class="min-w-0 flex-1 [overflow-wrap:anywhere]" :class="[sidebar && 'truncate', row.checked ? 'text-dim line-through' : 'text-fg']" dir="auto">
        <PluginSpans :text="text" :spans="row.spans" :completed="row.checked" />
        <span v-if="row.hint?.length" class="ml-2 text-muted"><PluginSpans :text="displayText(row.hint)" :spans="row.hint" /></span>
      </span>
      <span v-if="row.meta?.length" data-display-meta class="min-w-0 truncate text-caption text-dim"><PluginSpans :text="displayText(row.meta)" :spans="row.meta" /></span>
      <span v-if="row.timer && row.meta?.length && (marked || row.hint?.length)" aria-hidden="true" class="-mx-1 shrink-0 text-caption text-dim">·</span>
      <DisplayTimer v-if="row.timer" :timer="row.timer" />
    </component>
    <button
      v-if="controls && !checkbox && row.action"
      type="button" data-testid="plugin-action"
      class="min-h-7 max-w-[45%] shrink-0 touch-manipulation rounded-control border border-line bg-surface px-2.5 py-1 text-xs font-medium text-accent hover:bg-hover disabled:opacity-50 max-md:min-h-11 max-md:text-sm"
      :aria-label="label(row.action)" :aria-busy="busy" :disabled="disabled" @click.stop="activate(row.action, $event)"
    >{{ oneLine(row.action.label) }}</button>
    <SidebarRowAction
      v-if="menu"
      :menu="{
        testid: 'plugin-task-more', label: t('Actions', '操作') + ' · ' + oneLine(text),
        entries: row.actions!.map((a, i) => ({
          id: 'secondary-' + i, label: oneLine(a.label), icon: a.icon === 'delete' ? 'trash' : 'dots',
          disabled: disabled ? t('Unavailable', '不可用') : undefined,
          run: event => activate(a, event),
        })),
      }"
    />
    <template v-else-if="controls">
      <template v-for="a in row.actions" :key="a.id">
        <SidebarRowAction
          v-if="sidebar && a.icon === 'delete'" data-testid="plugin-delete" :title="oneLine(a.label)"
          :aria-label="label(a)" :disabled="disabled" @click.stop="activate(a, $event)"
        />
        <IconButton
          v-else-if="a.icon === 'delete'" type="button" icon="x" :size="16" :stroke="2"
          data-testid="plugin-delete" :title="oneLine(a.label)" :aria-label="label(a)"
          class="pointer-events-none flex size-7 shrink-0 touch-manipulation items-center justify-center rounded-control text-muted opacity-0 group-hover/row:pointer-events-auto group-hover/row:opacity-100 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 max-md:size-11 max-md:pointer-events-auto max-md:opacity-100 enabled:hover:text-fg focus-visible:outline-2 focus-visible:outline-accent"
          :disabled="disabled" @click.stop="activate(a, $event)"
        />
        <button v-else type="button" class="min-h-7 rounded-control px-1 text-xs text-accent hover:bg-hover max-md:min-h-11"
          :aria-label="label(a)" :disabled="disabled" @click.stop="activate(a, $event)">{{ oneLine(a.label) }}</button>
      </template>
    </template>
  </div>
</template>
