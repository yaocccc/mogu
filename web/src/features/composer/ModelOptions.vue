<script setup lang="ts">
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { chooseFast } from './actions'
import { codexMultiplier, type FastRow } from './models'

defineProps<{ levels: string[]; thinking: string; busy: boolean; fast: FastRow | null; staged: boolean; scopeHint?: string }>()
const emit = defineEmits<{ level: [string] }>()

function speedLabel(row: FastRow, level: string) {
  if (!row.chooseNative) return level + ' ' + codexMultiplier(level)
  return level === 'auto' ? t('auto · use thread setting', 'auto · 跟随会话') : level
}
</script>

<template>
    <div v-if="levels.length" class="border-t border-line px-3 py-2">
      <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">{{ t('Thinking', '思考档位') }}</div>
      <div class="flex flex-wrap gap-1" data-testid="thinking-levels">
        <button
          v-for="l in levels"
          :key="l"
          class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors"
          :class="l === thinking ? 'border-accent bg-accent-soft text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
          :disabled="busy"
          :aria-pressed="l === thinking"
          :data-level="l"
          @click="emit('level', l)"
        >
          {{ oneLine(l) }}
        </button>
      </div>
    </div>

    <div v-if="fast" class="border-t border-line px-3 py-2" data-testid="fastmode">
      <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">Fastmode</div>
      <div class="flex flex-wrap gap-1">
        <button
          v-for="l in fast.levels"
          :key="l"
          class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors"
          :class="l === fast.value ? 'border-accent bg-accent-soft text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
          :aria-pressed="l === fast.value"
          :disabled="busy"
          :data-speed="l"
          @click="fast.chooseNative ? fast.chooseNative(l) : chooseFast(l)"
        >
          {{ speedLabel(fast, l) }}
        </button>
      </div>
    </div>

    <div class="border-t border-line px-3 py-1.5 text-caption text-dim">
      <span v-if="staged">{{ t('Applies on first send', '首次发送时生效') }}<span class="hidden sm:inline"> · </span></span>
      <span class="hidden sm:inline">{{ t('↑↓ model · Enter apply · ←→ thinking', '↑↓ 模型 · Enter 应用 · ←→ 思考档位') }}<template v-if="scopeHint"> · {{ scopeHint }}</template></span>
    </div>
</template>
