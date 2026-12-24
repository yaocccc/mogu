<script setup lang="ts">
import { computed } from 'vue'
import type { OtherBlock } from './blocks'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import ImageStrip from './ImageStrip.vue'

/** Any other role (custom extension messages, future roles): its name and text, as plain text. */
const props = defineProps<{ block: OtherBlock }>()
const role = computed(() => oneLine(props.block.item.role) || t('notice', '通知'))
const text = computed(() => plainLines(props.block.item.text || props.block.item.thinking))
</script>

<template>
  <div class="mb-5 rounded-card border border-dashed border-line px-3.5 py-2.5" :data-role="block.item.role" :data-id="block.item.id">
    <p class="mb-1 text-caption font-medium uppercase tracking-wider text-dim">{{ role }}</p>
    <div v-if="text" class="whitespace-pre-wrap break-words text-ui text-muted">{{ text }}</div>
    <ImageStrip v-if="block.item.images?.length" class="mt-2" :images="block.item.images" />
  </div>
</template>
