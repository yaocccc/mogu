<script setup lang="ts">
import { t } from '@/lib/i18n'
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'

// A missing open state indicates a direct link to details instead of a fold.
defineProps<{
  name?: string
  fallbackName?: string
  icon: string
  status: 'running' | 'error' | 'done' | 'none' | 'interrupted'
  statusTitle?: string
  open: boolean | undefined
  title?: string
  meta?: string
}>()
defineEmits<{ toggle: []; view: [] }>()
</script>

<template>
  <div
    class="overflow-hidden rounded-card border bg-surface"
    :class="status === 'error' ? 'border-danger/50' : 'border-line'"
    :data-tool="name"
    :data-status="status"
    :data-open="open === undefined ? undefined : String(open)"
    data-testid="tool-card"
  >
    <div class="relative flex h-row items-center gap-2 bg-hover/40 px-2.5 text-ui transition-colors hover:bg-hover" data-testid="tool-head">
      <button
        class="flex min-w-0 flex-1 items-center gap-2 text-left after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-focus"
        :aria-expanded="open"
        :title="title"
        :data-testid="open === undefined ? undefined : 'tool-toggle'"
        @click="open === undefined ? $emit('view') : $emit('toggle')"
      >
        <Icon v-if="open !== undefined" :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
        <span v-else class="w-3 shrink-0" />
        <Icon :name="icon" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-mono font-medium" :class="status === 'error' && 'text-danger'">{{ name || fallbackName }}</span>
        <slot name="summary" />
      </button>
      <span v-if="meta" class="hidden shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums sm:inline">{{ meta }}</span>
      <span v-if="status === 'error'" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
      <span class="flex w-4 shrink-0 justify-center" :title="statusTitle" :data-testid="statusTitle ? 'tool-status' : undefined">
        <Spinner v-if="status === 'running'" class="text-accent" />
        <Icon v-else-if="status === 'error'" name="alert" :size="14" class="text-danger" :title="statusTitle ? undefined : t('Failed', '失败')" />
        <Icon v-else-if="status === 'done'" name="check" :size="14" class="text-success" />
        <Icon v-else name="stop" :size="12" class="text-dim" />
      </span>
      <button
        class="relative z-10 -mr-1 flex shrink-0 items-center gap-0.5 rounded-control px-1.5 py-0.5 text-meta text-dim hover:bg-hover hover:text-fg"
        :title="t('View details', '查看详情')"
        data-testid="tool-view"
        @click.stop="$emit('view')"
      >
        <span class="hidden whitespace-nowrap sm:inline">{{ t('View', '查看') }}</span>
        <Icon name="external" :size="12" />
      </button>
    </div>
    <slot />
  </div>
</template>
