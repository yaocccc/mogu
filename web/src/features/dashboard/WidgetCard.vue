<script setup lang="ts">
import { Icon } from '@/ui'

/** Frame of one dashboard widget: icon, title, optional scope on the right. */
defineProps<{ icon: string; title: string; scope?: string; testid?: string }>()
</script>

<template>
  <section class="flex min-w-0 flex-col rounded-card border border-line bg-surface px-4 pt-3.5 pb-4" :data-testid="testid">
    <header class="mb-3 flex min-w-0 items-center gap-2 text-[12px]">
      <Icon :name="icon" :size="14" class="shrink-0 text-accent" />
      <h3 class="truncate font-semibold tracking-wide text-fg uppercase">{{ title }}</h3>
      <span v-if="scope" class="ml-auto shrink-0 truncate pl-2 text-dim">{{ scope }}</span>
    </header>
    <div class="min-w-0 flex-1 text-[13px]">
      <slot />
    </div>
  </section>
</template>
