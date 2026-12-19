<script setup lang="ts">
import { computed } from 'vue'
import { sidebarVisible } from '@/stores/pluginWidgets'
import { foldedChecklists as folded, sidebarCards } from './sections'
import PluginCardBody from '../plugins/PluginCardBody.vue'
import SectionHeading from './SectionHeading.vue'

const props = defineProps<{ section?: string; checklists?: boolean }>()
function toggle(id: string) {
  folded.value = folded.value.includes(id) ? folded.value.filter(key => key !== id) : [...folded.value, id]
}

const items = computed(() => sidebarCards.value.filter(c => sidebarVisible(c.id) &&
  (props.section ? 'sidebar:' + c.id === props.section : (c.content?.progress !== undefined) === props.checklists)))
const isChecklist = computed(() => items.value[0]?.content?.progress !== undefined)
const interactive = computed(() => items.value.some(item => item.content?.actions.size))
</script>

<template>
  <div
    v-if="isChecklist" class="mg-sidebar-part mg-sidebar-group overflow-y-auto overscroll-contain"
    data-testid="sidebar-checklists" data-scroll-indicator="long"
  >
    <section v-for="c in items" :key="c.id" :data-id="c.id" class="not-first:pt-1">
      <SectionHeading
        :id="'plugin-' + c.id" :label="c.title" :count="c.content?.progress"
        :folded="folded.includes(c.id)" @toggle="toggle(c.id)"
      />
      <div v-show="!folded.includes(c.id)">
        <PluginCardBody :card="c.card" sidebar />
      </div>
    </section>
  </div>
  <!-- Touch buttons need more room than plain text. Keep the footer and
       workspace list reachable and scroll inside this region. -->
  <section
    v-else-if="items.length" data-testid="plugin-sidebar" data-scroll-indicator="long"
    class="mg-sidebar-part max-h-[min(12rem,calc(var(--mg-viewport-height)*0.2))] min-h-0 shrink overflow-y-auto overscroll-contain py-1 pr-1"
    :class="interactive && 'max-md:max-h-[min(18rem,calc(var(--mg-viewport-height)*0.32))]'"
  >
    <div v-for="c in items" :key="c.id" class="pb-1.5 last:pb-0" data-testid="plugin-sidebar-item" :data-id="c.id">
      <h2 class="flex h-6 min-w-0 items-center pl-3 pr-2.5 text-caption font-semibold uppercase tracking-wider text-dim">
        <span class="min-w-0 flex-1 truncate" :title="c.title" data-testid="plugin-sidebar-title">{{ c.title }}</span>
      </h2>
      <PluginCardBody :card="c.card" sidebar>
        <p class="pl-3 pr-2.5 text-meta text-muted" data-testid="plugin-sidebar-text">
          <span v-for="(l, i) in c.lines" :key="i" class="block truncate whitespace-pre" :title="l">{{ l || '\u00a0' }}</span>
        </p>
      </PluginCardBody>
    </div>
  </section>
</template>
