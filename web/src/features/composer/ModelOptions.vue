<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { chooseFast } from './actions'
import { codexMultiplier, type FastRow } from './models'

const props = defineProps<{ levels: string[]; thinking: string; busy: boolean; fast: FastRow | null; staged: boolean; scopeHint?: string }>()
const emit = defineEmits<{ level: [string] }>()

function speedLabel(row: FastRow, level: string) {
  if (!row.chooseNative) return level + ' ' + codexMultiplier(level)
  return level === 'auto' ? t('auto · use thread setting', 'auto · 跟随会话') : level
}
const groups = computed(() => {
  const thinking = {
    id: 'thinking', label: t('Thinking', '思考档位'), levels: props.levels, value: props.thinking,
    option: (level: string) => oneLine(level), choose: (level: string) => emit('level', level),
  }
  const groups = props.levels.length ? [thinking] : []
  const fast = props.fast
  if (fast) groups.push({
    id: 'fast', label: 'Fastmode', levels: fast.levels, value: fast.value,
    option: level => speedLabel(fast, level), choose: fast.chooseNative ?? chooseFast,
  })
  return groups
})
</script>

<template>
    <div v-for="g in groups" :key="g.id" class="border-t border-line px-3 py-2" :data-testid="g.id === 'fast' ? 'fastmode' : undefined">
      <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">{{ g.label }}</div>
      <div class="flex flex-wrap gap-1" :data-testid="g.id === 'thinking' ? 'thinking-levels' : undefined">
        <button
          v-for="level in g.levels"
          :key="level"
          class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors max-md:px-3 max-md:py-2"
          :class="level === g.value ? 'border-accent bg-accent-soft text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
          :disabled="busy"
          :aria-pressed="level === g.value"
          :data-level="g.id === 'thinking' ? level : undefined"
          :data-speed="g.id === 'fast' ? level : undefined"
          @click="g.choose(level)"
        >
          {{ g.option(level) }}
        </button>
      </div>
    </div>

    <div class="border-t border-line px-3 py-1.5 text-caption text-dim">
      <span v-if="staged">{{ t('Applies on first send', '首次发送时生效') }}<span class="hidden sm:inline"> · </span></span>
      <span class="hidden sm:inline">{{ t('↑↓ model · Enter apply · ←→ thinking', '↑↓ 模型 · Enter 应用 · ←→ 思考档位') }}<template v-if="scopeHint"> · {{ scopeHint }}</template></span>
    </div>
</template>
