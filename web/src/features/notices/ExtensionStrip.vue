<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { COLUMN_CLASS } from '@/ext'
import { extensionStatuses, widgetLines } from './extension'

/**
 * Extension output between the transcript and the input box: status texts
 * (setStatus) and widgets placed above the editor (setWidget). Like the
 * TUI, at most three widget lines show until expanded. Everything is plain
 * text: terminal escapes and control characters are removed.
 */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const statuses = computed(() => extensionStatuses(meta.value?.statuses))
const lines = computed(() => widgetLines(meta.value?.widgets, 'aboveEditor'))
const expanded = ref(false)
watch(
  () => props.tab?.id,
  () => (expanded.value = false),
)
const shown = computed(() => (expanded.value || lines.value.length <= 3 ? lines.value : lines.value.slice(0, 2)))
const hidden = computed(() => lines.value.length - shown.value.length)
</script>

<template>
  <div v-if="statuses.length || lines.length" class="shrink-0 pt-1" :class="COLUMN_CLASS" data-testid="extension-strip">
    <div class="space-y-1 text-xs text-muted">
      <div v-if="statuses.length" class="flex flex-wrap items-center gap-x-3 gap-y-1" data-testid="extension-statuses">
        <span v-for="s in statuses" :key="s.key" class="flex min-w-0 max-w-full items-center gap-1.5" :title="s.text">
          <span class="h-1.5 w-1.5 shrink-0 rounded-full bg-accent/70" aria-hidden="true" />
          <span class="truncate">{{ s.text }}</span>
        </span>
      </div>
      <div v-if="lines.length" class="rounded-lg border border-line bg-panel px-2.5 py-1.5" data-testid="extension-widgets">
        <div v-for="(l, i) in shown" :key="i" class="truncate whitespace-pre font-mono text-[12px] leading-5" :title="l">{{ l || '\u00a0' }}</div>
        <button v-if="hidden > 0" class="mt-0.5 text-[12px] text-dim hover:text-fg" @click="expanded = true">
          {{ t(`… ${hidden} more widget lines`, `… 还有 ${hidden} 行组件内容`) }}
        </button>
        <button v-else-if="expanded && lines.length > 3" class="mt-0.5 text-[12px] text-dim hover:text-fg" @click="expanded = false">
          {{ t('Show less', '收起') }}
        </button>
      </div>
    </div>
  </div>
</template>
