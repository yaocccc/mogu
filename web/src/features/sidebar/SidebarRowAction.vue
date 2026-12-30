<script setup lang="ts">
import { ActionMenu, Icon, type MenuEntry } from '@/ui'

defineProps<{
  current?: boolean
  actionsTestid?: string
  menu: { entries: MenuEntry[]; label: string; testid: string }
}>()
</script>

<template>
  <!-- On touch, menu triggers are reached by long press. -->
  <span
    class="pointer-events-none absolute inset-y-0 right-0 flex items-center pr-1 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100 has-[[aria-expanded=true]]:pointer-events-auto has-[[aria-expanded=true]]:opacity-100 max-md:pointer-events-none! max-md:opacity-100"
    :data-testid="actionsTestid"
  >
    <span class="absolute inset-y-0 -left-6 right-0 rounded-r-control bg-panel [mask-image:linear-gradient(to_right,transparent,black_24px)] max-md:hidden" aria-hidden="true">
      <span class="absolute inset-0 rounded-r-control" :class="current ? 'bg-selected' : 'bg-hover'" />
    </span>
    <ActionMenu
      v-bind="menu"
      class="relative [&>button]:grid [&>button]:size-6 [&>button]:place-items-center max-md:[&>button]:size-10"
    >
      <template #icon><Icon name="dots" :size="18" :stroke="2.8" class="text-fg" /></template>
    </ActionMenu>
  </span>
</template>
