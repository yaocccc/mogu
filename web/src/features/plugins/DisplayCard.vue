<script lang="ts">
import { foldChoices, foldScope, TOOL_FOLD_KEY, type ToolFold } from '@/ui/folds'

const choices = foldChoices(2000)
</script>

<script setup lang="ts">
import { computed, inject } from 'vue'
import { statusTitle, toolStatus } from '@/lib/toolStatus'
import type { ToolCardProps } from '@/ext'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { inspectTool } from '@/stores/ui'
import ToolDetailView from '@/ui/ToolDetailView.vue'
import ToolFrame from '@/ui/ToolFrame.vue'
import { displayText, openSubsession } from './display'
import DisplayBlocks from './DisplayBlocks.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<ToolCardProps>()
const display = computed(() => props.item.display!)
// The transcript tracks live expansion and the post-run grace period.
// A standalone card has no group, so use the display's initial hint.
const group = inject<ToolFold | null>(TOOL_FOLD_KEY, null)
const key = computed(() => (group?.scope || foldScope(props)) + props.item.id)
const expanded = computed(() => choices.get(key.value, group ? group.auto(props.item.id) : !!display.value.expanded))
const title = computed(() => oneLine(displayText(display.value.title)))
const status = computed(() => toolStatus(props.item))
// The tool name already identifies a same-named plugin. Without a badge,
// its summary and timer can share one line even on a narrow card.
const inline = computed(() => display.value.plugin === props.item.toolName && !display.value.badge?.length)
</script>

<template>
  <ToolFrame
    class="@container [&>.h-row]:h-auto [&>.h-row]:min-h-row"
    :name="item.toolName" :fallback-name="t('Tool', '工具')" icon="tool" :status="status" :status-title="statusTitle(status)"
    :title="title" :open="display.blocks?.length ? expanded : undefined"
    @toggle="choices.set(key, !expanded)" @view="inspectTool(props, title, ToolDetailView)"
  >
    <template #summary>
      <span :class="inline ? 'contents' : 'flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 py-1 @md:contents'">
        <span v-if="title" class="min-w-0 truncate" :class="!inline && '@max-md:basis-full'" data-testid="tool-summary"><PluginSpans :text="displayText(display.title)" :spans="display.title" /></span>
        <span v-if="display.badge?.length" class="max-w-1/2 shrink-0 truncate text-caption @md:max-w-[30%]"><PluginSpans :text="displayText(display.badge)" :spans="display.badge" /></span>
        <template v-if="display.timer">
          <span v-if="title" aria-hidden="true" class="-mx-0.5 text-caption text-dim" :class="!inline && '@max-md:hidden'">·</span>
          <DisplayTimer :timer="display.timer" />
        </template>
        <span class="ml-auto max-w-[30%] shrink-0 truncate text-caption text-muted" :class="inline && '@max-md:sr-only'" :title="t('Plugin: ', '插件：') + oneLine(display.plugin)" data-display-source>{{ oneLine(display.plugin) }}</span>
      </span>
    </template>
    <DisplayBlocks v-if="expanded && display.blocks?.length" class="px-3 py-2 text-meta" :blocks="display.blocks" :open-row="row => openSubsession(props, row)" compact />
  </ToolFrame>
</template>
