<script setup lang="ts">
import { computed } from 'vue'
import { workingParts } from '@/lib/working'
import { daemonNow } from '@/stores/daemon'
import { tabMeta, type Tab } from '@/stores/sessions'
import { useClock } from '@/ui/timing'

const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const now = useClock(1000, daemonNow, () => !!meta.value?.working?.active)
const run = computed(() => {
  const w = meta.value?.working
  return w?.active ? workingParts(w, now.value, true) : []
})
</script>

<template>
  <div
    class="flex h-7 min-w-0 items-center gap-1.5 font-mono text-meta text-muted tabular-nums"
    role="status" data-testid="task-metrics"
  >
    <template v-if="run.length > 1">
      <span class="truncate" data-testid="task-stats">{{ run.slice(0, -1).join(' · ') }}</span>
      <span aria-hidden="true">·</span>
    </template>
    <span class="shrink-0" data-testid="task-time">{{ run.at(-1) ?? '…' }}</span>
  </div>
</template>
