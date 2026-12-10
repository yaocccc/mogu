<script setup lang="ts">
import type { OtherBlock } from './blocks'
import { t } from '@/lib/i18n'
import ImageStrip from './ImageStrip.vue'

/** Any other role (custom extension messages, future roles): its name and text, as plain text. */
defineProps<{ block: OtherBlock }>()
</script>

<template>
  <div class="mb-5 rounded-xl border border-dashed border-line px-3.5 py-2.5" :data-role="block.item.role" :data-id="block.item.id">
    <p class="mb-1 text-[11px] font-medium uppercase tracking-wider text-dim">{{ block.item.role || t('notice', '通知') }}</p>
    <div v-if="block.item.text || block.item.thinking" class="whitespace-pre-wrap break-words text-[13px] text-muted">{{ block.item.text || block.item.thinking }}</div>
    <ImageStrip v-if="block.item.images?.length" class="mt-2" :images="block.item.images" />
  </div>
</template>
