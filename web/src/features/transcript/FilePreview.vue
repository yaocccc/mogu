<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { t } from '@/lib/i18n'
import { Codes, Methods, type FSPreviewParams } from '@/protocol/types'
import { MoguError } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { Button, Modal } from '@/ui'
import { decodePreview, type Preview } from './filePreview'

const props = defineProps<{ params: FSPreviewParams; current: () => boolean }>()
const emit = defineEmits<{ close: [] }>()
const preview = shallowRef<Preview>()
const label = computed(() => preview.value?.path ?? props.params.path)
const failure = ref('')
const media = shallowRef<HTMLImageElement | HTMLIFrameElement>()
const ready = ref(false)
let pending = false
let disposed = false
const active = () => !disposed && props.current()

function message(reason: string) {
  switch (reason) {
    case 'too_large': return t('File too large to preview.', '文件过大，无法预览。')
    case 'unsupported': return t('Unsupported file format.', '不支持预览此文件格式。')
    case 'not_found': return t('File not found in the working directory.', '在工作目录中找不到文件。')
    default: return t('Could not preview this file.', '无法预览此文件。')
  }
}

async function load() {
  if (!active() || pending) return
  pending = true
  failure.value = ''
  try {
    const result = await call(Methods.FSPreview, props.params)
    if (active()) preview.value = decodePreview(result)
  } catch (e) {
    if (!active()) return
    failure.value = e instanceof MoguError && e.code === Codes.NotFound ? 'not_found'
      : e instanceof MoguError && e.code === Codes.Unavailable && e.reason ? e.reason : 'failed'
  } finally {
    pending = false
  }
}

function onMedia(event: Event) {
  if (!active() || event.target !== media.value) return
  ready.value = event.type === 'load'
  if (!ready.value) {
    preview.value = undefined
    failure.value = 'failed'
  }
}
onMounted(load)
onBeforeUnmount(() => { disposed = true; preview.value = undefined })
</script>

<template>
  <Modal :title="label" width="min(96vw, 1100px)" @close="emit('close')">
    <template #header>
      <Button size="sm" variant="ghost" icon="back" class="shrink-0" data-testid="file-preview-back" @click="emit('close')">
        {{ t('Back', '返回') }}
      </Button>
      <h2 class="min-w-0 flex-1 truncate text-[15px] font-semibold" :title="label" data-testid="file-preview-path">{{ label }}</h2>
    </template>
    <!-- Leave room for the dialog header, body padding and sm: outer padding. -->
    <div
      class="relative h-[74dvh] max-h-[calc(90dvh-6rem)] sm:max-h-[min(90dvh-6rem,100dvh-9rem)]"
      data-testid="file-preview"
    >
      <div v-if="failure" class="flex h-full flex-wrap content-center-safe items-center justify-center gap-3 overflow-auto" data-testid="file-preview-error">
        <span role="alert" class="text-danger">{{ message(failure) }}</span>
        <Button size="sm" data-testid="file-preview-retry" @click="load">{{ t('Retry', '重试') }}</Button>
      </div>
      <div v-else-if="!ready" role="status" class="absolute inset-0" data-testid="file-preview-loading">
        <span class="sr-only">{{ t('Loading preview…', '正在加载预览…') }}</span>
        <div aria-hidden="true" class="flex h-full flex-col gap-3 overflow-hidden motion-safe:animate-pulse">
          <div class="flex-1 rounded-control bg-hover" />
          <div class="h-3 w-4/5 rounded bg-line" />
          <div class="h-3 w-1/2 rounded bg-line" />
        </div>
      </div>
      <div v-if="preview" class="h-full" :class="{ invisible: !ready }" :inert="ready ? undefined : true">
        <img
          v-if="'image' in preview" ref="media" :src="preview.image" :alt="preview.path" draggable="false"
          class="block size-full rounded-control object-contain" data-testid="file-preview-image"
          @load="onMedia" @error="onMedia"
        />
        <iframe
          v-else ref="media" sandbox="" referrerpolicy="no-referrer" :title="preview.path" :srcdoc="preview.html"
          class="block size-full rounded-control border-0 bg-white" data-testid="file-preview-html"
          @load="onMedia" @error="onMedia"
        />
      </div>
    </div>
  </Modal>
</template>
