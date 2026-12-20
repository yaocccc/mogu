<script setup lang="ts">
import { computed } from 'vue'
import { COLUMN_CLASS } from '@/ext'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { Icon } from '@/ui'
import { ui } from '@/stores/ui'
import TranscriptSkeleton from './TranscriptSkeleton.vue'
import SidebarRowsSkeleton from '@/features/sidebar/SidebarRowsSkeleton.vue'
import { skeletonSections } from '@/features/sidebar/sections'

const groups = computed(skeletonSections)
</script>

<template>
  <div
    role="status" data-testid="app-skeleton"
    class="flex h-full overflow-hidden bg-bg" :class="ui.sidebarSide === 'right' && 'flex-row-reverse'"
  >
    <span class="sr-only">{{ t('Connecting…', '正在连接…') }}</span>
    <div
      v-if="!narrow && !ui.sidebarHidden" aria-hidden="true"
      class="mg-sidebar shrink-0 overflow-hidden border-line" :class="ui.sidebarSide === 'right' ? 'border-l' : 'border-r'"
      :style="{ width: ui.sidebarWidth + 'px' }"
    >
      <div class="flex h-full flex-col pb-10 motion-safe:animate-pulse max-md:pb-11">
        <div class="mx-1 flex h-bar shrink-0 items-center gap-2 pl-1">
          <div class="mx-2 size-5 rounded bg-line" />
          <div class="flex-1 space-y-2">
            <div class="h-3 w-1/2 rounded bg-line" />
            <div class="h-2 w-4/5 rounded bg-line" />
          </div>
          <div v-for="i in 2" :key="i" class="mx-1.5 size-4 rounded bg-line last:mr-2.5" />
        </div>
        <div class="flex min-h-0 flex-1 flex-col overflow-hidden px-1">
          <template v-for="group in groups" :key="group.id">
            <div v-if="group.kind === 'divider'" class="mt-auto" data-sidebar-skeleton="divider" />
            <div
              v-else :data-sidebar-skeleton="group.id" class="mg-sidebar-part overflow-hidden"
              :class="{
                'mg-sidebar-group': group.kind === 'checklist',
                'shrink-0': !group.rows && (group.kind === 'active' || group.kind === 'recent'),
                'min-h-[calc(--spacing(11)+var(--spacing-row))]': group.rows && (group.kind === 'active' || group.kind === 'recent'),
                'max-h-max flex-1': group.kind === 'recent' && group.rows,
                'py-1': group.kind === 'plugin',
              }"
            >
              <div class="flex items-center gap-2 pl-3 pr-2.5" :class="group.kind === 'plugin' ? 'h-6' : 'h-11'">
                <div class="h-2.5 w-1/4 rounded bg-line" />
                <div v-if="group.kind === 'active' || group.kind === 'checklist'" class="h-2.5 w-6 rounded bg-line" />
              </div>
              <SidebarRowsSkeleton v-if="group.rows" class="animate-none!" :kind="group.kind" :rows="group.rows" />
            </div>
          </template>
        </div>
      </div>
    </div>
    <div aria-hidden="true" class="relative flex min-w-0 flex-1 flex-col">
      <div v-if="narrow" class="mg-header-glass gap-1 px-2 text-dim" data-testid="floating-skeleton">
        <div class="grid size-10 place-items-center">
          <Icon name="menu" :size="20" :stroke="2.4" />
        </div>
        <div class="flex h-10 items-center gap-1.5 px-1.5" data-testid="skeleton-title">
          <span class="h-3 w-20 rounded bg-line" />
          <Icon name="chevron-down" :size="14" />
        </div>
        <span class="ml-auto h-2.5 w-12 rounded bg-line" />
      </div>
      <div v-else class="mg-header-glass gap-3 px-3">
        <div class="size-5 rounded bg-line" />
        <div class="h-3 w-1/4 max-w-48 rounded bg-line" />
        <Icon name="chevron-down" :size="14" class="mr-auto text-dim" />
      </div>
      <div class="mg-message-area min-h-0 flex-1"><TranscriptSkeleton /></div>
      <div class="shrink-0 pt-1" :class="[COLUMN_CLASS, narrow ? 'pb-2' : 'pb-4']">
        <div
          class="flex items-center rounded-composer border border-line bg-surface p-1.5 shadow-soft max-md:grid max-md:grid-cols-[auto_1fr_auto_auto] md:gap-x-1.5 md:p-2" data-testid="composer-skeleton"
        >
          <div class="mx-2 size-4 rounded bg-line max-md:mx-3" />
          <div class="mr-auto h-4 w-1/4 max-w-32 rounded bg-line max-md:order-first max-md:col-span-full max-md:mb-2 max-md:ml-[15px] max-md:mt-3" />
          <div class="col-start-3 mx-2 h-4 w-24 rounded bg-line" />
          <div :class="narrow ? 'mg-control-glass order-2 size-10 bg-accent/25' : 'size-8 rounded-full bg-line'" />
        </div>
      </div>
    </div>
  </div>
</template>
