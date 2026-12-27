<script setup lang="ts">
import { t } from '@/lib/i18n'
import type { SessionMeta } from '@/protocol/types'
import { Button } from '@/ui'
import type { PreviewChannel } from './preview'
import { useReply } from './submit'

const props = defineProps<{ channel: PreviewChannel; meta: SessionMeta }>()
defineEmits<{ next: [] }>()
const { available, draft, checking, sending, notice, lookup, send } = useReply(() => props.channel, () => props.meta)
</script>

<template>
  <form class="flex shrink-0 flex-col gap-2 border-t border-line p-3 sm:p-4" @submit.prevent="send">
    <textarea v-model="draft.text" data-testid="inbox-input" :disabled="!!draft.pending || sending || !available"
      class="min-h-12 w-full resize-none rounded-control border border-line bg-surface px-3 py-2 text-control focus:border-accent focus:outline-none max-md:text-base"
      :placeholder="available ? t('Send a follow-up…', '发送后续消息…') : t('Cannot send right now', '暂不可发送消息')" rows="2"
      @keydown="e => { if (!e.isComposing && e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send() } }" />
    <p v-if="notice" role="alert" class="break-words text-ui text-danger">{{ notice }}</p>
    <div class="flex flex-wrap items-center justify-end gap-2">
      <template v-if="draft.pending && !sending">
        <span class="mr-auto text-ui text-warning">{{ t('Delivery unconfirmed · not resent', '投递待确认 · 未重发') }}</span>
        <Button :disabled="checking" @click="lookup">{{ t('Check receipt', '查询回执') }}</Button>
      </template>
      <span v-else class="mr-auto hidden text-meta text-muted lg:block">Ctrl / ⌘ + Enter</span>
      <Button @click="$emit('next')">{{ t('Next', '下一条') }} →</Button>
      <Button type="submit" variant="primary" data-testid="inbox-send"
        :disabled="!available || !!draft.pending || sending || !draft.text.trim()">{{ t('Send', '发送') }}</Button>
    </div>
  </form>
</template>
