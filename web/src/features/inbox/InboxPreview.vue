<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Button, Spinner } from '@/ui'
import { sessionViewport } from '@/stores/sessions'
import TranscriptView from '../transcript/TranscriptView.vue'
import InboxDialogs from './InboxDialogs.vue'
import InboxReply from './InboxReply.vue'
import { usePreview } from './preview'
import type { Task } from './tasks'

const props = defineProps<{ task: Task }>()
defineEmits<{ next: [] }>()
const { snapshot, channel, deferred, reading, cancelRead, offline, error, historyError, reload, more } = usePreview(() => props.task)
const meta = computed(() => snapshot.value?.meta)
const scrollport = ref<HTMLElement>()
// Keep a reader's manual position. On first arrival at a long unread reply,
// start at its beginning instead of dropping the reader at the last line.
watch([channel, () => props.task.kind], ([link, kind]) => {
  if (!link || kind !== 'unread') return
  void nextTick(() => {
    if (link !== channel.value || !link.current() || !sessionViewport(null, link.scope).following) return
    const area = scrollport.value?.querySelector<HTMLElement>('[data-testid="transcript"]')
    const replies = area?.querySelectorAll<HTMLElement>('[data-role="user"], [data-role="reply"]')
    const latest = replies?.item(replies.length - 1)
    if (area && latest?.dataset.role === 'reply' && latest.offsetHeight > area.clientHeight) {
      sessionViewport(null, link.scope).following = false
      area.scrollTop += latest.getBoundingClientRect().top - area.getBoundingClientRect().top
    }
  })
}, { immediate: true })

// Prepending shifts the read-only transcript's local indices. Measure just
// before that render, not before the RPC: the reader and live tail can move.
// In-place expansions keep their indices and use TranscriptView's anchor.
watch([channel, () => snapshot.value?.itemBase ?? 0], async ([link, base], [previous, before]) => {
  if (!link || link !== previous || base >= before) return
  const node = scrollport.value?.querySelector<HTMLElement>('[data-testid="transcript"]')
  if (!node) return
  const { scrollHeight, scrollTop } = node
  await nextTick()
  if (node.isConnected && link === channel.value) node.scrollTop = scrollTop + node.scrollHeight - scrollHeight
})
</script>

<template>
  <div v-if="offline || error" class="flex flex-1 flex-col items-center justify-center gap-3 p-5 text-center text-ui text-muted">
    <p role="status">{{ offline ? t('Host offline. Preview will resume when it reconnects.', '主机离线，重新连接后将恢复预览。') : error }}</p>
    <Button v-if="!offline" @click="reload">{{ t('Refresh', '刷新') }}</Button>
  </div>
  <div v-else-if="!snapshot || !meta || !channel" class="flex flex-1 items-center justify-center">
    <Spinner class="size-5 text-muted" />
  </div>
  <template v-else>
    <div ref="scrollport" class="inbox-conversation flex min-h-0 flex-1 flex-col" data-testid="inbox-conversation">
      <div v-if="snapshot.itemBase || deferred >= 0" class="flex flex-wrap justify-center gap-3 p-1.5 text-meta text-accent">
        <button v-if="snapshot.itemBase" :disabled="reading" data-testid="inbox-older" @click="more()">{{ t('Load earlier messages', '查看更早消息') }}</button>
        <button v-if="deferred >= 0" :disabled="reading" data-testid="inbox-full" @click="more(deferred + (snapshot.itemBase ?? 0))">{{ t('Load full message', '加载完整消息') }}</button>
        <button v-if="reading" data-testid="inbox-cancel-read" @click="cancelRead">{{ t('Loading… Cancel', '加载中… 取消') }}</button>
        <span v-if="historyError" role="alert" class="text-warning">{{ historyError }}</span>
      </div>
      <div class="relative min-h-0 flex-1">
        <TranscriptView :key="channel.scope" :items="snapshot.items" :session="channel.scope" readonly />
      </div>
    </div>
    <p v-if="task.kind === 'error'" role="alert"
      class="mx-4 my-2 max-h-[20%] overflow-auto break-words rounded-control bg-danger-soft p-3 text-ui text-danger">
      {{ task.summary || oneLine(meta.error) || t('Run failed', '执行失败') }}
    </p>
    <template v-if="meta.dialogs?.length">
      <InboxDialogs :key="channel.id" :channel="channel" :meta="meta" @next="$emit('next')" @refresh="reload" />
      <p class="hidden shrink-0 px-4 py-3 text-meta text-muted lg:block">
        <template v-if="meta.dialogs.some(d => d.questionnaire || d.method === 'input' || d.method === 'editor')">
          Ctrl / ⌘ + Enter {{ t('Submit', '提交回答') }} ·
        </template>
        Ctrl / ⌘ + ↓ {{ t('Next', '下一条') }}
      </p>
    </template>
    <InboxReply v-else :key="channel.id" :channel="channel" :meta="meta" @next="$emit('next')" />
  </template>
</template>

<style scoped>
.inbox-conversation { --mg-header-inset: 0px; }
.inbox-conversation :deep([data-role="reply"]) {
  border-radius: var(--radius-card);
  padding: 0.5rem 0.75rem;
  background: var(--color-surface);
}
</style>
