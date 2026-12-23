<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { ui } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import { bindingKey, nextRoute, preferredThinking, routeLabel as oneLine, sessionRoutes } from '@/stores/routes'
import RoutePanel from './RoutePanel.vue'
import { fastRow, fastSuffix } from './models'
import { closePanel, composer, loadPreview, nativeSpeedRow, openPanel, previewKey, selectedModelRoute } from './state'

/**
 * One trigger summarizes the backend (when there are several), model, thinking
 * level and speed. Drafts and
 * sessions without a running backend show the model they will
 * use (models.preview); staged choices win until the first send.
 */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const preview = computed(() => composer.previews[previewKey(props.tab)] ?? null)

watch(
  () => [props.tab?.id, previewKey(props.tab), bindingKey(props.tab), connection.generation, connection.state] as const,
  () => {
    if (props.tab && connection.state === 'open') void loadPreview(props.tab)
  },
  { immediate: true },
)

const rawRoutes = computed(() => preview.value?.routes ?? [])
const routes = computed(() => sessionRoutes(props.tab, rawRoutes.value))
const selected = computed(() => selectedModelRoute(props.tab))
const fast = computed(() => {
  const route = selected.value
  if (!route?.sharedSpeed) return nativeSpeedRow(props.tab, route)
  const m = meta.value
  const owner = routes.value.find(r => r.routeId === m?.activeRoute)?.backendId ?? m?.source
  // A live owner may not have confirmed the desired level yet.
  const value = m?.phase === 'live' && owner === route.backendId
    ? m.speed
    : daemon.speeds.get(route.backendId)?.level
  return fastRow(route, value)
})
const next = computed(() => nextRoute(props.tab))
const switched = computed(() => !!meta.value?.activeRoute && !!next.value.routeId &&
  meta.value.activeRoute !== next.value.routeId)
// A single backend is not named: every model belongs to it.
const several = computed(() => new Set(rawRoutes.value.map(r => r.backendId)).size > 1 || !!meta.value?.actions?.handoff || !!props.tab?.handoffBackend)
const backend = computed(() => {
  if (!several.value) return ''
  const route = selected.value
  if (route) return oneLine(route.backendName) || oneLine(route.backendId)
  if (!props.tab?.session && props.tab?.handoffBackend) {
    return oneLine(rawRoutes.value.find(r => r.backendId === props.tab!.handoffBackend)?.backendName) || oneLine(props.tab.handoffBackend)
  }
  // An imported model can be visible before its route catalog arrives.
  // Never associate a different next-turn selection with the session owner.
  const m = meta.value
  if (!m?.source || m.source === 'mixed' || (next.value.routeId && next.value.routeId !== m.activeRoute)) return ''
  return oneLine(routes.value.find(r => r.backendId === m.source)?.backendName) || oneLine(m.source)
})
const currentLabel = computed(() => {
  const m = meta.value
  if (!m?.activeRoute || !next.value.routeId) return ''
  const level = oneLine(m.thinking)
  if (!switched.value) return next.value.thinking && level !== next.value.thinking ? level : ''
  const r = routes.value.find(r => r.routeId === m.activeRoute)
  const name = several.value ? oneLine(r?.backendName) || oneLine(r?.backendId) || oneLine(m.source) : ''
  return [name, oneLine(r?.model), level].filter(Boolean).join(' · ')
})
const modelId = computed(() => {

  if (selected.value) return oneLine(selected.value.model)
  return oneLine(meta.value?.model?.id || meta.value?.model?.name)
})
const bolts = computed(() => fast.value?.value === 'ultrafast' ? 2 : fast.value?.value === 'fast' ? 1 : 0)
const multiplier = computed(() => {
  const row = fast.value
  if (!row || !fastSuffix(row.value)) return ''
  return row.chooseNative ? row.value : fastSuffix(row.value)
})
const thinking = computed(() => {
  if (!modelId.value) return ''

  if (!props.tab?.session && selected.value) {
    return preferredThinking(selected.value, props.tab?.staged.thinking)
  }
  return next.value.thinking ?? (switched.value ? '' : meta.value?.thinking || '')
})
const selection = computed(() => [
  backend.value, modelId.value,
  oneLine(thinking.value), multiplier.value,
].filter(Boolean).join(' · '))
const details = computed(() => currentLabel.value
  ? t('Next', '下轮') + ': ' + selection.value + '\n' + t('Current', '当前') + ': ' + currentLabel.value
  : selection.value || t('Select model', '选择模型'))
const readOnly = computed(() => !!meta.value?.readOnly)
const open = computed(() => !!props.tab && composer.panelTab === props.tab.id && !readOnly.value)
const routeStatus = ref<'loading' | 'failed' | 'offline' | 'ready'>('loading')
watch(() => [open.value, previewKey(props.tab), connection.state, connection.generation] as const,
  async ([visible, , state], _, onCleanup) => {
    if (!visible || !props.tab) return
    if (state !== 'open') {
      routeStatus.value = 'offline'
      return
    }
    let current = true
    onCleanup(() => { current = false })
    routeStatus.value = 'loading'
    const catalog = await loadPreview(props.tab, true)
    if (current) routeStatus.value = catalog ? 'ready' : 'failed'
  })

function toggle() {
  if (open.value) closePanel()
  else openPanel(props.tab)
}
function closed() {
  closePanel()
  ui.inputFocus++
}
</script>

<template>
  <!-- The panel opens above the controls and stays inside the window. -->
  <Popover
    v-if="tab"
    class="col-start-3 row-start-2 flex min-w-0"
    :open="open"
    placement="top"
    panel-class="font-sans"
    :escape="false"
    @update:open="(v) => !v && closePanel()"
  >
    <template #trigger>
      <button
        type="button"
        class="flex min-h-7 min-w-0 items-center gap-1 rounded-xl bg-line/20 px-2.5 py-1 text-meta text-muted transition-colors hover:bg-hover hover:text-fg disabled:hover:bg-transparent disabled:hover:text-muted max-md:min-h-10 max-md:min-w-10 max-md:flex-wrap max-md:justify-center max-md:gap-y-0 max-md:rounded-[20px] max-md:border-[3px] max-md:border-transparent max-md:bg-clip-padding max-md:px-3 max-md:py-0.5 max-md:text-caption"
        :class="open && 'bg-hover text-fg'"
        :disabled="readOnly"
        :title="details"
        :aria-label="t('Model', '模型') + ': ' + details"
        :aria-expanded="open"
        data-testid="model-button"
        @click="toggle"
      >
        <span v-if="backend" class="max-w-full shrink-0 wrap-anywhere text-left text-muted md:max-w-[42%]" data-testid="model-backend">{{ backend }}</span>
        <span v-if="bolts" class="flex shrink-0 -space-x-1 text-accent" data-testid="model-fast">
          <Icon v-for="i in bolts" :key="i" name="bolt" :size="12" :stroke="2.4" class="fill-current max-md:size-2.5" />
        </span>
        <span class="min-w-0 wrap-anywhere text-left font-normal text-fg" data-testid="model-name">{{ modelId || t('Select model', '选择模型') }}</span>
        <span v-if="thinking" class="ml-0.5 shrink-0 text-dim" data-testid="model-thinking">{{ oneLine(thinking) }}</span>
      </button>
    </template>
    <RoutePanel :tab="tab" :routes="routes" :status="routeStatus" :selected="selected" :comparison="currentLabel ? details : ''" :thinking="thinking" :fast="fast" @close="closed" />
  </Popover>
</template>
