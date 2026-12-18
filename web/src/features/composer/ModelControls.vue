<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { ui } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import { bindingKey, nextRoute, preferredThinking, routed, routeLabel as oneLine } from '@/stores/routes'
import RoutePanel from './RoutePanel.vue'
import ModelPanel from './ModelPanel.vue'
import { fastRow, fastSuffix, isOnline, shownSettings } from './models'
import { closePanel, composer, loadPreview, nativeSpeedRow, openPanel, previewKey, selectedModelRoute } from './state'

/**
 * One trigger summarizes the backend, model, thinking level and speed. Drafts and
 * sessions without a running Pi show the model they will
 * use (models.preview); staged choices win until the first send.
 */
// compact: the phone's one-row composer. The name stays on one line and
// ellipsizes; on the narrowest phones the Stop button or a backend
// plus speed icons leave too little room for the thinking level. Focus or the button shows everything.
const props = defineProps<{ tab: Tab | null; compact?: boolean; tight?: boolean }>()
const meta = computed(() => tabMeta(props.tab))
const online = computed(() => isOnline(props.tab, meta.value?.phase))
const preview = computed(() => composer.previews[previewKey(props.tab)] ?? null)

watch(
  () => [props.tab?.id, previewKey(props.tab), online.value, bindingKey(props.tab), routed(), connection.generation, connection.state] as const,
  () => {
    if (props.tab && connection.state === 'open' && (routed() || (!online.value && !meta.value?.model?.id))) void loadPreview(props.tab)
  },
  { immediate: true },
)

const shown = computed(() => shownSettings(meta.value, preview.value, props.tab?.staged))
const fast = computed(() => routed()
  ? nativeSpeedRow(props.tab) ?? fastRow(selected.value, daemon.fast, false, undefined)
  : fastRow(shown.value.model, daemon.fast, online.value, meta.value?.fast))
const routes = computed(() => preview.value?.routes ?? [])
const selected = computed(() => selectedModelRoute(props.tab))
const next = computed(() => nextRoute(props.tab))
const switched = computed(() => !!meta.value?.activeRoute && !!next.value.routeId &&
  meta.value.activeRoute !== next.value.routeId)
const backend = computed(() => {
  const route = selected.value
  if (route) return oneLine(route.backendName) || oneLine(route.backendId)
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
  return [oneLine(r?.backendName) || oneLine(r?.backendId) || oneLine(m.source), oneLine(r?.model), level].filter(Boolean).join(' · ')
})
const modelId = computed(() => {
  if (!routed()) return oneLine(shown.value.model?.id)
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
  if (!routed()) return shown.value.thinking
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
watch(() => [open.value, routed(), previewKey(props.tab), connection.state, connection.generation] as const,
  async ([visible, hasRoutes, , state], _, onCleanup) => {
    if (!visible || !hasRoutes || !props.tab) return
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
        class="flex min-h-7 min-w-0 items-center gap-1 rounded-xl bg-line/20 px-2.5 py-1 text-meta text-muted transition-colors hover:bg-hover hover:text-fg disabled:hover:bg-transparent disabled:hover:text-muted max-md:min-h-10 max-md:min-w-10 max-md:justify-center max-md:rounded-[20px] max-md:border-[3px] max-md:border-transparent max-md:bg-clip-padding max-md:px-1.5 max-md:py-0.5 max-md:text-caption"
        :class="open && 'bg-hover text-fg'"
        :disabled="readOnly"
        :title="details"
        :aria-label="t('Model', '模型') + ': ' + details"
        :aria-expanded="open"
        data-testid="model-button"
        @click="toggle"
      >
        <span v-if="backend" class="max-w-[42%] shrink-0 text-left text-muted" :class="compact ? 'truncate' : 'wrap-anywhere'" data-testid="model-backend">{{ backend }}</span>
        <span v-if="bolts" class="flex shrink-0 -space-x-1 text-accent" data-testid="model-fast">
          <Icon v-for="i in bolts" :key="i" name="bolt" :size="12" :stroke="2.4" class="fill-current max-md:size-2.5" />
        </span>
        <span class="min-w-0 text-left font-normal text-fg" :class="compact ? 'truncate' : 'wrap-anywhere'" data-testid="model-name">{{ modelId || t('Select model', '选择模型') }}</span>
        <span v-if="thinking" class="ml-0.5 shrink-0 text-dim" :class="compact && (tight || (backend && bolts > 0)) && 'max-[359px]:hidden'" data-testid="model-thinking">{{ oneLine(thinking) }}</span>
      </button>
    </template>
    <RoutePanel v-if="routed()" :tab="tab" :routes="routes" :status="routeStatus" :selected="selected" :comparison="currentLabel ? details : ''" :thinking="thinking" :fast="fast" @close="closed" />
    <ModelPanel v-else :tab="tab" @close="closed" />
  </Popover>
</template>
