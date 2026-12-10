<script setup lang="ts">
import { computed, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { compactNumber, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import ModelPanel from './ModelPanel.vue'
import { fastRow, footerLabel, isOnline, shownSettings } from './models'
import { closePanel, composer, loadPreview, openPanel, previewKey } from './state'

/** Footer of the input box: context use · Git branch · model(thinking) [Fastmode]. */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const online = computed(() => isOnline(props.tab, meta.value?.phase))
const preview = computed(() => composer.previews[previewKey(props.tab)] ?? null)

// Drafts and sessions without a running Pi show the model they will use.
watch(
  () => [props.tab?.id, previewKey(props.tab), online.value, connection.generation, connection.state] as const,
  () => {
    if (props.tab && !online.value && connection.state === 'open' && !meta.value?.model?.id) void loadPreview(props.tab)
  },
  { immediate: true },
)

const shown = computed(() => shownSettings(meta.value, preview.value, props.tab?.staged))
const fast = computed(() => fastRow(shown.value.model, daemon.fast, online.value, meta.value?.fast))
const model = computed(() => footerLabel(shown.value, fast.value))
const ctx = computed(() => {
  const s = meta.value?.stats
  if (!s?.contextTokens) return ''
  return percent(s.contextPercent, 1) + ' ' + compactNumber(s.contextTokens) + '/' + compactNumber(s.contextWindow)
})
const branch = computed(() => meta.value?.git?.branch ?? '')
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
</script>

<template>
  <span class="flex min-w-0 items-center gap-1.5 font-mono text-[11px] text-dim" data-testid="footer-info">
    <span v-if="ctx" class="shrink-0" data-testid="footer-ctx">{{ ctx }}</span>
    <span v-if="ctx && branch" class="shrink-0">·</span>
    <span v-if="branch" class="flex min-w-0 max-w-[10rem] items-center gap-1 truncate" data-testid="footer-branch">
      <Icon name="branch" :size="11" />
      <span class="truncate">{{ branch }}</span>
    </span>
    <span v-if="(ctx || branch) && tab" class="shrink-0">·</span>
    <!-- The panel opens above the button and stays inside the window. -->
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
        <button
          type="button"
          class="flex min-w-0 items-center gap-0.5 rounded px-1 py-0.5 hover:bg-hover hover:text-fg disabled:cursor-default disabled:hover:bg-transparent disabled:hover:text-dim"
          :class="open && 'bg-hover text-fg'"
          :disabled="readOnly"
          :title="readOnly ? '' : t('Model, thinking level and Fastmode (/model)', '模型、思考档位与 Fastmode（/model）')"
          :aria-expanded="open"
          data-testid="model-button"
          @click="toggle"
        >
          <span class="truncate">{{ model || t('Select model', '选择模型') }}</span>
          <Icon v-if="!readOnly" name="chevron-down" :size="11" />
        </button>
      </template>
      <ModelPanel :tab="tab" @close="closed" />
    </Popover>
  </span>
</template>
