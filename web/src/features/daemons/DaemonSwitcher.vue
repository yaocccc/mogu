<script setup lang="ts">
import { computed } from 'vue'
import { connection } from '@/stores/connection'
import { browsing, pinned } from '@/stores/workspace'
import { connectionLabel, currentProfile, daemons, profileLabel, statusDot, workspaceState } from '@/stores/daemons'
import { ui } from '@/stores/ui'
import { autoName, hostPort } from '@/lib/daemonurl'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import DaemonPanel from './DaemonPanel.vue'

/**
 * The daemon this page talks to, at the left of the sidebar footer: a
 * connection dot and its name ("localhost" for a loopback address). A
 * click opens the switcher above it (nearly the full width on phones);
 * hovering shows a short summary.
 */
const state = computed(workspaceState)
const name = computed(() => {
  const p = daemons.current ? currentProfile() : undefined
  return p ? profileLabel(p) : autoName(connection.url, browsing.value.info?.hostname)
})
const statusText = computed(() => connectionLabel())
/** The footer shows the name while connected, else what is happening. */
const label = computed(() => (state.value === 'open' || pinned.value ? name.value || statusText.value : statusText.value))
const dot = computed(() => statusDot(state.value))
const brief = computed(() =>
  [name.value, hostPort(pinned.value?.url || connection.url), browsing.value.info && state.value === 'open' ? 'mogud ' + browsing.value.info.version : '', statusText.value]
    .filter(Boolean)
    .join(' · '),
)
const open = computed({
  get: () => daemons.panel,
  set: (v: boolean) => (daemons.panel = v),
})
</script>

<template>
  <div class="min-w-0 flex-1" data-testid="daemon-info">
    <Popover v-model:open="open" placement="top" :width="narrow ? 'calc(100vw - 16px)' : ui.sidebarWidth - 16 + 'px'" :escape="false" panel-class="!p-0" class="block min-w-0">
      <template #trigger>
        <button
          class="group flex h-9 max-w-full shrink-0 items-center gap-1 rounded-full pl-3 text-left text-ui font-medium max-md:h-10 max-md:min-w-10"
          :aria-expanded="open"
          aria-haspopup="listbox"
          :aria-label="t('Daemon', '守护进程') + ': ' + label + ' · ' + t('switch or add', '切换或添加')"
          :title="brief"
          :data-state="state"
          data-testid="daemon-button"
          @click="open = !open"
        >
          <span class="mr-0.5 size-2 shrink-0 rounded-full" :class="dot" data-testid="daemon-dot" aria-hidden="true" />
          <span class="min-w-0 truncate" :class="state === 'open' ? 'text-fg' : 'text-warning'" data-testid="daemon-name">{{ label }}</span>
          <Icon name="chevron-down" :size="13" class="shrink-0 text-muted transition-transform group-hover:text-fg @max-[218px]:hidden" :class="open ? '' : 'rotate-180'" aria-hidden="true" />
        </button>
      </template>
      <DaemonPanel @close="open = false" />
    </Popover>
  </div>
</template>
