<script setup lang="ts">
import { ref } from 'vue'

defineOptions({ inheritAttrs: false })
defineProps<{ label: string; mono?: boolean; type?: 'password'; autocomplete?: 'url' | 'off' }>()
const model = defineModel<string>({ required: true })
const input = ref<HTMLInputElement>()
defineExpose({ focus: () => input.value?.focus() })
</script>

<template>
  <label class="block">
    <span class="mb-1 block text-xs font-medium text-muted">{{ label }}</span>
    <input
      ref="input" v-model="model" :type="type" :autocomplete="autocomplete ?? 'off'" spellcheck="false"
      class="h-9 w-full rounded-lg border border-line bg-bg px-3"
      :class="[mono && 'font-mono', 'text-[13px]', type === 'password' && 'tracking-widest', 'outline-none focus:border-accent']"
      v-bind="$attrs"
    />
  </label>
</template>
