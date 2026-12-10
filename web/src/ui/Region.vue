<script setup lang="ts">
import { computed, useAttrs } from 'vue'
import { regionComponents, type RegionId } from '@/ext'

/**
 * Renders what features registered for a region. Extra attributes are
 * passed to every component. `single` shows only the last registration.
 */
defineOptions({ inheritAttrs: false })
const props = defineProps<{ id: RegionId; single?: boolean }>()
const attrs = useAttrs()
const list = computed(() => {
  const all = regionComponents(props.id)
  return props.single ? all.slice(-1) : all
})
</script>

<template>
  <component :is="c" v-for="(c, i) in list" :key="i" v-bind="attrs" />
  <slot v-if="!list.length" />
</template>
