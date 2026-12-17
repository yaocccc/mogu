<script setup lang="ts">
import { computed } from 'vue'
import type { DisplayTimer } from '@/protocol/types'
import { duration } from '@/lib/format'
import { daemonNow } from '@/stores/daemon'
import { useClock } from '@/ui/timing'

const props = defineProps<{ timer: DisplayTimer }>()
const now = useClock(1000, daemonNow, () => !props.timer.finishedAt)
const elapsed = computed(() => Math.round(((props.timer.finishedAt || now.value) - props.timer.startedAt) / 1000))
</script>

<template>
  <!-- Compact: 12m55s. -->
  <span class="shrink-0 whitespace-nowrap text-caption text-dim tabular-nums">{{ duration(elapsed * 1000).replace(' ', '') }}</span>
</template>
