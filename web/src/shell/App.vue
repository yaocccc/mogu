<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { connection, readHashTarget } from '@/stores/connection'
import { daemons, hasToken, importTarget, loadDaemons, switchTo } from '@/stores/daemons'
import AppShell from './AppShell.vue'
import ConnectScreen from './ConnectScreen.vue'
import { Spinner } from '@/ui'
import { t } from '@/lib/i18n'

/**
 * Start-up: a #url=…&token=… fragment is read (and removed from the address
 * before anything else) into the saved daemons and connected; otherwise the
 * daemon used last reconnects when this browser has its token; otherwise
 * the connect screen lists the saved daemons (or asks for the first one).
 */
const starting = ref(true)
const connected = computed(() => connection.state === 'open' || connection.state === 'reconnecting')

onMounted(async () => {
  const hash = readHashTarget()
  loadDaemons()
  const id = hash ? importTarget(hash) : daemons.current
  if (id && hasToken(id)) {
    try {
      await switchTo(id)
    } catch {
      /* ConnectScreen explains daemons.failure */
    }
  }
  starting.value = false
})
</script>

<template>
  <AppShell v-if="connected" />
  <div v-else-if="starting || connection.state === 'connecting'" class="flex h-full items-center justify-center gap-2 text-sm text-muted">
    <Spinner /> {{ t('Connecting…', '正在连接…') }}
  </div>
  <ConnectScreen v-else />
</template>
