<script lang="ts">
import { computed, inject, type InjectionKey } from 'vue'

export const toolRowKey: InjectionKey<{ grouped: boolean; meta: string; pin: (open: boolean) => void }> = Symbol('tool-row')
</script>

<script setup lang="ts">
import { t } from '@/lib/i18n'
import Icon from './Icon.vue'
import Spinner from './Spinner.vue'

// A missing open state indicates a direct link to details instead of a fold.
const props = defineProps<{
  name?: string
  fallbackName?: string
  icon: string
  status: 'running' | 'error' | 'done' | 'none' | 'interrupted'
  statusTitle?: string
  open: boolean | undefined
  title?: string
  meta?: string
  duration?: string
  /** Cards whose rows open their own details hide the header's View button. */
  noView?: boolean
  toggleTestid?: string
  /** Test id of the unfolded body (default tool-body). */
  bodyTestid?: string
}>()
const emit = defineEmits<{ toggle: []; view: [] }>()
const row = inject(toolRowKey, null)
const grouped = computed(() => row?.grouped)
const trailing = computed(() => grouped.value ? props.duration || row?.meta || props.meta : props.meta)
function activate() {
  if (props.open === undefined) return emit('view')
  row?.pin(!props.open)
  emit('toggle')
}
</script>

<template>
  <div
    class="overflow-hidden"
    :class="!grouped && ['rounded-bubble border bg-surface', status === 'error' ? 'border-danger/50' : 'border-line']"
    :data-tool="name"
    :data-status="status"
    :data-open="open === undefined ? undefined : String(open)"
    data-testid="tool-card"
  >
    <div class="group/row relative flex h-row items-center gap-2 px-3 text-ui transition-colors hover:bg-hover" :class="grouped ? !noView && 'md:hover:pr-10 md:focus-within:pr-10' : 'bg-hover/40'" data-testid="tool-head">
      <button
        class="flex min-w-0 flex-1 items-center gap-2 text-left after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-focus"
        :aria-expanded="open"
        :title="title"
        :data-testid="open === undefined ? undefined : toggleTestid || 'tool-toggle'"
        @click="activate"
      >
        <template v-if="!grouped">
          <Icon v-if="open !== undefined" :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
          <span v-else class="w-3 shrink-0" />
          <Icon :name="icon" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-muted'" />
        </template>
        <span class="shrink-0 whitespace-nowrap font-mono font-medium" :class="[status === 'error' && 'text-danger', grouped && 'max-w-[50%] truncate']">{{ name || fallbackName }}</span>
        <slot name="summary" />
      </button>
      <span
        v-if="trailing" class="shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums"
        :class="grouped ? 'max-w-[30%] truncate' : 'hidden sm:inline'"
      >{{ trailing }}</span>
      <span v-if="status === 'error'" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
      <span class="flex w-4 shrink-0 justify-center" :class="grouped && 'order-first'" :title="statusTitle" :data-testid="statusTitle ? 'tool-status' : undefined">
        <slot name="status">
          <Spinner v-if="status === 'running'" />
          <Icon v-else-if="status === 'error'" name="alert" :size="14" class="text-danger" :title="statusTitle ? undefined : t('Failed', '失败')" />
          <Icon v-else-if="status === 'done'" name="check" :size="14" class="text-success" />
          <Icon v-else name="stop" :size="12" class="text-dim" />
        </slot>
      </span>
      <button
        v-if="!noView"
        class="relative z-10 -mr-1 flex shrink-0 items-center gap-0.5 rounded-control px-1.5 py-0.5 text-meta text-dim hover:bg-hover hover:text-fg"
        :class="grouped && 'md:absolute md:right-3 md:opacity-0 md:group-hover/row:opacity-100 md:group-focus-within/row:opacity-100'"
        :title="t('View details', '查看详情')"
        data-testid="tool-view"
        @click.stop="$emit('view')"
      >
        <span v-if="!grouped" class="hidden whitespace-nowrap sm:inline">{{ t('View', '查看') }}</span>
        <Icon name="external" :size="12" />
      </button>
    </div>
    <!-- Every unfolded body shares one background and left edge (px-3 inside). -->
    <div v-if="open && $slots.default" class="border-t border-line bg-code text-left" :data-testid="bodyTestid || 'tool-body'">
      <slot />
    </div>
    <slot v-else />
  </div>
</template>
