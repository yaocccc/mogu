<script setup lang="ts">
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { historyFailed, historyRead, loadDeferred, loadOlder } from '@/stores/sessionHistory'
import { t } from '@/lib/i18n'
import type { DeferredBlock } from './blocks'
import { deferredPreview } from './history'

const props = defineProps<{ tab: Tab | null; block?: DeferredBlock }>()
const emit = defineEmits<{ older: [] }>()
const preview = computed(() => props.block && deferredPreview(props.block.item))
const loading = computed(() => !!historyRead.value && historyRead.value.tab === props.tab?.id)
</script>

<template>
  <div v-if="block" data-testid="history-deferred" data-role="deferred" :data-id="block.key" :aria-busy="loading && historyRead?.index === block.index" class="mb-4 space-y-2 rounded-card bg-hover px-4 py-3">
    <div v-if="preview" class="whitespace-pre-wrap break-words text-body">{{ preview }}</div>
    <button v-if="tab && historyFailed(tab, block.index)" class="text-caption text-muted hover:text-fg" :disabled="loading" @click="loadDeferred(tab, block.index)">{{ t('Retry loading message', '重试加载消息') }}</button>
    <div v-else-if="preview" class="text-caption text-muted">{{ t('Loading message…', '正在加载消息…') }}</div>
    <template v-else>
      <span class="sr-only">{{ t('Loading message…', '正在加载消息…') }}</span>
      <div class="h-2 w-4/5 rounded-full bg-line" /><div class="h-2 w-1/2 rounded-full bg-line" />
    </template>
  </div>
  <div v-else-if="tab" data-history-control data-testid="history-top" class="mb-2 text-center text-caption text-muted">
    <button class="min-h-10 px-3 hover:text-fg" :disabled="loading || tab.phase !== 'ready'" :aria-busy="loading && historyRead?.index === undefined" @click="emit('older'); loadOlder(tab)">
      <template v-if="loading && historyRead?.index === undefined">{{ t('Loading earlier messages…', '正在加载更早的消息…') }}</template>
      <template v-else-if="historyFailed(tab)">{{ t('Retry earlier messages', '重试加载更早的消息') }}</template>
      <template v-else>{{ t('Load earlier messages', '加载更早的消息') }}</template>
    </button>
  </div>
</template>
