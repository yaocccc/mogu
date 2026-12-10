<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Modal } from '@/ui'

/** An image at full size (opened from a thumbnail). `src` is a checked data: URL. */
defineProps<{ src: string; label?: string }>()
const emit = defineEmits<{ close: [] }>()
</script>

<template>
  <Modal :title="label || t('Image', '图片')" width="min(92vw, 960px)" @close="emit('close')">
    <div class="flex items-center justify-center" data-testid="image-viewer">
      <img :src="src" :alt="label || t('Image', '图片')" class="max-h-[78vh] w-auto min-w-[min(100%,16rem)] max-w-full rounded-control object-contain [image-rendering:auto]" />
    </div>
  </Modal>
</template>
