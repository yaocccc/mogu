<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import DisplayTabBar from './DisplayTabBar.vue'
import type { DisplayTab } from '@/protocol/types'

const props = defineProps<{ tabs: DisplayTab[]; label?: string }>()
const id = useId()
const selected = ref<string>()
const active = computed(() => props.tabs.find(tab => tab.key === selected.value) ?? props.tabs[0])
</script>

<template>
  <div class="min-w-0">
    <DisplayTabBar :tabs="tabs" :label="label" :active="active" :id-base="id" @select="selected = tabs[$event].key" />
    <div v-for="(tab, i) in tabs" :hidden="tab !== active" :id="id + '-panel-' + i" :key="tab.key"
      role="tabpanel" :aria-labelledby="id + '-tab-' + i" tabindex="0" class="mt-2">
      <slot :tab="tab" />
    </div>
  </div>
</template>
