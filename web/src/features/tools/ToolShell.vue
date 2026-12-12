<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { resolveToolCard } from '@/ext'
import { openInspector, pushInspector } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { toolPreview, truncate } from '@/lib/format'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { Icon, Spinner } from '@/ui'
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

const statusTitle = computed(() => {
  switch (status.value) {
    case 'running':
      return t('Running', '运行中')
    case 'error':
      return t('Failed', '失败')
    case 'done':
      return t('Done', '完成')
    default:
      return t('No result (interrupted)', '没有结果（已中断）')
  }
})
</script>

<template>
  <div
    class="overflow-hidden rounded-card border bg-surface"
    :class="status === 'error' ? 'border-danger/50' : 'border-line'"
    :data-tool="item.toolName"
    :data-status="status"
    :data-open="fold.open.value ? 'true' : 'false'"
    data-testid="tool-card"
  >
    <div class="relative flex h-row items-center gap-2 bg-hover/40 px-2.5 text-ui transition-colors hover:bg-hover" data-testid="tool-head">
      <button
        class="flex min-w-0 flex-1 items-center gap-2 text-left after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-focus"
        :aria-expanded="fold.open.value"
        :title="label || undefined"
        data-testid="tool-toggle"
        @click="fold.toggle"
      >
        <Icon :name="fold.open.value ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
        <Icon :name="icon" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-mono font-medium" :class="status === 'error' && 'text-danger'">{{ item.toolName || t('tool', '工具') }}</span>
        <span v-if="label && path && !item.toolSummary" class="min-w-0 flex-1 truncate text-left font-mono text-meta text-muted [direction:rtl]" data-testid="tool-summary"><bdi>{{ summary }}</bdi></span>
        <span v-else-if="label" class="min-w-0 flex-1 truncate font-mono text-meta text-muted" data-testid="tool-summary">{{ label }}</span>
        <span v-else class="flex-1" />
      </button>
      <span v-if="meta && !item.toolSummary" class="hidden shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums sm:inline">{{ meta }}</span>
      <span v-if="status === 'error'" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
      <span class="flex w-4 shrink-0 justify-center" :title="statusTitle" data-testid="tool-status">
        <Spinner v-if="status === 'running'" class="text-accent" />
        <Icon v-else-if="status === 'error'" name="alert" :size="14" class="text-danger" />
        <Icon v-else-if="status === 'done'" name="check" :size="14" class="text-success" />
        <Icon v-else name="stop" :size="12" class="text-dim" />
      </span>
      <button
        class="relative z-10 -mr-1 flex shrink-0 items-center gap-0.5 rounded-control px-1.5 py-0.5 text-meta text-dim hover:bg-hover hover:text-fg"
        :title="t('View details', '查看详情')"
        data-testid="tool-view"
        @click.stop="view"
      >
        <span class="hidden whitespace-nowrap sm:inline">{{ t('View', '查看') }}</span>
        <Icon name="external" :size="12" />
      </button>
    </div>
    <div v-if="fold.open.value" class="border-t border-line bg-code" data-testid="tool-body">
      <ToolDetailLoad v-if="item.toolSummary" :item="item" :tab="tab" :automatic="fold.automatic.value" />
      <slot v-else />
    </div>
  </div>
</template>
