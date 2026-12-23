<script setup lang="ts">
import { computed, ref } from 'vue'
import type { Tab } from '@/stores/sessions'
import { acknowledgeReceipt, queryReceipt, pendingOperations, unlistedReceipt, newDraft, sessions, activate } from '@/stores/sessions'
import { recoverMissingInput } from '@/stores/queuedInput'
import { connection } from '@/stores/connection'
import { canAcknowledge, uncertain, routeLabel } from '@/stores/routes'
import { t } from '@/lib/i18n'
import { composer, previewKey } from './state'
const props = defineProps<{tab: Tab}>()
const meta = computed(() => props.tab.snapshot?.meta)
// Normal sends and accepted turns already have a working line. Keep the
// operation ledger intact for stop, reconnect, cancellation and recovery.
const pending = computed(() => pendingOperations(props.tab).filter(op => {
  if (canAcknowledge(op)) return true
  if (op.state === 'creating' || op.state === 'send_attempting') return !props.tab.sending && !meta.value?.busy
  return uncertain(op)
}))
// Read-only: never an acknowledgement or stop candidate.
const receipts = computed(() => {
  const extra = unlistedReceipt(props.tab)
  return extra ? [...pending.value, extra] : pending.value
})
const readyHandoffs = computed(() => sessions.tabs.filter(x => x !== props.tab && !x.session && !x.logicalId && x.creationId && x.handoffBackend))
const otherCreations = computed(() => sessions.tabs.filter(x => !props.tab.session && x !== props.tab && !x.logicalId && x.creationId && !x.handoffBackend))
const candidates = computed(() => [...new Set(pending.value.filter(o => o && canAcknowledge(o)).map(o => o!.operationId))])
const armed = ref(''), saving = ref(false)
const key = (id: string) => JSON.stringify([connection.generation,props.tab.id,props.tab.session,id])
async function confirm(id: string) {
  if (saving.value || armed.value !== key(id) || !candidates.value.includes(id)) return
  armed.value = ''; saving.value = true
  try { await acknowledgeReceipt(props.tab,id,connection.generation) } finally { saving.value = false }
}
function name(id?: string) { const r = composer.previews[previewKey(props.tab)]?.routes?.find(r => r.routeId === id); return r ? routeLabel(r.backendName) + ' · ' + routeLabel(r.model) : routeLabel(id) }
</script>
<template>
  <div class="max-h-28 overflow-auto break-words px-3 text-meta text-muted" aria-live="polite">
    <button v-if="tab.creationId && !tab.logicalId" class="underline" @click="newDraft()">{{ t('Start a separate blank session', '另建空白会话') }}</button>
    <button v-for="other in readyHandoffs" :key="other.id" type="button" class="underline" data-testid="open-handoff-draft" @click="activate(other.id)">{{ t('Open handoff draft', '打开交接草稿') }} · {{ routeLabel(other.handoffBackend) }}</button>
    <button v-for="other in otherCreations" :key="other.id" class="underline" @click="activate(other.id)">{{ t('Review earlier creation', '核对之前的创建请求') }} · {{ routeLabel(other.creationId) }}</button>
    <div v-for="op in receipts" :key="op.operationId">
      {{ t('Outcome unconfirmed · not retried', '结果未确认 · 未重发') }} · {{ name(op.routeId) }} {{ routeLabel(op.thinking) }} · {{ routeLabel(op.operationId) }}
      <button type="button" class="underline" @click="queryReceipt(tab, op.operationId)">{{ t('Check receipt', '查询回执') }}</button>
    </div>
    <div v-for="id in tab.missingReceipts" :key="id">
      {{ t('Receipt missing · delivery unknown', '未查到回执 · 送达情况未知') }} · {{ routeLabel(id) }}
      <button type="button" class="underline" @click="queryReceipt(tab, id)">{{ t('Check receipt', '查询回执') }}</button>
      <button type="button" class="underline" @click="recoverMissingInput(tab, id)">{{ t('Retrieve input without sending', '取回输入，不发送') }}</button>
    </div>
    <div v-for="id in candidates" :key="key(id)">
      <template v-if="armed === key(id)">
        <p>{{ t('End waiting for this receipt? This does not confirm delivery, unlock native history, resend input or resume the queue.', '结束等待此回执？这不会确认送达、解锁原生历史、重发输入或继续队列。') }} <code>{{ routeLabel(id) }}</code></p>
        <button type="button" class="underline" @click="confirm(id)">{{ t('Confirm end of waiting', '确认结束等待') }}</button> · <button type="button" class="underline" @click="armed = ''">{{ t('Keep waiting', '继续等待') }}</button>
      </template>
      <button v-else type="button" class="underline" :disabled="saving" @click="armed = key(id)">{{ t('Acknowledge uncertainty', '确认知悉不确定结果') }} · {{ routeLabel(id) }}</button>
    </div>
  </div>
</template>
