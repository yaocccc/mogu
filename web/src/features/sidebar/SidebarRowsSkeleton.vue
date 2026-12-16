<script setup lang="ts">
import { t } from '@/lib/i18n'
import { RECENT_PREVIEW } from './history'

defineProps<{ kind: 'active' | 'recent' | 'checklist' | 'plugin'; rows?: number }>()
</script>

<template>
  <div class="space-y-px motion-safe:animate-pulse" role="status" :aria-label="t('Loading…', '正在加载…')">
    <div
      v-for="n in (kind === 'recent' ? RECENT_PREVIEW + 1 : rows)" :key="n"
      class="flex items-center gap-2 pl-3 pr-2.5" :class="kind === 'plugin' ? 'h-[18px]' : 'h-row max-md:h-11'" aria-hidden="true"
    >
      <span v-if="kind === 'checklist'" class="size-4 rounded-sm bg-line" />
      <span v-if="kind === 'recent' && n > RECENT_PREVIEW" class="h-2.5 w-20 rounded bg-line" />
      <template v-else>
        <span class="mr-auto h-2.5 rounded bg-line" :class="n % 2 ? 'w-3/5' : 'w-2/5'" />
        <span v-if="kind === 'recent'" class="h-2 w-7 rounded bg-line max-md:hidden" />
      </template>
    </div>
  </div>
</template>
