<script setup lang="ts">
import { computed, ref } from 'vue'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { chooseFast } from './actions'
import { codexMultiplier, type FastRow } from './models'
import type { SettingRow } from './panelNav'

const props = defineProps<{ levels: string[]; thinking: string; busy: boolean; fast: FastRow | null; staged: boolean; focused?: SettingRow }>()
const emit = defineEmits<{ level: [string]; focusRow: [SettingRow] }>()

// Preview the native range while dragging; only commit the final stop.
const preview = ref<number>()
const index = computed(() => preview.value ?? props.levels.indexOf(props.thinking))
const value = computed(() => oneLine(props.levels[index.value] ?? props.thinking) || t('Not set', '未设置'))
function showPreview(e: Event) {
  const i = (e.target as HTMLInputElement).valueAsNumber
  // Returning to the starting value can end a drag without a change event.
  preview.value = props.levels[i] === props.thinking ? undefined : i
}
function commit(e: Event) {
  const level = props.levels[(e.target as HTMLInputElement).valueAsNumber]
  preview.value = undefined
  if (level && !props.busy && level !== props.thinking) emit('level', level)
}

function speedLabel(row: FastRow, level: string) {
  if (!row.chooseNative) return level + ' ' + codexMultiplier(level)
  return level === 'auto' ? t('auto · use thread setting', 'auto · 跟随会话') : level
}

// Stop positions are measured between the thumb's centres at both ends.
const ratio = computed(() => props.levels.length > 1 ? Math.max(0, index.value) / (props.levels.length - 1) : 0)
</script>

<template>
  <div
    v-if="levels.length"
    class="border-t border-line px-3 py-2"
    :class="focused === 'thinking' && 'bg-selected text-selected-fg'"
    :data-focused="focused === 'thinking' || undefined"
    data-testid="thinking-levels"
    @keydown="emit('focusRow', 'thinking')"
  >
    <div class="flex items-center justify-between gap-2">
      <span class="text-caption font-medium uppercase tracking-wide text-muted">{{ t('Thinking', '思考档位') }}</span>
      <button v-if="levels.length === 1 && index < 0" class="rounded-full border border-line px-2 font-mono text-meta text-muted transition-colors hover:border-accent hover:text-accent" :disabled="busy" @click="emit('level', levels[0])">{{ oneLine(levels[0]) }}</button>
      <span v-else class="min-w-0 truncate rounded-full px-2 font-mono text-meta font-medium" :class="index >= 0 ? 'bg-accent-soft text-accent' : 'text-muted'">{{ value }}</span>
    </div>
    <div v-if="levels.length > 1" class="relative mt-1 flex h-8 items-center [--thumb:1.125rem] max-md:h-10" :class="busy && 'opacity-50'">
      <!-- A slim track inside a taller hit area; stops span the travel of the
           thumb's centre (inset by its radius), not the outer edges. -->
      <div aria-hidden="true" class="relative h-3 w-full rounded-full bg-meter-track">
        <div v-if="index >= 0" class="absolute inset-y-0 left-0 rounded-full bg-accent" :style="{ width: `calc(var(--thumb) / 2 + (100% - var(--thumb)) * ${ratio})` }" />
        <div class="absolute inset-y-0 inset-x-[calc(var(--thumb)/2)] flex items-center justify-between">
          <span v-for="(level, i) in levels" :key="level" class="-mx-[2px] size-1 rounded-full" :class="i <= index ? 'bg-on-accent/70' : 'bg-muted/60'" />
        </div>
      </div>
      <input
        type="range" min="0" :max="levels.length - 1" step="1" :value="Math.max(0, index)" :disabled="busy"
        class="thinking-slider absolute inset-0 h-full w-full cursor-pointer appearance-none rounded-full bg-transparent disabled:cursor-default"
        :aria-label="t('Thinking level', '思考档位')" :aria-valuetext="value"
        @input="showPreview" @pointercancel="preview = undefined"
        @change="commit" @click="index < 0 && commit($event)"
      />
    </div>
  </div>

  <div
    v-if="fast"
    class="border-t border-line px-3 py-2"
    :class="focused === 'fast' && 'bg-selected text-selected-fg'"
    :data-focused="focused === 'fast' || undefined"
    data-testid="fastmode"
    @keydown="emit('focusRow', 'fast')"
  >
    <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">Fastmode</div>
    <div class="flex flex-wrap gap-1">
      <button
        v-for="level in fast.levels"
        :key="level"
        class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors max-md:px-3 max-md:py-2"
        :class="level === fast.value ? 'border-accent bg-accent-soft font-medium text-accent' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
        :disabled="busy"
        :aria-pressed="level === fast.value"
        :data-speed="level"
        @click="(fast.chooseNative ?? chooseFast)(level)"
      >
        {{ speedLabel(fast, level) }}
      </button>
    </div>
  </div>

  <div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-3 py-1.5 text-caption text-dim" :class="!staged && 'max-sm:hidden'" data-testid="model-hints">
    <span v-if="staged" class="mr-auto">{{ t('Applies on first send', '首次发送时生效') }}</span>
    <span class="whitespace-nowrap max-sm:hidden"><kbd class="mr-1 font-sans font-medium text-muted">Space</kbd>{{ t('apply', '应用') }}</span>
    <span class="whitespace-nowrap max-sm:hidden"><kbd class="mr-1 font-sans font-medium text-muted">Enter</kbd>{{ t('done', '确认') }}</span>
  </div>
</template>

<style scoped>
/* Put the keyboard focus ring on the thumb, not the larger touch target. */
.thinking-slider:focus-visible {
  outline: none;
  --thumb-outline: 2px solid var(--mg-focus);
}
.thinking-slider::-webkit-slider-thumb {
  appearance: none;
  box-sizing: border-box;
  outline: var(--thumb-outline, none);
  outline-offset: 2px;
  width: var(--thumb);
  height: var(--thumb);
  border: 2px solid var(--mg-accent);
  border-radius: 50%;
  background: var(--mg-on-accent);
  box-shadow: 0 1px 3px var(--mg-shadow);
}
.thinking-slider::-moz-range-thumb {
  box-sizing: border-box;
  outline: var(--thumb-outline, none);
  outline-offset: 2px;
  width: var(--thumb);
  height: var(--thumb);
  border: 2px solid var(--mg-accent);
  border-radius: 50%;
  background: var(--mg-on-accent);
  box-shadow: 0 1px 3px var(--mg-shadow);
}
</style>
