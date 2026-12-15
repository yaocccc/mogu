<script setup lang="ts">
import { computed } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { pluginSidebarOf } from '@/stores/daemon'
import { sidebarVisible } from '@/stores/pluginWidgets'
import { browsing } from '@/stores/workspace'
import PluginCardBody from '../plugins/PluginCardBody.vue'

/** Plain-text fallback limit. Interactive rows scroll within the same panel. */
const LINES = 4

/**
 * Items belong to the daemon the sidebar is browsing. All text is plain,
 * including the labels on buttons bound by that daemon.
 */
const items = computed(() =>
  pluginSidebarOf(browsing.value.info)
    .filter(c => sidebarVisible(c.id))
    .map(c => ({ card: c, id: c.id, title: oneLine(c.title), lines: plainLines(c.text).split('\n').slice(0, LINES) }))
    .filter(c => c.lines.some(l => l.trim() !== '')),
)
const interactive = computed(() => browsing.value.info?.features?.includes('pluginActionsV1') &&
  items.value.some(item => item.card.actions?.length))
</script>

<template>
  <!-- Touch buttons need more room than plain text. Keep the footer and
       workspace list reachable and scroll inside this region. -->
  <section
    v-if="items.length" data-testid="plugin-sidebar"
    class="max-h-[min(12rem,calc(var(--mg-viewport-height)*0.2))] min-h-0 shrink overflow-y-auto overscroll-contain border-t border-line px-2 pb-2 pt-2.5"
    :class="interactive && 'max-md:max-h-[min(18rem,calc(var(--mg-viewport-height)*0.32))]'"
  >
    <div v-for="c in items" :key="c.id" class="pb-1.5 last:pb-0" data-testid="plugin-sidebar-item" :data-id="c.id">
      <PluginCardBody :card="c.card" sidebar>
        <template #heading="{ checklist }">
          <h2 v-if="!checklist || items.length > 1" class="flex h-6 min-w-0 items-center pl-4 pr-2.5 text-caption font-semibold uppercase tracking-wider text-dim">
            <span class="min-w-0 flex-1 truncate" :title="c.title" data-testid="plugin-sidebar-title">{{ c.title }}</span>
          </h2>
        </template>
        <p class="pl-4 pr-2.5 text-meta text-muted" data-testid="plugin-sidebar-text">
          <span v-for="(l, i) in c.lines" :key="i" class="block truncate whitespace-pre" :title="l">{{ l || '\u00a0' }}</span>
        </p>
      </PluginCardBody>
    </div>
  </section>
</template>
