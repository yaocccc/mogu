<script setup lang="ts">
import { computed, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import ModelPanel from './ModelPanel.vue'
import { fastRow, fastSuffix, isOnline, shownSettings } from './models'
import { closePanel, composer, loadPreview, openPanel, previewKey } from './state'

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
  () => [props.tab?.id, previewKey(props.tab), online.value, connection.generation, connection.state] as const,
  () => {
    if (props.tab && !online.value && connection.state === 'open' && !meta.value?.model?.id) void loadPreview(props.tab)
  },
  { immediate: true },
)

const shown = computed(() => shownSettings(meta.value, preview.value, props.tab?.staged))
const fast = computed(() => fastRow(shown.value.model, daemon.fast, online.value, meta.value?.fast))
const modelId = computed(() => shown.value.model?.id ?? '')
const multiplier = computed(() => (fast.value ? fastSuffix(fast.value.value) : ''))
const thinking = computed(() => (modelId.value ? shown.value.thinking : ''))
const readOnly = computed(() => !!meta.value?.readOnly)
const open = computed(() => !!props.tab && composer.panelTab === props.tab.id && !readOnly.value)

function toggle() {
  if (open.value) closePanel()
  else openPanel(props.tab)
}
function closed() {
  closePanel()
  composer.focus++
}

const control =
  'flex h-7 min-w-0 items-center gap-1 rounded-control px-1.5 text-meta text-muted transition-colors hover:bg-hover hover:text-fg disabled:hover:bg-transparent disabled:hover:text-muted'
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
          <span class="min-w-0 truncate font-mono" data-testid="model-name">{{ modelId || t('Select model', '选择模型') }}</span>
          <span v-if="multiplier" class="shrink-0 rounded-control bg-accent-soft px-1 font-mono text-caption text-accent" data-testid="model-fast">{{ multiplier }}</span>
          <Icon v-if="!readOnly" name="chevron-down" :size="11" class="shrink-0 text-dim" />
        </button>
        <button
          v-if="thinking"
          type="button"
          :class="[control, 'shrink-0', open && 'bg-hover text-fg']"
          :disabled="readOnly"
          :title="readOnly ? '' : t('Thinking level (/thinking)', '思考档位（/thinking）')"
          :aria-label="t('Thinking level', '思考档位') + ': ' + thinking"
          :aria-expanded="open"
          data-testid="thinking-button"
          @click="toggle"
        >
          <Icon name="brain" :size="13" class="shrink-0" />
          <span class="font-mono">{{ thinking }}</span>
        </button>
      </div>
    </template>
    <ModelPanel :tab="tab" @close="closed" />
  </Popover>
</template>
