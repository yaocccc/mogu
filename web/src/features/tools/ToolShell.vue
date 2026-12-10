<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { resolveToolCard } from '@/ext'
import { openInspector, pushInspector } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { truncate } from '@/lib/format'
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
 */
const props = withDefaults(
  defineProps<
    ToolCardProps & {
      icon?: string
      /** Plain text after the name (command, path, query…). */
      summary?: string
      /** Small plain text before the status (line counts, +/-…). */
      meta?: string
    }
  >(),
  { icon: 'tool', summary: '', meta: '' },
)

const status = computed(() => toolStatus(props.item))
const fold = useCardFold(props)

// From a read-only recording without a tab (a Worker task page) the details
// open on top of it, so Back returns to the recording; from a session they
// replace the pane's pages.
function view() {
  const spec = resolveToolCard(props.item)
  const name = props.item.toolName || t('Tool', '工具')
  const show = props.readonly && !props.tab ? pushInspector : openInspector
  show({
    key: 'tool:' + props.item.id,
    title: props.summary ? name + ' · ' + truncate(props.summary, 60) : name,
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
    class="overflow-hidden rounded-xl border bg-surface transition-colors"
    :class="status === 'error' ? 'border-danger/50' : 'border-line'"
    :data-tool="item.toolName"
    :data-status="status"
    :data-open="fold.open.value ? 'true' : 'false'"
    data-testid="tool-card"
  >
    <div class="flex items-center gap-2 px-3 py-1.5">
      <button
        class="flex min-w-0 flex-1 items-center gap-2 py-0.5 text-left"
        :aria-expanded="fold.open.value"
        data-testid="tool-toggle"
        @click="fold.toggle"
      >
        <Icon :name="fold.open.value ? 'chevron-down' : 'chevron-right'" :size="13" class="shrink-0 text-dim" />
        <Icon :name="icon" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-mono text-[13px] font-medium" :class="status === 'error' && 'text-danger'">{{ item.toolName || t('tool', '工具') }}</span>
        <span v-if="summary" class="min-w-0 flex-1 truncate font-mono text-xs text-muted" :title="summary">{{ summary }}</span>
        <span v-else class="flex-1" />
      </button>
      <span v-if="meta" class="hidden shrink-0 font-mono text-[11px] text-dim tabular-nums sm:inline">{{ meta }}</span>
      <span v-if="status === 'error'" class="shrink-0 whitespace-nowrap text-[11px] font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
      <span class="flex w-4 shrink-0 justify-center" :title="statusTitle" data-testid="tool-status">
        <Spinner v-if="status === 'running'" class="text-accent" />
        <Icon v-else-if="status === 'error'" name="alert" :size="14" class="text-danger" />
        <Icon v-else-if="status === 'done'" name="check" :size="14" class="text-success" />
        <Icon v-else name="stop" :size="12" class="text-dim" />
      </span>
      <button
        class="flex shrink-0 items-center gap-0.5 rounded px-1 py-0.5 text-xs text-dim hover:bg-hover hover:text-fg"
        :title="t('View details', '查看详情')"
        data-testid="tool-view"
        @click="view"
      >
        <span class="hidden whitespace-nowrap sm:inline">{{ t('View', '查看') }}</span>
        <Icon name="external" :size="12" />
      </button>
    </div>
    <div v-if="fold.open.value" class="border-t border-line bg-code" data-testid="tool-body">
      <slot />
    </div>
  </div>
</template>
