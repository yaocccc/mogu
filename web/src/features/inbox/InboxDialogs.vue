<script lang="ts">
import { reactive } from 'vue'

// A claim can outlive its view. The key includes daemon occurrence, session,
// binding and dialog page, so a different request is never suppressed.
const answering = reactive(new Set<string>())
</script>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Codes, Methods, type Dialog, type SessionMeta } from '@/protocol/types'
import { errorCode, errorMessage, isUnknownOutcome } from '@/protocol/errors'
import { Button } from '@/ui'
import { useClock } from '@/ui/timing'
import type { Reply } from '../dialogs/answers'
import { dialogKey, pendingDialogs } from '../dialogs/pending'
import { dropDialogDraft, pruneDialogDrafts } from '../dialogs/drafts'
import ExtensionDialog from '../dialogs/ExtensionDialog.vue'
import QuestionnaireDialog from '../dialogs/QuestionnaireDialog.vue'
import type { PreviewChannel } from './preview'

const props = defineProps<{ channel: PreviewChannel; meta: SessionMeta }>()
defineEmits<{ next: []; refresh: [] }>()
const now = useClock(1000, () => Date.now() + props.channel.skew, () => !!props.meta.dialogs?.some(d => d.timeoutMs))
const scope = 'inbox:' + props.channel.occurrence
const pending = reactive(new Set<string>())
const errors = reactive(new Map<string, string>())
const retry = reactive(new Map<string, number>())
const empty = new Set<string>()
const entries = computed(() => pendingDialogs(props.meta.session, props.meta.dialogs, empty, now.value).map(dialog => {
  const id = JSON.stringify([props.meta.session, dialog.bindingEpoch ?? props.meta.bindingEpoch, dialog.id, dialog.created, dialog.questionnaire?.active])
  return { dialog, id, key: dialogKey(scope, id) }
}))
watch(entries, list => {
  pruneDialogDrafts(scope, list.map(row => row.id))
  for (const key of pending) if (!list.some(e => e.key === key)) pending.delete(key)
}, { immediate: true })

async function answer(d: Dialog, key: string, reply: Reply) {
  const { channel, meta } = props
  if (pending.has(key) || answering.has(key) || !channel.current() || channel.meta() !== meta || !entries.value.some(e => e.key === key && e.dialog === d)) return
  answering.add(key)
  pending.add(key)
  errors.delete(key)
  try {
    // Never transfer an answer to a new binding or optimistically remove a
    // request. The server's patch, not the RPC reply, resolves the card.
    await channel.call(Methods.SessionDialog, {
      session: meta.session, dialog: d.id, ...reply, bindingEpoch: d.bindingEpoch ?? meta.bindingEpoch,
    })
    if (channel.current()) dropDialogDraft(key)
  } catch (e) {
    if (!channel.current() || !pending.has(key)) return
    if (errorCode(e) === Codes.NotFound || errorCode(e) === Codes.Conflict) {
      dropDialogDraft(key)
      errors.set(key, t('Request expired or already answered.', '请求已失效或已由其他客户端处理。'))
    } else if (isUnknownOutcome(e)) {
      errors.set(key, t('Answer not confirmed. It was not sent again.', '应答结果未确认，未重新发送。'))
    } else {
      pending.delete(key)
      retry.set(key, (retry.get(key) ?? 0) + 1)
      errors.set(key, oneLine(errorMessage(e)))
    }
  } finally {
    answering.delete(key)
  }
}
</script>

<template>
  <div class="inbox-dialogs min-h-0 max-h-[67%] shrink-0 overflow-y-auto px-3 py-2 sm:px-4" data-testid="inbox-dialogs">
    <div v-for="{ dialog, key } of entries" :key="key" class="mb-2">
      <component
        :is="dialog.questionnaire ? QuestionnaireDialog : ExtensionDialog"
        :key="retry.get(key)" :dialog="dialog" :now="now" :draft-key="key" explicit-submit
        :disabled="pending.has(key) || answering.has(key) || !!meta.readOnly" @answer="(value: Reply) => answer(dialog, key, value)"
      >
        <template #actions>
          <Button @click="$emit('next')">{{ t('Next', '下一条') }} →</Button>
        </template>
      </component>
      <p v-if="errors.get(key)" role="alert" class="break-words text-ui text-warning">
        {{ errors.get(key) }}
        <button v-if="pending.has(key)" class="text-accent underline" @click="$emit('refresh')">{{ t('Refresh', '刷新') }}</button>
      </p>
    </div>
    <span v-if="!entries.length" class="text-ui text-muted">{{ t('This request has expired.', '请求已过期。') }}</span>
  </div>
</template>

<style scoped>
.inbox-dialogs :deep(section) { margin-bottom: 0; box-shadow: none; }
.inbox-dialogs :deep(header > svg:first-child) { color: var(--color-warning); }
.inbox-dialogs :deep([role="option"][aria-selected="true"]) { background: var(--color-accent-soft); }
.inbox-dialogs :deep([data-testid="quest-question"]) { font-size: 1.05rem; font-weight: 600; }
.inbox-dialogs :deep([role="option"]:not(:focus-visible)) { border-color: transparent; }
.inbox-dialogs :deep([role="option"]) { padding-block: .7rem; }
</style>
