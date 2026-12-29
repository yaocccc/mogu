<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { connection } from '@/stores/connection'
import { daemons, hostedDaemon, isPaired, loadDaemons, openDaemonPanel, requestPairing, switchFromUI } from '@/stores/daemons'
import { readPairLink } from '@/lib/pairing'
import { useVisualViewport } from '@/lib/viewport'
import AppShell from './AppShell.vue'
import ConnectScreen from './ConnectScreen.vue'
import AppSkeleton from './AppSkeleton.vue'
import ScrollIndicators from './ScrollIndicators.vue'

/**
 * Start-up: a pairing link (#daemon=…&pin=…, e.g. scanned from the QR code
 * `mogud --pair` shows) is read and removed from the address before anything
 * else. Only a built-in same-origin short link starts pairing directly. Otherwise
 * the daemon used last reconnects when this browser is paired with it;
 * otherwise the connect screen lists the saved daemons (or the pairing form).
 * Old #url=…&token=… links are removed and ignored.
 */
useVisualViewport()
const starting = ref(true)
const connected = computed(() => connection.state === 'open' || connection.state === 'reconnecting')

function handlePairLink() {
  const link = readPairLink()
  if (!link) return
  daemons.pairLink = link
  requestPairing()
  if (connected.value) openDaemonPanel()
}

onMounted(async () => {
  const fragment = location.hash
  handlePairLink()
  window.addEventListener('hashchange', handlePairLink)
  loadDaemons()
  const id = fragment ? daemons.current : await hostedDaemon()
  if (id && isPaired(id)) await switchFromUI(id)
  if (daemons.pairLink && connected.value) openDaemonPanel()
  starting.value = false
})
onBeforeUnmount(() => window.removeEventListener('hashchange', handlePairLink))
</script>

<template>
  <AppShell v-if="connected" />
  <AppSkeleton v-else-if="starting || connection.state === 'connecting'" />
  <ConnectScreen v-else />
  <ScrollIndicators />
</template>
