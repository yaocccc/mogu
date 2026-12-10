<script setup lang="ts">
import { computed } from 'vue'
import type { Dialog } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import { fractionLeft, secondsLeft } from './pending'

/** Time left to answer a dialog (on the daemon's clock), with a thin bar. */
const props = defineProps<{ dialog: Dialog; now: number }>()
const left = computed(() => secondsLeft(props.dialog, props.now))
const share = computed(() => fractionLeft(props.dialog, props.now))
</script>

<template>
  <div v-if="left !== null" class="flex shrink-0 items-center gap-2" data-testid="dialog-countdown">
    <span
      class="flex items-center gap-1 rounded-full px-2 py-0.5 text-meta font-medium tabular-nums"
      :class="left <= 5 ? 'bg-warning-soft text-warning' : 'bg-hover text-muted'"
      :title="t('Time left to answer', '剩余作答时间')"
    >
      <Icon name="clock" :size="12" />
      {{ left }}s
    </span>
    <span class="relative hidden h-1 w-16 overflow-hidden rounded-full bg-hover sm:block" aria-hidden="true">
      <span
        class="absolute inset-y-0 left-0 rounded-full transition-[width] duration-200 ease-linear"
        :class="left <= 5 ? 'bg-warning' : 'bg-accent'"
        :style="{ width: (share ?? 0) * 100 + '%' }"
      />
    </span>
  </div>
</template>
