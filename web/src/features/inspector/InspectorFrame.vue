<script setup lang="ts">
import { computed } from 'vue'
import { backInspector, closeInspector, ui } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'

/**
 * The details pane: a stack of pages (ui.inspector). Only the top page is
 * shown, but the pages below stay mounted, so a Worker task page keeps its
 * place and keeps reading while a tool opened from it is on top. Back (or
 * Esc, handled by the shell) closes the top page; × closes the pane. Text
 * in the pane can be selected and copied. The pane never touches the
 * conversation's scroll position or draft.
 */
const top = computed(() => ui.inspector[ui.inspector.length - 1] ?? null)
const depth = computed(() => ui.inspector.length)
</script>

<template>
  <div v-if="top" class="flex h-full flex-col" data-testid="inspector" :data-depth="depth">
    <header class="flex h-bar shrink-0 items-center gap-1 border-b border-line px-2">
      <button
        v-if="depth > 1"
        class="flex shrink-0 items-center gap-1 rounded-control px-2 py-1 text-meta text-muted hover:bg-hover hover:text-fg"
        :title="t('Back (Esc)', '返回（Esc）')"
        data-testid="inspector-back"
        @click="backInspector"
      >
        <Icon name="back" :size="14" /> {{ t('Back', '返回') }}
      </button>
      <h2 class="min-w-0 flex-1 truncate px-2 text-ui font-medium" :title="top.title" data-testid="inspector-title">{{ top.title }}</h2>
      <button
        class="shrink-0 rounded-control p-1.5 text-muted hover:bg-hover hover:text-fg"
        :title="depth > 1 ? t('Close all', '全部关闭') : t('Close (Esc)', '关闭（Esc）')"
        data-testid="inspector-close"
        @click="closeInspector"
      >
        <Icon name="x" />
      </button>
    </header>
    <div class="relative min-h-0 flex-1">
      <div
        v-for="(page, i) in ui.inspector"
        v-show="i === depth - 1"
        :key="page.key + ':' + i"
        class="absolute inset-0 overflow-y-auto select-text"
        :data-page="page.key"
      >
        <component :is="page.component" v-bind="page.props ?? {}" />
      </div>
    </div>
  </div>
</template>
