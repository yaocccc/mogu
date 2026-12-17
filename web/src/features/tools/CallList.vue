<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { callState, seconds } from '@/lib/codemode'
import { oneLine, truncate } from '@/lib/format'
import { Icon, Spinner } from '@/ui'
import type { CodemodeCall } from './util'

/** Tool calls made by a codemode script, newest last. */
const props = withDefaults(defineProps<{ calls: CodemodeCall[]; limit?: number }>(), { limit: 0 })
const shown = computed(() => (props.limit > 0 ? props.calls.slice(-props.limit) : props.calls))
const hidden = computed(() => props.calls.length - shown.value.length)

const state = (c: CodemodeCall) => callState(c, true)
</script>

<template>
  <ul class="space-y-0.5 px-3 py-2 font-mono text-meta" data-testid="call-list">
    <li v-if="hidden" class="text-caption text-dim">… {{ t(hidden + ' earlier calls', '更早的 ' + hidden + ' 次调用') }}</li>
    <li
      v-for="(c, i) in shown"
      :key="i"
      class="flex min-w-0 items-center gap-2"
      :data-status="state(c)"
    >
      <span class="flex w-4 shrink-0 justify-center">
        <Spinner v-if="state(c) === 'running'" />
        <Icon v-else-if="state(c) === 'error'" name="alert" :size="12" class="text-danger" />
        <Icon v-else-if="state(c) === 'cancelled'" name="stop" :size="11" class="text-dim" />
        <Icon v-else name="check" :size="12" class="text-success" />
      </span>
      <span class="shrink-0 font-medium">{{ c.name }}</span>
      <span class="min-w-0 flex-1 truncate text-muted" :title="c.args">{{ truncate(oneLine(c.args), 160) }}</span>
      <span v-if="c.error" class="max-w-[40%] truncate text-danger" :title="c.error">{{ oneLine(c.error) }}</span>
      <span v-if="seconds(c.durationMs)" class="shrink-0 text-caption text-dim tabular-nums">{{ seconds(c.durationMs) }}</span>
    </li>
  </ul>
</template>
