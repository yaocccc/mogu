<script setup lang="ts">
import Icon from './Icon.vue'

withDefaults(
  defineProps<{
    variant?: 'primary' | 'secondary' | 'ghost' | 'danger'
    size?: 'sm' | 'md'
    icon?: string
    disabled?: boolean
    type?: 'button' | 'submit'
    title?: string
  }>(),
  { variant: 'secondary', size: 'md', type: 'button' },
)
</script>

<template>
  <button
    :type="type"
    :disabled="disabled"
    :title="title"
    class="inline-flex items-center justify-center gap-1.5 rounded-lg font-medium transition-colors select-none disabled:opacity-50"
    :class="[
      size === 'sm' ? 'h-7 px-2.5 text-xs' : 'h-9 px-3.5 text-sm',
      variant === 'primary' && 'bg-accent text-on-accent hover:opacity-90',
      variant === 'secondary' && 'border border-line bg-surface text-fg hover:bg-hover',
      variant === 'ghost' && 'text-muted hover:bg-hover hover:text-fg',
      variant === 'danger' && 'border border-line bg-surface text-danger hover:bg-danger-soft',
    ]"
  >
    <Icon v-if="icon" :name="icon" :size="size === 'sm' ? 14 : 16" />
    <slot />
  </button>
</template>
