<script setup lang="ts">
import { computed } from 'vue'
import { resolveBrandMark } from './brandMarks'

const props = withDefaults(defineProps<{
  logo?: string | null
  size?: number
}>(), { size: 15 })

const mark = computed(() => resolveBrandMark(props.logo))
</script>

<template>
  <svg
    v-if="mark"
    :width="size"
    :height="size"
    :viewBox="mark.viewBox"
    fill="currentColor"
    :fill-rule="mark.fillRule"
    :clip-rule="mark.fillRule"
    class="shrink-0"
    aria-hidden="true"
    data-testid="brand-icon"
    :data-logo="logo"
  >
    <path v-for="(d, i) in mark.paths" :key="i" :d="d" />
  </svg>
</template>
