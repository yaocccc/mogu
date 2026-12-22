<script setup lang="ts">
import { tokenBadge } from '@/lib/format'
import { computed, provide, watch } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import ToolRow from './ToolRow.vue'
import { foldScope } from '@/ui/folds'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import { groupState, itemKey } from './blocks'
import { clearExpanded, isExpanded, moveGroupFolds, setExpanded } from './folds'
import { TOOL_FOLD_KEY, useAutoOpen, type ToolFold } from './autofold'

/**
 * Consecutive tool calls. A single call is shown as its card. Several
 * get a one-line header ("3 calls · 2 read 1 bash ≈1.2k") and start folded.
 * While an auto-expanded call runs the group opens so it is seen,
 * and folds again a few seconds after it ends (see autofold.ts); a fold
 * choice of the user made while it runs is kept. Read-only recordings never
 * open anything by themselves.
 */
const props = defineProps<{ id: string; items: Item[]; indexes?: number[]; tab: Tab | null; session: string; readonly: boolean }>()
const state = computed(() => groupState(props.items))

/** Fold choices are kept per tab (or session), then per block. */
const scope = computed(() => foldScope(props))
const key = computed(() => scope.value + props.id)

const rows = computed(() => props.items.map((item, i) => {
  const index = props.indexes?.[i] ?? i
  return { item, index, id: itemKey(item, index) }
}))
// A run may have absorbed previous headers on prepend, a visibility
// change or a deferred replacement, including while this view was absent.
watch([rows, scope], ([calls, prefix]) => {
  for (const { id, index } of calls) {
    moveGroupFolds(prefix, 'tools:' + id, props.id)
    if (props.indexes) moveGroupFolds(prefix, 'tools:@' + index, props.id)
  }
}, { immediate: true })

const auto = useAutoOpen(
  () => rows.value,
  () => !props.readonly,
  () => clearExpanded(key.value),
)
const open = computed(() => isExpanded(key.value, auto.any()))

// Only mount the recent cards unless requested. Live calls, failures and
// open details stay in chronological order even as newer calls arrive.
const recentLimit = 4
const historyKey = computed(() => 'earlier:' + key.value)
const showAll = computed(() => isExpanded(historyKey.value, false))
const pinKey = (id: string) => 'pinned:' + scope.value + id
function pin(id: string, expanded: boolean) {
  if (expanded) setExpanded(pinKey(id), true)
  else clearExpanded(pinKey(id))
}
const recent = computed(() => rows.value.filter(({ item, id }, i) =>
  i >= props.items.length - recentLimit || item.running || item.error || auto.isOpen(id) || isExpanded(pinKey(id), false),
))
const earlier = computed(() => props.items.length - recent.value.length)

const fold: ToolFold = {
  auto: auto.isOpen,
  get scope() {
    return scope.value
  },
}
provide(TOOL_FOLD_KEY, fold)
</script>

<template>
  <div
    class="my-2"
    :class="items.length > 1 && 'overflow-hidden rounded-tool border border-line bg-surface'"
    data-testid="tool-group" :data-count="items.length"
  >
    <ToolRow v-if="items.length === 1" :item="items[0]" :row-id="rows[0].id" :grouped="false" :tab="tab" :session="session" :readonly="readonly" @pin="pin(rows[0].id, $event)" />
    <template v-else>
      <!-- The same header line as a tool card (see tools/ToolShell.vue): the
           whole line folds; a failure stays visible while folded. -->
      <button
        class="flex h-row w-full min-w-0 items-center gap-2 bg-hover/40 px-3 text-left text-ui transition-colors hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
        :aria-expanded="open"
        data-testid="tool-group-toggle"
        :data-failed="state.failed ? 'true' : undefined"
        @click="setExpanded(key, !open)"
      >
        <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="w-4 shrink-0 text-dim" />
        <span class="shrink-0 whitespace-nowrap font-medium">{{ t(items.length + ' calls', items.length + ' 次调用') }}</span>
        <span class="min-w-0 flex-1 truncate text-meta text-muted" data-testid="tool-group-counts">
          · <template v-for="([name, n], i) in state.counts" :key="name"><template v-if="i"> · </template>{{ n }} {{ name }}</template>
        </span>
        <span v-if="tokenBadge(state.tokens)" class="shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums">{{ tokenBadge(state.tokens) }}</span>
        <span v-if="state.failed" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger">{{ t(state.failed + ' failed', state.failed + ' 个失败') }}</span>
        <span v-if="!open" class="flex w-4 shrink-0 justify-center">
          <Spinner v-if="state.running" />
          <Icon v-else-if="state.failed" name="alert" :size="14" class="text-danger" />
          <Icon v-else-if="state.interrupted" name="stop" :size="12" class="text-dim" />
          <Icon v-else name="check" :size="14" class="text-success" />
        </span>
      </button>
      <div v-if="open" data-testid="tool-group-body">
        <button
          v-if="earlier"
          class="flex h-row w-full items-center justify-between gap-2 pr-3 pl-9 text-meta text-muted hover:bg-hover focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
          :aria-expanded="showAll" data-testid="tool-group-earlier" @click="setExpanded(historyKey, !showAll)"
        >
          <span class="truncate">{{ t(earlier + (earlier === 1 ? ' earlier call' : ' earlier calls'), '更早的 ' + earlier + ' 次调用') }}</span>
          <span class="shrink-0 text-accent underline">{{ showAll ? t('Hide', '收起') : t('Show', '显示') }}</span>
        </button>
        <div v-for="row in showAll ? rows : recent" :key="row.id" :data-history-tool="row.id" :data-item-index="row.index">
          <ToolRow :item="row.item" :row-id="row.id" grouped :tab="tab" :session="session" :readonly="readonly" @pin="pin(row.id, $event)" />
        </div>
      </div>
    </template>
  </div>
</template>
