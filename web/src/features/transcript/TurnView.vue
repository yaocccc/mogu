<script lang="ts">
import { shallowRef, watchSyncEffect } from 'vue'
import { activeTab, type Tab } from '@/stores/sessions'
import { connection, isOpen } from '@/stores/connection'
import { daemon } from '@/stores/daemon'

// Publish only eligibility changes, not every streaming revision. A same-tick
// switch away and back must still retire an open preview.
const previewableTab = shallowRef<Tab | null>(null)
watchSyncEffect(() => {
  const tab = activeTab.value
  const meta = tab?.snapshot?.meta
  previewableTab.value = tab?.phase === 'ready' && tab.session && meta?.session === tab.session && !meta.readOnly &&
    isOpen() && daemon.info?.features?.includes('filePreviewV1') ? tab : null
})
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { TurnBlock } from './blocks'
import { closeLayer, openLayer, ui } from '@/stores/ui'
import FilePreview from './FilePreview.vue'
import { t } from '@/lib/i18n'
import { Icon, Markdown } from '@/ui'
import ThinkingBlock from './ThinkingBlock.vue'
import ToolGroup from './ToolGroup.vue'
import MessageActions from './MessageActions.vue'

/**
 * One assistant turn: its thinking, replies and tool calls in order, the
 * stats of the run that ended with it, and hover actions of its last reply.
 */
const props = defineProps<{ block: TurnBlock; tab: Tab | null; session: string; readonly: boolean; runStats?: ReadonlyMap<string, string>; beforeBoundary?: boolean }>()

// A streaming update to another turn leaves this lookup cached.
const stats = computed(() => {
  const { runStats, block } = props
  if (!runStats) return
  for (let i = block.items.length - 1; i >= 0; i--) {
    const text = runStats.get(block.items[i].id)
    if (text) return text
  }
})

const previewTab = computed(() => {
  const tab = props.tab
  return !props.readonly && tab && tab.session === props.session && tab === previewableTab.value ? tab : null
})

let layer = ''
function previewFile(path: string) {
  const tab = previewTab.value
  if (!tab || !path || ui.layers.length) return
  const meta = () => tab.snapshot?.meta
  const current = (): boolean => ui.layers.at(-1)?.id === id
  const params = { session: tab.session, bindingEpoch: meta()?.bindingEpoch ?? 0, path }
  const id = openLayer(FilePreview, { params, current })
  layer = id
  // Even switching away and back within one tick retires the request. Ordinary
  // transcript revisions don't invalidate a preview of the same binding.
  watch([current, previewTab, () => connection.generation, () => tab.session, () => tab.logicalId,
    () => tab.cwd, () => meta()?.cwd, () => meta()?.bindingEpoch ?? 0, () => tab.staged.routeId,
    () => meta()?.activeRoute, () => meta()?.selectedRoute, () => meta()?.selectionVersion],
  () => closeLayer(id), { flush: 'sync', once: true })
}
onBeforeUnmount(() => { if (layer) closeLayer(layer) })

/** The last reply with text: the target of Copy and other actions. */
const last = computed(() => {
  for (let i = props.block.parts.length - 1; i >= 0; i--) {
    const p = props.block.parts[i]
    if (p.kind === 'text' && p.item.text) return p.item
  }
  return null
})
// The actions show on hover or keyboard focus. Touch screens have no hover:
// there a tap on the reply (not on a link or button) shows them.
const revealed = ref(false)
const touch = typeof window !== 'undefined' && !!window.matchMedia?.('(hover: none)').matches
function tap(e: MouseEvent) {
  if (!touch) return
  if (!(e.target as HTMLElement | null)?.closest?.('a, button, pre, input, textarea')) revealed.value = !revealed.value
}
const lastIndex = computed(() => (last.value ? props.block.index + props.block.items.lastIndexOf(last.value) : -1))
</script>

<template>
  <div v-if="block.parts.length || stats" class="group" :class="beforeBoundary ? '[&>[data-history-part]:nth-last-child(2)]:mb-0' : 'mb-3'" data-role="assistant" :data-id="block.key" @click="tap">
    <template v-for="part in block.parts" :key="part.key">
      <ThinkingBlock v-if="part.kind === 'thinking'" :part="part" :data-history-part="part.key" />
      <ToolGroup v-else-if="part.kind === 'tools'" :id="part.key" :data-history-part="part.key" :items="part.items" :tab="tab" :session="session" :readonly="readonly" />
      <div v-else-if="part.item.error" class="my-2 rounded-card border border-danger/30 bg-danger-soft px-3 py-2" data-role="error" :data-history-part="part.key">
        <p class="mb-1 flex items-center gap-1.5 text-meta font-medium text-danger">
          <Icon name="alert" :size="13" />{{ t('Response ended with an error', '回复因错误结束') }}
        </p>
        <Markdown v-if="part.item.text" :id="part.item.id" :text="part.item.text" :streaming="part.item.running" compact />
      </div>
      <div v-else class="my-1" data-role="reply" :data-history-part="part.key">
        <Markdown
          :id="part.item.id" :text="part.item.text ?? ''" :streaming="part.item.running"
          :preview-files="!!previewTab" @preview-file="previewFile"
        />
      </div>
    </template>
    <!-- The action row supplies the full 1.5rem gap before a user message or summary.
         Keeping it in flow prevents movement on hover or keyboard focus. -->
    <div class="flex h-6 items-center gap-2" :class="!beforeBoundary && '-mt-1'">
      <span v-if="stats" class="font-mono text-caption text-dim tabular-nums" data-testid="turn-stats">{{ stats }}</span>
      <MessageActions
        v-if="last"
        class="-ml-1.5 transition-opacity group-hover:pointer-events-auto group-hover:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100"
        :class="revealed ? 'opacity-100' : 'pointer-events-none opacity-0'"
        :item="last"
        :index="lastIndex"
        :tab="tab"
        :session="session"
        :readonly="readonly"
      />
    </div>
  </div>
</template>
