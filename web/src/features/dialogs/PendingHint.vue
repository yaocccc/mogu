<script setup lang="ts">
import { computed } from 'vue'
import { connection } from '@/stores/connection'
import { activate, activeTab, sessions, tabMeta, tabTitle } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import { answered } from './answers'
import { now } from './clock'
import { pendingDialogs } from './pending'

/**
 * Other sessions of this page that wait for an answer (the viewed one shows
 * its own dialogs as cards at the end of its transcript). A click views it.
 */
const waiting = computed(() => {
  if (connection.state !== 'open') return []
  return sessions.tabs
    .filter((tab) => tab.phase === 'ready' && tab.session && tab.id !== activeTab.value?.id)
    .map((tab) => ({ tab, count: pendingDialogs(tab.session, tabMeta(tab)?.dialogs, answered.value, now.value).length }))
    .filter((x) => x.count > 0)
})
const shown = computed(() => waiting.value.slice(0, 3))
const more = computed(() => waiting.value.length - shown.value.length)

function go(tab: Tab) {
  activate(tab.id)
}
</script>

<template>
  <div v-if="shown.length" class="border-b border-line bg-warning-soft px-3 py-1.5 sm:px-4" data-testid="dialog-waiting">
    <div class="mx-auto flex max-w-3xl flex-wrap items-center gap-x-3 gap-y-1 text-meta">
      <span class="flex items-center gap-1.5 font-medium text-warning">
        <Icon name="question" :size="14" />
        {{ t('Waiting for your answer', '等待你的回答') }}
      </span>
      <button
        v-for="x in shown"
        :key="x.tab.id"
        class="flex min-w-0 max-w-[16rem] items-center gap-1 rounded-full border border-line bg-surface px-2.5 py-0.5 text-fg hover:bg-hover"
        :title="t('Open this session', '打开此会话')"
        @click="go(x.tab)"
      >
        <span class="truncate">{{ tabTitle(x.tab) }}</span>
        <span v-if="x.count > 1" class="shrink-0 tabular-nums text-dim">×{{ x.count }}</span>
        <Icon name="chevron-right" :size="12" class="shrink-0 text-dim" />
      </button>
      <span v-if="more > 0" class="text-dim">+{{ more }}</span>
    </div>
  </div>
</template>
