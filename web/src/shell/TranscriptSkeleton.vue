<script setup lang="ts">
import { COLUMN_CLASS } from '@/ext'
import { t } from '@/lib/i18n'
</script>

<template>
  <div
    role="status" data-testid="transcript-skeleton"
    class="h-full space-y-10 overflow-hidden mg-transcript-start pb-4 motion-safe:animate-pulse" :class="COLUMN_CLASS"
  >
    <span class="sr-only">{{ t('Loading session…', '正在加载会话…') }}</span>
    <div v-for="n in 2" :key="n" aria-hidden="true" class="space-y-4">
      <div class="mb-7 ml-auto h-10 rounded-bubble bg-hover" :class="n === 1 ? 'w-2/5' : 'w-1/3'" />
      <div class="h-3 w-4/5 rounded bg-line" />
      <div class="h-3 w-2/3 rounded bg-line" />
      <div class="h-3 rounded bg-line" :class="n === 1 ? 'w-1/3' : 'w-1/2'" />
    </div>
  </div>
</template>
