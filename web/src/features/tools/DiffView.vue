<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import type { DiffRow } from './diff'

/** Added and removed lines with optional line numbers (all plain text). */
const props = withDefaults(defineProps<{ rows: DiffRow[]; maxHeight?: string; limit?: number }>(), { maxHeight: '', limit: 0 })

const shown = computed(() => (props.limit > 0 ? props.rows.slice(0, props.limit) : props.rows))
const hidden = computed(() => props.rows.length - shown.value.length)
const numbered = computed(() => props.rows.some((r) => r.old || r.new))

function number(r: DiffRow): string {
  const n = r.kind === '-' ? r.old : r.kind === '+' ? r.new : r.old || r.new
  return n ? String(n) : ''
}
</script>

<template>
  <div class="overflow-auto font-mono text-xs leading-5" :style="maxHeight ? { maxHeight } : undefined" data-testid="diff-view">
    <div class="min-w-max py-1.5">
      <div
        v-for="(r, i) in shown"
        :key="i"
        class="flex whitespace-pre"
        :class="{
          'bg-success-soft': r.kind === '+',
          'bg-danger-soft': r.kind === '-',
        }"
        :data-kind="r.kind"
      >
        <span v-if="numbered" class="w-12 shrink-0 select-none pr-2 text-right text-dim tabular-nums">{{ number(r) }}</span>
        <span
          class="w-5 shrink-0 select-none text-center"
          :class="r.kind === '+' ? 'text-success' : r.kind === '-' ? 'text-danger' : 'text-dim'"
        >{{ r.kind === '@' ? '' : r.kind }}</span>
        <span class="pr-3" :class="r.kind === '@' ? 'italic text-dim' : 'text-fg'">{{ r.text }}</span>
      </div>
      <div v-if="hidden > 0" class="px-3 pt-1 text-[11px] text-dim" data-testid="more-lines">… {{ t(hidden + ' more lines', '还有 ' + hidden + ' 行') }}</div>
    </div>
  </div>
</template>
