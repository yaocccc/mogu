<script setup lang="ts">
import { computed, ref } from 'vue'
import { connection } from '@/stores/connection'
import { currentProfile, daemons, isPaired, profileById, profileLabel, statusHelp, statusText, switchTo } from '@/stores/daemons'
import { t } from '@/lib/i18n'
import { Button, Icon, Spinner } from '@/ui'
import DaemonPanel from './DaemonPanel.vue'

/**
 * The connect screen's card: why the last daemon could not be reached
 * (with "Retry" and "Back to …"), then the saved daemons; the form for the
 * first one when none is saved. A current daemon this browser is not paired
 * with opens on its pairing form.
 */
const current = computed(() => (daemons.current ? currentProfile() : undefined))
const previous = computed(() => (daemons.previous && daemons.previous !== daemons.current ? profileById(daemons.previous) : undefined))
const failure = computed(() => {
  const p = current.value
  if (!p || connection.state !== 'failed') return null
  const f = daemons.failure?.id === p.id ? daemons.failure : null
  return {
    name: profileLabel(p),
    status: f?.status ?? 'offline',
    text: f ? statusText(f.status) + ' · ' + statusHelp(f.status, p) : connection.error || statusHelp('offline'),
  }
})
const needsPairing = computed(() => (current.value && !isPaired(current.value.id) ? current.value.id : ''))
const busy = ref(false)

async function go(id: string) {
  busy.value = true
  try {
    await switchTo(id)
  } catch {
    /* shown again below */
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="space-y-3" data-testid="daemon-connect">
    <div v-if="failure" class="space-y-2 rounded-2xl border border-line bg-surface p-4" role="alert" data-testid="connect-failure" :data-status="failure.status">
      <div class="flex items-start gap-2 text-sm">
        <Icon name="alert" class="mt-0.5 shrink-0 text-danger" />
        <div class="min-w-0">
          <p class="font-medium">{{ t('Cannot connect to ', '无法连接 ') + failure.name }}</p>
          <p class="mt-0.5 text-[13px] text-muted">{{ failure.text }}</p>
        </div>
      </div>
      <div class="flex flex-wrap justify-end gap-2">
        <Button v-if="previous" size="sm" variant="ghost" data-testid="connect-back" :disabled="busy" @click="go(previous.id)">{{ t('Back to ', '回到 ') + profileLabel(previous) }}</Button>
        <Button size="sm" data-testid="connect-retry" :disabled="busy" @click="go(current!.id)">
          <Spinner v-if="busy" />
          {{ t('Retry', '重试') }}
        </Button>
      </div>
    </div>
    <div class="overflow-hidden rounded-2xl border border-line bg-surface shadow-sm">
      <DaemonPanel inline :pair-id="needsPairing || undefined" />
    </div>
  </div>
</template>
