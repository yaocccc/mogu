<script setup lang="ts">
import { t } from '@/lib/i18n'
import { androidApp } from '@/lib/android'
import { Logo } from '@/ui'
import AndroidUpdate from '@/features/settings/AndroidUpdate.vue'
import DaemonConnect from '@/features/daemons/DaemonConnect.vue'

/**
 * Shown while no daemon is connected: the saved daemons and why the last
 * one failed, or the form for the first one (region "connect", from the
 * daemons feature).
 */
</script>

<template>
  <main class="flex h-full justify-center overflow-y-auto bg-bg px-4 py-10" data-testid="connect-screen">
    <div class="my-auto w-full max-w-md">
      <div class="mb-8 flex flex-col items-center gap-3 text-center">
        <Logo :size="44" />
        <h1 class="text-2xl font-semibold tracking-tight">Mogu</h1>
        <p class="text-sm text-muted">{{ t('Connect to a running mogud.', '连接到正在运行的 mogud。') }}</p>
      </div>
      <DaemonConnect />
      <AndroidUpdate v-if="androidApp" restore-only class="mt-4" />
      <p class="mt-5 text-center text-xs leading-relaxed text-dim">
        {{
          androidApp ? t(
            'Pair only with your own daemon. This device will have the daemon user’s permissions. Use wss://, or ws:// with a private IP on a trusted network.',
            '配对后，此设备拥有 daemon 用户的全部权限。请仅配对自己的 daemon。使用 wss://，或在可信局域网内使用 ws:// 和私网 IP。',
          ) : t(
            'A paired browser acts as the daemon user. Pair only your own daemons, over wss://, an SSH tunnel to localhost, or ws:// (encrypted, but the page itself is unprotected over http://) only on a trusted network.',
            '配对后的浏览器拥有 daemon 用户的全部权限。只与你自己的 daemon 配对，并通过 wss://、连到 localhost 的 SSH 隧道，或仅在可信网络内使用 ws://（内容已加密，但经 http:// 加载的页面本身不受保护）访问。',
          )
        }}
      </p>
    </div>
  </main>
</template>
