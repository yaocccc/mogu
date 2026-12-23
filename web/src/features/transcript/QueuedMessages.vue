<script setup lang="ts">
import { computed, ref } from 'vue'
import { call, isOpen } from '@/stores/connection'
import { Methods } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { toast } from '@/stores/ui'
import type { Tab } from '@/stores/sessions'
import { isBusy, pendingOperations, tabMeta } from '@/stores/sessions'
import { queuedInputs } from '@/stores/queuedInput'
import { canAcknowledge, uncertain } from '@/stores/routes'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Icon } from '@/ui'
import ImageStrip from './ImageStrip.vue'

const props = defineProps<{ tab: Tab }>()
const meta = computed(() => tabMeta(props.tab))
const messages = computed(() => queuedInputs(props.tab.logicalId, pendingOperations(props.tab)).map(input => {
  const preview = meta.value?.queuedPreviews?.[input.id]
  const text = input.text || oneLine(preview?.text)
  const count = !input.images?.length && preview?.imageCount
  const caption = count ? t(count + ' image(s)', count + ' 张图片') : ''
  return { id: input.id, key: 'op:' + input.id, text: [text, caption].filter(Boolean).join('\n'), images: input.images }
}))
const changing = ref(false)
const canChange = computed(() => isOpen() && props.tab.phase === 'ready' && !!props.tab.session && !meta.value?.readOnly)
const hasUncertain = computed(() => pendingOperations(props.tab).some(op => uncertain(op) || canAcknowledge(op)))
// Match TUI's resume eligibility: only offer Resume when idle and no unresolved
// receipt requires inspection or explicit acknowledgement first.
const canResume = computed(() => !!meta.value?.queuePaused && messages.value.length > 0 && canChange.value && !isBusy(props.tab) && !hasUncertain.value)
async function change(id?: string) {
  if (!canChange.value || changing.value) return
  changing.value = true
  const session = props.tab.session
  try {
    if (id) await call(Methods.SessionCancelPending, { session, operationId: id })
    else await call(Methods.SessionResumePending, { session })
  } catch (e) {
    toast('error', oneLine(errorMessage(e)))
  } finally {
    changing.value = false
  }
}
</script>

<template>
  <div v-if="messages.length" class="mb-5 flex flex-col items-end gap-1" data-testid="queued">
    <div class="mb-0.5 flex items-center gap-1.5 pr-1 text-caption text-dim">
      <Icon name="clock" :size="12" class="shrink-0" />
      <span class="whitespace-nowrap" data-testid="queued-label">{{ t('Queued', '排队中') }}<template v-if="messages.length > 1"> · {{ messages.length }}</template></span>
      <button v-if="canResume" type="button" class="text-accent hover:underline" data-testid="queue-resume" :disabled="changing" @click="change()">{{ t('Resume queue', '继续队列') }}</button>
    </div>
    <div
      v-for="message in messages"
      :key="message.key"
      class="flex max-w-[90%] items-center gap-2 sm:max-w-[85%]"
    >
      <button v-if="canChange" type="button" class="shrink-0 rounded px-2 py-1 text-caption text-muted hover:bg-hover hover:text-fg" data-testid="queue-cancel" :disabled="changing" @click="change(message.id)">{{ t('Cancel', '取消') }}</button>
      <div class="min-w-0 whitespace-pre-wrap break-words rounded-bubble border border-line/60 bg-user/60 px-4 py-2 text-body text-fg" data-testid="queued-message">
        <ImageStrip v-if="message.images?.length" :images="message.images" align="right" />
        <div v-if="message.text">{{ message.text }}</div>
        <span v-else-if="!message.images?.length" class="text-caption">{{ t('Message unavailable on this device', '当前设备没有这条消息的内容') }}</span>
      </div>
    </div>
  </div>
</template>
