<script lang="ts">
import { cardFold, foldChoices } from '@/ui/folds'

const useCardFold = cardFold(foldChoices(2000))
</script>

<script setup lang="ts">
import { computed, inject } from 'vue'
import type { ToolCardProps } from '@/ext'
import { inspectTool } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { toolPreview } from '@/lib/format'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import ToolDetailView from '@/ui/ToolDetailView.vue'
import ToolFrame, { toolRowKey } from '@/ui/ToolFrame.vue'
import { toolStatus, statusTitle } from './util'

/**
 * The frame every built-in tool card shares. Folded (the default) it is a
 * single line: fold, icon, name, summary, meta, status and "View ↗"; a
 * failure stays visible in the line (red border, icon and label). Unfolded it
 * adds the card's short preview (the default slot); the full content is
 * only on the details page. edit and write open by themselves while they run
 * (see the tool group). Tool text is always interpolated as plain text.
 *
 * The header line is the one every tool header follows (tool groups and
 * display cards draw the same): a faint wash that deepens on
 * hover, 32px high (h-row), and the whole line folds: the toggle's ::after
 * covers it, and "View" sits above that. Slots, left to right: chevron 12,
 * icon 14, name (mono, text-ui, medium), summary (mono, text-meta, muted,
 * cut with an ellipsis), then meta (mono, text-caption, dim, tabular), the
 * failure label, the status icon (w-4) and View.
 */
const props = withDefaults(
  defineProps<
    ToolCardProps & {
      icon?: string
      /** Plain text after the name (command, path, query…). */
      summary?: string
      /** Small plain text before the status (line counts, +/-…). */
      meta?: string
      duration?: string
      /** The summary is a path: cut its start, so the file name stays. */
      path?: boolean
    }
  >(),
  { icon: 'tool', summary: '', meta: '', path: false },
)

const status = computed(() => toolStatus(props.item))
const fold = useCardFold(props)
const row = inject(toolRowKey, null)
// Folded, a transcript row keeps its original lazy preview even after the
// full tool has replaced the item (opened, inspected or remounted).
const folded = computed(() => fold.open.value ? undefined : row?.foldedPreview)
const label = computed(() => folded.value || (props.item.toolSummary ? toolPreview(props.item) : props.summary))

function view() {
  inspectTool(props, label.value, ToolDetailView)
}
</script>

<template>
  <ToolFrame
    :name="item.toolName" :fallback-name="t('tool', '工具')" :icon="icon" :status="status" :status-title="statusTitle(status)"
    :open="fold.open.value" :title="label || undefined" :meta="item.toolSummary ? undefined : meta" :duration="duration"
    @toggle="fold.toggle" @view="view"
  >
    <template #summary>
      <span v-if="label && path && !item.toolSummary && !folded" class="min-w-0 flex-1 truncate text-left font-mono text-meta text-muted [direction:rtl]" data-testid="tool-summary"><bdi>{{ summary }}</bdi></span>
      <span v-else-if="label" class="min-w-0 flex-1 truncate font-mono text-meta text-muted" data-testid="tool-summary">{{ label }}</span>
      <span v-else class="flex-1" />
    </template>
    <template v-if="fold.open.value">
      <ToolDetailLoad v-if="item.toolSummary" :item="item" :tab="tab" :automatic="fold.automatic.value" />
      <slot v-else />
    </template>
  </ToolFrame>
</template>
