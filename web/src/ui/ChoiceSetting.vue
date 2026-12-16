<script setup lang="ts" generic="T extends string | boolean | number">
defineProps<{ label: string; hint?: string; value: T; options: readonly (readonly [NoInfer<T>, string])[] }>()
defineEmits<{ select: [T] }>()
</script>

<template>
  <div class="flex flex-wrap items-center justify-between gap-2">
    <span :title="hint">{{ label }}</span>
    <div class="inline-flex rounded-lg border border-line bg-bg p-0.5" role="radiogroup" :aria-label="label">
      <button
        v-for="[option, text] in options"
        :key="String(option)"
        role="radio"
        :aria-checked="value === option"
        class="rounded-md px-3 py-1 text-sm"
        :class="value === option ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:text-fg'"
        @click="$emit('select', option)"
      >
        {{ text }}
      </button>
    </div>
  </div>
</template>
