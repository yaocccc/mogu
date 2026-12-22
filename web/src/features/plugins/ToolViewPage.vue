<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, toRaw, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Methods, type Item, type ToolViewResult } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { activeTab, type Tab } from '@/stores/sessions'
import { closeInspector, ui } from '@/stores/ui'
import { Button, Spinner } from '@/ui'
import { inspectBlocks } from './cards'
import DisplayBlocks from './DisplayBlocks.vue'
import { toolParent, toolTargets } from './toolView'

const props = defineProps<{
  pageKey: string; tab: Tab; itemId: string; linkKey: string
  plugin: string; toolName?: string; toolId?: string; source?: Item['source']
  session: string; logical: string; file?: string; epoch: number
}>()
const { pageKey, tab, itemId, logical, epoch, linkKey } = props
const url = connection.url
let session = props.session
let generation = connection.generation
let toolId = props.toolId
const page = ref<HTMLElement>()
const result = shallowRef<ToolViewResult>()
const failed = ref(false)
const refreshing = ref(false)
const root = computed(() => ui.inspector[0]?.key === pageKey ? ui.inspector[0] : undefined)

// The transport becomes open before the new subscription is installed.
// Never replay a target from the previous connection or a different binding.
const stale = shallowRef<unknown>()
watch([() => connection.generation, () => connection.state], ([next, state], [previous]) => {
  if (next !== previous || state !== 'open') stale.value = toRaw(tab.snapshot)
}, { flush: 'sync' })
const parent = computed(() => {
  if (!root.value || tab !== activeTab.value || connection.url !== url || (tab.logicalId || '') !== logical) return
  if (connection.state === 'closed' || connection.state === 'idle' || connection.state === 'failed') return
  if (connection.state !== 'open' || tab.phase === 'opening' || tab.phase === 'subscribing' || tab.phase === 'sync-failed') return 'wait'
  const snap = tab.snapshot
  if (tab.phase !== 'ready' || !snap || !tab.session) return
  if (toRaw(snap) === stale.value) return 'wait'
  const meta = snap.meta
  if (meta.session !== tab.session || (meta.logicalId || '') !== logical ||
      (!logical && props.file !== meta.file) || (meta.bindingEpoch ?? 0) !== epoch || !Number.isSafeInteger(epoch) || epoch < 0 ||
      (session !== tab.session && (!logical || generation === connection.generation))) return
  const live = toolParent(tab, itemId)
  if (!live || live.display?.plugin !== props.plugin || live.source !== props.source ||
      live.toolName !== props.toolName || (toolId && live.toolId !== toolId) ||
      (live.role !== 'tool' && live.role !== 'toolResult')) return
  return live
})

// Same-grant patches dirty the next read, not the one in flight. Only a
// change of grant or binding invalidates the displayed view.
let target: string | undefined
let dirty = false
let lastRead = -Infinity
let timer: ReturnType<typeof setTimeout> | undefined
let pending: number | undefined
let version = 0
async function schedule() {
  if (!target || pending !== undefined || timer) return
  const delay = lastRead + 250 - Date.now()
  if (delay > 0) {
    timer = setTimeout(() => { timer = undefined; schedule() }, delay)
    return
  }
  const request = version
  pending = request
  dirty = false
  failed.value = false
  refreshing.value = true
  lastRead = Date.now()
  try {
    const reply = await call(Methods.SessionToolView, { session, bindingEpoch: epoch, item: itemId, target })
    if (request !== version || !root.value) return
    const view = reply?.open
    if (view?.container !== 'inspector' || typeof view.title !== 'string' || !oneLine(view.title) || !inspectBlocks(view.blocks)) {
      failed.value = true
      return
    }
    root.value.title = oneLine(view.title)
    result.value = { open: view }
  } catch {
    if (request === version) failed.value = true
  } finally {
    if (pending === request) {
      pending = undefined
      if (failed.value) result.value = undefined
      refreshing.value = false
      if (dirty && !failed.value) void schedule()
    }
  }
}
watch(parent, live => {
  const next = live && live !== 'wait' ? toolTargets(live)?.get(linkKey) : undefined
  if (next !== target) {
    version++
    target = next
    result.value = undefined
    failed.value = false
    refreshing.value = true
    clearTimeout(timer)
    timer = undefined
  }
  if (live === 'wait') {
    // A lost connection's promise must neither block a new generation nor
    // release the new request's single-flight guard when it eventually settles.
    if (connection.state !== 'open' || stale.value === toRaw(tab.snapshot)) pending = undefined
  } else if (!live || !target) {
    if (root.value) closeInspector()
  } else {
    // Pin a compact card's resolved call ID and each reopened handle.
    toolId = live.toolId
    session = tab.session
    generation = connection.generation
    if (failed.value) return
    dirty = true
    void schedule()
  }
}, { immediate: true, flush: 'sync' })
onBeforeUnmount(() => { version++; pending = undefined; clearTimeout(timer) })
onMounted(() => page.value?.focus({ preventScroll: true }))
</script>

<template>
  <div ref="page" tabindex="-1" class="space-y-3 p-4 text-control outline-none" data-testid="tool-view-page" :aria-busy="refreshing">
    <div v-if="failed" role="alert" class="flex flex-wrap items-center gap-2 text-muted">
      {{ t('View unavailable', '视图不可用') }}
      <Button :disabled="refreshing" data-testid="tool-view-retry" @click="schedule">{{ t('Retry', '重试') }}</Button>
    </div>
    <Spinner v-else-if="!result" />
    <DisplayBlocks v-else :blocks="result.open.blocks" />
  </div>
</template>
