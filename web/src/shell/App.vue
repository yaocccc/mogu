<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { connection } from '@/stores/connection'
import { daemons, isPaired, loadDaemons, openDaemonPanel, requestPairing, switchTo } from '@/stores/daemons'
import { readPairLink } from '@/lib/pairing'
import AppShell from './AppShell.vue'
import ConnectScreen from './ConnectScreen.vue'
import { Spinner } from '@/ui'
import { t } from '@/lib/i18n'

/**
 * Start-up: a pairing link (#daemon=…&pin=…, e.g. scanned from the QR code
 * `mogud --pair` shows) is read and removed from the address before anything
 * else; it only fills in the pairing form, which the user confirms. Otherwise
 * the daemon used last reconnects when this browser is paired with it;
 * otherwise the connect screen lists the saved daemons (or the pairing form).
 * Old #url=…&token=… links are removed and ignored.
 */
const starting = ref(true)
const connected = computed(() => connection.state === 'open' || connection.state === 'reconnecting')

onMounted(async () => {
  const link = readPairLink()
  loadDaemons()
  if (link?.legacy) daemons.legacyLink = true
  if (link && !link.legacy) {
    daemons.pairLink = { daemon: link.daemon, pin: link.pin }
    requestPairing()
  }
  const id = daemons.current
  if (id && isPaired(id)) {
    try {
      await switchTo(id)
    } catch {
      /* ConnectScreen explains daemons.failure */
    }
  }
  // Connected already: the pairing form opens in the switcher.
  if (daemons.pairLink && connection.state === 'open') openDaemonPanel()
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
