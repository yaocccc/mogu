<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Region } from '@/ui'
import Logo from './Logo.vue'

/**
 * Shown while no daemon is connected: the saved daemons and why the last
 * one failed, or the form for the first one (region "connect", from the
 * daemons feature).
 */
</script>

<template>
  <main class="flex min-h-full items-center justify-center bg-bg px-4 py-10" data-testid="connect-screen">
    <div class="w-full max-w-md">
      <div class="mb-8 flex flex-col items-center gap-3 text-center">
        <Logo :size="44" />
        <h1 class="text-2xl font-semibold tracking-tight">Mogu</h1>
        <p class="text-sm text-muted">{{ t('Connect to a running mogud.', '连接到正在运行的 mogud。') }}</p>
      </div>
      <Region id="connect" single />
      <p class="mt-5 text-center text-xs leading-relaxed text-dim">
        {{
          t(
            'The token gives full access as the daemon user. Use it on this computer, over an SSH tunnel or behind TLS only.',
            'token 等同于 daemon 用户的全部权限。只在本机、SSH 隧道或 TLS 之后使用。',
          )
        }}
      </p>
    </div>
  </main>
</template>
