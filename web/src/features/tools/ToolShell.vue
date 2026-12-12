<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { resolveToolCard } from '@/ext'
import { openInspector, pushInspector } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { toolPreview, truncate } from '@/lib/format'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import ToolFrame from '@/ui/ToolFrame.vue'
import { useCardFold } from './state'
import { toolStatus } from './util'
import GenericToolDetail from './GenericToolDetail.vue'

/**
 * The frame every built-in tool card shares. Folded (the default) it is a
 * single line: fold, icon, name, summary, meta, status and "View ↗"; a
 * failure stays visible in the line (red border, icon and label). Unfolded it
 * adds the card's short preview (the default slot); the full content is
 * only on the details page. edit and write open by themselves while they run
 * (see the tool group). Tool text is always interpolated as plain text.
 *
 * The header line is the one every tool header follows (tool groups, Worker
 * batches and the one-line cards draw the same): a faint wash that deepens on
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
      /** The summary is a path: cut its start, so the file name stays. */
      path?: boolean
    }
  >(),
  { icon: 'tool', summary: '', meta: '', path: false },
)

const status = computed(() => toolStatus(props.item))
const fold = useCardFold(props)
const label = computed(() => props.item.toolSummary ? toolPreview(props.item) : props.summary)

// From a read-only recording without a tab (a Worker task page) the details
// open on top of it, so Back returns to the recording; from a session they
// replace the pane's pages.
function view() {
  const spec = resolveToolCard(props.item)
  const name = props.item.toolName || t('Tool', '工具')
  const show = props.readonly && !props.tab ? pushInspector : openInspector
  show({
    key: 'tool:' + props.item.id,
    title: label.value ? name + ' · ' + truncate(label.value, 60) : name,
    component: spec?.detail ?? GenericToolDetail,
    props: { item: props.item, tab: props.tab, session: props.session, readonly: props.readonly },
  })
}

const statusTitle = computed(() => ({
  running: t('Running', '运行中'),
  error: t('Failed', '失败'),
  done: t('Done', '完成'),
  interrupted: t('No result (interrupted)', '没有结果（已中断）'),
})[status.value])
</script>

<template>
  <ToolFrame
    :name="item.toolName" :fallback-name="t('tool', '工具')" :icon="icon" :status="status" :status-title="statusTitle"
    :open="fold.open.value" :title="label || undefined" :meta="item.toolSummary ? undefined : meta"
    @toggle="fold.toggle" @view="view"
  >
    <template #summary>
      <span v-if="label && path && !item.toolSummary" class="min-w-0 flex-1 truncate text-left font-mono text-meta text-muted [direction:rtl]" data-testid="tool-summary"><bdi>{{ summary }}</bdi></span>
      <span v-else-if="label" class="min-w-0 flex-1 truncate font-mono text-meta text-muted" data-testid="tool-summary">{{ label }}</span>
      <span v-else class="flex-1" />
    </template>
    <div v-if="fold.open.value" class="border-t border-line bg-code" data-testid="tool-body">
      <ToolDetailLoad v-if="item.toolSummary" :item="item" :tab="tab" :automatic="fold.automatic.value" />
      <slot v-else />
    </div>
  </ToolFrame>
</template>
