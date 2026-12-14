<script setup lang="ts">
import { COLUMN_CLASS } from '@/ext'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { ui } from '@/stores/ui'
import TranscriptSkeleton from './TranscriptSkeleton.vue'
</script>

<template>
  <div
    role="status" data-testid="app-skeleton"
    class="flex h-full overflow-hidden bg-bg" :class="ui.sidebarSide === 'right' && 'flex-row-reverse'"
  >
    <span class="sr-only">{{ t('Connecting…', '正在连接…') }}</span>
    <div
      v-if="!narrow && !ui.sidebarHidden" aria-hidden="true"
      class="shrink-0 overflow-hidden border-line bg-panel px-4" :class="ui.sidebarSide === 'right' ? 'border-l' : 'border-r'"
      :style="{ width: ui.sidebarWidth + 'px' }"
    >
      <div class="motion-safe:animate-pulse">
        <div class="flex h-bar items-center justify-between">
          <div class="h-4 w-1/3 rounded bg-line" />
          <div class="size-5 rounded bg-line" />
        </div>
        <div class="my-3 h-9 rounded-control bg-line" />
        <div v-for="n in 2" :key="n" class="mt-7 space-y-5">
          <div class="h-2.5 w-1/4 rounded bg-line" />
          <div v-for="w in ['w-3/4', 'w-1/2', 'w-2/3', 'w-3/5']" :key="w" class="h-3 rounded bg-line" :class="w" />
        </div>
      </div>
    </div>
    <div aria-hidden="true" class="flex min-w-0 flex-1 flex-col">
      <div class="flex h-bar shrink-0 items-center gap-3 border-b border-line px-3">
        <div class="size-5 rounded bg-line" />
        <div class="mr-auto h-3 w-1/4 max-w-48 rounded bg-line" />
        <div class="size-5 rounded bg-line" />
      </div>
      <div class="min-h-0 flex-1"><TranscriptSkeleton /></div>
      <div class="shrink-0 pb-2 pt-1 sm:pb-4" :class="COLUMN_CLASS">
        <div class="flex h-20 items-end gap-2 rounded-bubble border border-line bg-surface p-3 shadow-soft sm:h-24">
          <div class="size-5 rounded-full bg-line" />
          <div class="mr-auto h-4 w-1/4 max-w-32 rounded bg-line" />
          <div class="size-7 rounded-full bg-line" />
        </div>
      </div>
    </div>
  </div>
</template>
