<script setup lang="ts">
import { computed } from 'vue'
import type { Image } from '@/protocol/types'
import { openLayer } from '@/stores/ui'
import { t } from '@/lib/i18n'
import { displayImages } from '@/lib/images'
import ImageViewer from './ImageViewer.vue'

/** Thumbnails of a message's images; a click opens the image at full size. */
const props = withDefaults(defineProps<{ images?: Image[]; align?: 'left' | 'right' }>(), { images: () => [], align: 'left' })
const shown = computed(() => displayImages(props.images))
const skipped = computed(() => (props.images?.length ?? 0) - shown.value.length)

function open(src: string, n: number) {
  openLayer(ImageViewer, { src, label: t('Image ' + n, '图片 ' + n) })
}
</script>

<template>
  <div v-if="images.length" class="flex flex-wrap gap-2" :class="align === 'right' && 'justify-end'" data-testid="images">
    <button
      v-for="img in shown"
      :key="img.index"
      class="overflow-hidden rounded-control border border-line bg-code transition hover:border-line-strong focus-visible:border-accent"
      :title="t('Open image', '查看图片')"
      data-testid="image-thumb"
      @click="open(img.src, img.index + 1)"
    >
      <img :src="img.src" :alt="t('Image ' + (img.index + 1), '图片 ' + (img.index + 1))" class="block h-28 max-w-[14rem] object-cover" loading="lazy" />
    </button>
    <span v-if="skipped > 0" class="self-center text-meta text-dim">{{ t(skipped + ' image(s) not shown', skipped + ' 张图片无法显示') }}</span>
  </div>
</template>
