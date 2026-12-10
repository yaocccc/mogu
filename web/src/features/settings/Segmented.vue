<script setup lang="ts" generic="T extends string">
defineProps<{ modelValue: T; options: { value: T; label: string }[] }>()
const emit = defineEmits<{ 'update:modelValue': [T] }>()
</script>

<template>
  <div class="inline-flex rounded-lg border border-line bg-bg p-0.5" role="radiogroup">
    <button
      v-for="o in options"
      :key="o.value"
      role="radio"
      :aria-checked="o.value === modelValue"
      class="rounded-md px-3 py-1 text-sm"
      :class="o.value === modelValue ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:text-fg'"
      @click="emit('update:modelValue', o.value)"
    >
      {{ o.label }}
    </button>
  </div>
</template>
