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
 * The model controls inside the input box: the model (with its Fastmode
 * multiplier) and the thinking level, two buttons that open the same model
 * panel. Drafts and sessions without a running Pi show the model they will
 * use (models.preview); staged choices win until the first send.
 */
const props = defineProps<{ tab: Tab | null }>()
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
const currentLabel = computed(() => {
  const m = meta.value
  if (!m?.activeRoute || !next.value.routeId) return ''
  const level = oneLine(m.thinking)
  if (!switched.value) return next.value.thinking && level !== next.value.thinking ? level : ''
  const r = routes.value.find(r => r.routeId === m.activeRoute)
  return [r ? oneLine(r.backendName) : oneLine(m.source), oneLine(r?.model), level].filter(Boolean).join(' · ')
})
const modelId = computed(() => {
  if (!routed()) return oneLine(shown.value.model?.id)
  if (selected.value) return oneLine(selected.value.model)
  return oneLine(meta.value?.model?.id || meta.value?.model?.name)
})
const selectedLabel = computed(() => selected.value && new Set(routes.value.map(r => r.backendId)).size > 1 ? oneLine(selected.value.backendName) + ' · ' + modelId.value : modelId.value)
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

const control =
  'flex h-7 min-w-0 items-center gap-1 rounded-control px-1.5 max-md:h-10 max-md:px-2 text-meta text-muted transition-colors hover:bg-hover hover:text-fg disabled:hover:bg-transparent disabled:hover:text-muted'
</script>

<template>
  <!-- The panel opens above the controls and stays inside the window. -->
  <Popover
    v-if="tab"
    class="flex min-w-0"
    :open="open"
    placement="top"
    panel-class="font-sans"
    :escape="false"
    @update:open="(v) => !v && closePanel()"
  >
    <template #trigger>
      <div class="flex min-w-0 items-center gap-0.5" data-testid="model-controls">
        <button
          type="button"
          :class="[control, open && 'bg-hover text-fg']"
          :disabled="readOnly"
          :title="readOnly ? '' : t('Model and Fastmode (/model)', '模型与 Fastmode（/model）')"
          :aria-label="t('Model', '模型') + (modelId ? ': ' + modelId : '')"
          :aria-expanded="open"
          data-testid="model-button"
          @click="toggle"
        >
          <Icon name="sparkles" :size="13" class="shrink-0" />
          <span class="min-w-0 truncate font-mono" data-testid="model-name">{{ selectedLabel || t('Select model', '选择模型') }}</span>
          <span v-if="currentLabel" class="min-w-0 truncate text-caption text-dim max-md:hidden" :title="t('Current settings', '当前设置') + ': ' + currentLabel">({{ t('now', '当前') }}: {{ currentLabel }})</span>
          <span v-if="multiplier" class="shrink-0 rounded-control bg-accent-soft px-1 font-mono text-caption text-accent" data-testid="model-fast">{{ multiplier }}</span>
          <Icon v-if="!readOnly" name="chevron-down" :size="11" class="shrink-0 text-dim" />
        </button>
        <button
          v-if="thinking"
          type="button"
          :class="[control, 'shrink-0', open && 'bg-hover text-fg']"
          :disabled="readOnly"
          :title="readOnly ? '' : t('Thinking level', '思考档位')"
          :aria-label="t('Thinking level', '思考档位') + ': ' + thinking"
          :aria-expanded="open"
          data-testid="thinking-button"
          @click="toggle"
        >
          <Icon name="brain" :size="13" class="shrink-0" />
          <span class="font-mono">{{ oneLine(thinking) }}</span>
        </button>
      </div>
    </template>
    <RoutePanel v-if="routed()" :tab="tab" :routes="routes" :status="routeStatus" :selected="selected" :thinking="thinking" :fast="fast" @close="closed" />
    <ModelPanel v-else :tab="tab" @close="closed" />
  </Popover>
</template>
