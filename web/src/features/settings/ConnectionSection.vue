<script setup lang="ts">
import { computed } from 'vue'
import { connection } from '@/stores/connection'
import { browsing as daemon, pinned } from '@/stores/workspace'
import { connectionLabel, currentProfile, daemons, disconnectDaemon, openDaemonPanel, profileLabel, workspaceState } from '@/stores/daemons'
import { closeAllLayers, toast } from '@/stores/ui'
import { hostPort } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Button } from '@/ui'
import { androidApp, androidBuild } from '@/lib/android'
import AndroidUpdate from './AndroidUpdate.vue'

declare const __MOGU_WEB_BUILD__: string
const webBuild = __MOGU_WEB_BUILD__

/**
 * The connected daemon, and the way to the saved daemons (the switcher at
 * the bottom of the sidebar). Disconnecting keeps the daemon in the list;
 * "forget the pairing" drops its device credential from this browser.
 */
const profile = computed(() => (daemons.current ? currentProfile() : undefined))
const state = computed(() => connectionLabel(t('Not connected', '未连接')))

function manage() {
  closeAllLayers()
  openDaemonPanel()
}

function leave(forget: boolean) {
  disconnectDaemon(forget)
  if (forget) toast('info', t('Pairing forgotten', '已忘记配对'))
}
</script>

<template>
  <div class="space-y-3 text-sm" data-testid="settings-connection">
    <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-[13px]">
      <dt class="text-muted">{{ t('Daemon', 'Daemon') }}</dt>
      <dd class="min-w-0 truncate">{{ profile ? profileLabel(profile) : '—' }}</dd>
      <dt class="text-muted">{{ t('Address', '地址') }}</dt>
      <dd class="min-w-0 truncate font-mono" data-testid="settings-address">{{ hostPort(pinned?.url || connection.url) }}</dd>
      <dt class="text-muted">{{ t('Status', '状态') }}</dt>
      <dd :class="workspaceState() === 'open' ? 'text-success' : 'text-warning'">{{ state }}</dd>
      <template v-if="daemon.info">
        <dt class="text-muted">{{ t('Host', '主机') }}</dt>
        <dd class="min-w-0 [overflow-wrap:anywhere]">{{ oneLine(daemon.info.hostname) }} · mogud {{ oneLine(daemon.info.version) }}<template v-if="typeof daemon.info.buildRevision === 'string'"> · {{ oneLine(daemon.info.buildRevision) }}</template> · {{ t('protocol', '协议') }} {{ daemon.info.protocol }}</dd>
      </template>
      <dt class="text-muted">Web</dt>
      <dd class="min-w-0 [overflow-wrap:anywhere]" data-testid="web-build">{{ webBuild }}<template v-if="androidApp"> · {{ androidBuild.slice(0, 12) }}</template></dd>
    </dl>
    <AndroidUpdate v-if="androidApp" />
    <p class="text-[12px] text-dim">
      {{ t('The pairing lets this page act as you on the daemon host. Forget it on shared computers.', '配对后此页面可在 daemon 主机上以你的身份执行操作。在共用电脑上请忘记它。') }}
    </p>
    <div class="flex flex-wrap gap-2">
      <Button size="sm" class="max-md:min-h-10" data-testid="manage-daemons" @click="manage">{{ t('Switch or add daemons…', '切换或添加 daemon…') }}</Button>
      <Button size="sm" class="max-md:min-h-10" data-testid="disconnect" @click="leave(false)">{{ t('Disconnect', '断开连接') }}</Button>
      <Button size="sm" class="max-md:min-h-10" data-testid="forget-token" @click="leave(true)">{{ t('Disconnect and forget the pairing', '断开并忘记配对') }}</Button>
    </div>
  </div>
</template>
