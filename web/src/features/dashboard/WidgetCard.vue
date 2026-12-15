<script setup lang="ts">
import { Icon } from '@/ui'
import { isBuiltin, widgets, widgetName, type WidgetId } from './layout'

/** Frame of one dashboard widget: icon, title, optional scope on the right. */
defineProps<{ id: WidgetId; title?: string; scope?: string }>()
</script>

<template>
  <section class="flex min-w-0 flex-col rounded-card border border-line bg-surface px-4 pt-3.5 pb-4" :data-testid="'widget-' + id">
    <header class="mb-3 flex min-w-0 items-center gap-2 text-[12px]">
      <slot name="icon">
        <Icon :name="isBuiltin(id) ? widgets[id].icon : id.startsWith('meter:') ? 'gauge' : 'sparkles'" :size="14" class="shrink-0 text-accent" />
      </slot>
      <h3 class="truncate font-semibold tracking-wide text-fg" :class="{ uppercase: isBuiltin(id) }">{{ title ?? widgetName(id) }}</h3>
      <span v-if="scope" class="ml-auto shrink-0 truncate pl-2 tabular-nums text-dim">{{ scope }}</span>
    </header>
    <div class="min-w-0 flex-1 text-[13px]">
      <slot />
    </div>
  </section>
</template>
