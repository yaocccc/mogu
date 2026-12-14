<script setup lang="ts">
import { computed } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { pluginSidebarOf } from '@/stores/daemon'
import { browsing } from '@/stores/workspace'

/** Most body lines one item shows; the daemon enforces the same limit. */
const LINES = 4

/**
 * Read-only plain text from daemon plugins (plugins.sidebarChanged). Items
 * belong to the daemon the sidebar is browsing; nothing here is clickable,
 * and text is never rendered as HTML or Markdown.
 */
const items = computed(() =>
  pluginSidebarOf(browsing.value.info)
    .map(c => ({ id: c.id, title: oneLine(c.title), lines: plainLines(c.text).split('\n').slice(0, LINES) }))
    .filter(c => c.lines.some(l => l.trim() !== '')),
)
</script>

<template>
  <!-- At most a fifth of the visible height (less with a keyboard open), and
       it yields first when the sidebar is short: the list and footer stay
       reachable, the items scroll inside. -->
  <section v-if="items.length" class="max-h-[min(12rem,calc(var(--mg-viewport-height)*0.2))] min-h-0 shrink overflow-y-auto overscroll-contain border-t border-line px-2 pb-2 pt-2.5" data-testid="plugin-sidebar">
    <div v-for="c in items" :key="c.id" class="pb-1.5 last:pb-0" data-testid="plugin-sidebar-item" :data-id="c.id">
      <h2 class="flex h-6 min-w-0 items-center pl-5 pr-2.5 text-caption font-semibold uppercase tracking-wider text-dim">
        <span class="min-w-0 flex-1 truncate" :title="c.title" data-testid="plugin-sidebar-title">{{ c.title }}</span>
      </h2>
      <p class="pl-5 pr-2.5 text-meta text-muted" data-testid="plugin-sidebar-text">
        <span v-for="(l, i) in c.lines" :key="i" class="block truncate whitespace-pre" :title="l">{{ l || '\u00a0' }}</span>
      </p>
    </div>
  </section>
</template>
