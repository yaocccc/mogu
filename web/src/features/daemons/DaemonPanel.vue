<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useClock } from '@/ui/timing'
import { connection } from '@/stores/connection'
import { browsing, workspaceNow } from '@/stores/workspace'
import { activeHosts } from '@/stores/active'
import {
  daemons,
  isPaired,
  liveCounts,
  profileById,
  profileLabel,
  removeProfile,
  sortedProfiles,
  connectionLabel,
  statusDot,
  statusText,
  switchFromUI,
  type DaemonProfile,
  type DaemonStatus,
} from '@/stores/daemons'
import { hostPort } from '@/lib/daemonurl'
import { duration } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Button, Icon, IconButton, Spinner } from '@/ui'
import DaemonForm from './DaemonForm.vue'
import DaemonPair from './DaemonPair.vue'
import { liveId, probeNow, probes, startProbing, stopProbing } from './probe'

/**
 * The saved daemons and "Add daemon" (pairing, DaemonPair.vue): click one to
 * switch to it, or to pair it when this browser is not paired. Each row
 * shows the name, host:port (never a secret), whether it is online and how
 * many sessions run there (? = waiting for an answer). The current one
 * also shows mogud's version, protocol, host and uptime. Edit and remove
 * sit at the end of each row.
 */
const props = defineProps<{ inline?: boolean; pairId?: string }>()
const emit = defineEmits<{ close: [] }>()

type View = { kind: 'list' } | { kind: 'pair'; id?: string } | { kind: 'edit'; id: string } | { kind: 'remove'; id: string }
// A pairing link names its own daemon; it wins over a profile that needs pairing.
const view = ref<View>(daemons.pairLink ? { kind: 'pair' } : props.pairId || !daemons.profiles.length ? { kind: 'pair', id: props.pairId || undefined } : { kind: 'list' })
const root = ref<HTMLElement | null>(null)
const flash = ref('')
const now = useClock(1000, workspaceNow)

onMounted(() => {
  startProbing()
  if (view.value.kind === 'list') void focusRow(daemons.current)
})
onBeforeUnmount(stopProbing)
watch(
  () => daemons.pairRequest.n,
  () => {
    view.value = { kind: 'pair', id: daemons.pairRequest.id || undefined }
  },
)

const list = computed(() => sortedProfiles().map(p => ({
  p, row: rowOf(p), label: profileLabel(p), address: hostPort(p.url),
})))

function rowOf(p: DaemonProfile) {
  if (p.id === liveId()) {
    if (connection.state === 'open') return { status: 'online' as const, text: statusText('online'), ...liveCounts() }
    return { status: connection.state, text: connectionLabel(), working: 0, waiting: 0 }
  }
  const probe = activeHosts.get(p.id) ?? probes[p.id]
  const status: DaemonStatus = probe?.status ?? (isPaired(p.id) ? 'checking' : 'needs-pairing')
  return { status, text: statusText(status), working: probe?.working ?? 0, waiting: probe?.waiting ?? 0 }
}

const details = computed(() => {
  const info = browsing.value.info
  if (!info || connection.state !== 'open') return []
  const up = info.startedAt > 0 ? duration(now.value - info.startedAt) : ''
  return [
    { k: t('Host', '主机'), v: info.hostname },
    { k: 'mogud', v: info.version },
    { k: t('Protocol', '协议'), v: String(info.protocol) },
    { k: t('Uptime', '已运行'), v: up },
  ].filter((r) => r.v)
})

async function choose(p: DaemonProfile) {
  if (p.id === daemons.current && p.id === liveId()) {
    emit('close')
    daemons.panel = false
    return
  }
  if (!isPaired(p.id)) {
    view.value = { kind: 'pair', id: p.id }
    return
  }
  await switchFromUI(p.id)
}

const actions = computed(() => [
  { kind: 'edit', label: t('Edit', '编辑'), icon: 'edit' },
  { kind: 'remove', label: t('Remove', '移除'), icon: 'trash' },
] as const)

function remove(id: string) {
  removeProfile(id)
  back()
}

async function focusRow(id: string) {
  await nextTick()
  const el = root.value?.querySelector<HTMLElement>(`[data-daemon-row="${CSS.escape(id)}"]`) ?? root.value?.querySelector<HTMLElement>('[data-daemon-row]')
  el?.focus()
}

function back(id = '') {
  const from = view.value
  view.value = daemons.profiles.length ? { kind: 'list' } : { kind: 'pair' }
  if ((from.kind === 'pair' || from.kind === 'edit') && from.id) probeNow(from.id)
  if (view.value.kind === 'list') void focusRow(id || ('id' in from && from.id) || daemons.current)
}

function show(id: string) {
  back(id)
  flash.value = id
  setTimeout(() => {
    if (flash.value === id) flash.value = ''
  }, 1600)
}

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (view.value.kind !== 'list' && daemons.profiles.length) back()
    else if (!props.inline) emit('close')
    else return
    e.preventDefault()
    e.stopPropagation()
    return
  }
  if (view.value.kind !== 'list' || (e.key !== 'ArrowDown' && e.key !== 'ArrowUp')) return
  const items = [...(root.value?.querySelectorAll<HTMLElement>('[data-daemon-row],[data-testid="daemon-add"]') ?? [])]
  const i = items.indexOf(document.activeElement as HTMLElement)
  const next = items[(i + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]
  next?.focus()
  e.preventDefault()
}

const removing = computed(() => (view.value.kind === 'remove' ? profileById(view.value.id) : undefined))
</script>

<template>
  <div ref="root" class="text-sm" data-testid="daemon-panel" @keydown="onKey"
    :data-android-back="view.kind === 'edit' || view.kind === 'remove' ? '' : undefined">
    <!-- list -->
    <div v-if="view.kind === 'list'">
      <!-- The list keeps the same 6px of room above its first row and below
           its last one (before the line over "Add daemon"). -->
      <div class="flex items-center justify-between px-3 pb-1.5 pt-3">
        <h3 class="text-caption font-semibold uppercase tracking-wider text-dim">{{ t('Daemons', 'Daemon') }}</h3>
        <span class="text-caption tabular-nums text-dim" data-testid="daemon-count">{{ list.length }}</span>
      </div>
      <ul class="max-h-[min(60vh,26rem)] overscroll-contain space-y-0.5 overflow-y-auto px-1.5 pb-1.5" role="listbox" :aria-label="t('Saved daemons', '已保存的 daemon')" data-testid="daemon-list">
        <li
          v-for="{ p, row, label, address } in list"
          :key="p.id"
          class="group relative rounded-control"
          :class="[p.id === daemons.current ? 'bg-selected' : 'hover:bg-hover', flash === p.id && 'ring-2 ring-focus']"
          role="option"
          :aria-selected="p.id === daemons.current"
          data-testid="daemon-row"
          :data-id="p.id"
          :data-current="p.id === daemons.current ? 'true' : undefined"
          :data-status="row.status"
        >
          <button
            class="flex w-full min-w-0 items-start gap-2.5 rounded-control py-2 pl-2.5 pr-16 text-left outline-none focus-visible:ring-2 focus-visible:ring-focus max-md:py-2.5 max-md:pr-[5.5rem]"
            :data-daemon-row="p.id"
            :disabled="daemons.switching === p.id"
            @click="choose(p)"
          >
            <span class="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full" :class="statusDot(row.status)" data-testid="daemon-row-dot" aria-hidden="true" />
            <span class="min-w-0 flex-1">
              <span class="flex min-w-0 items-center gap-x-1.5" :class="address === label && 'flex-wrap'">
                <span class="min-w-0 text-ui" :class="[p.id === daemons.current ? 'font-medium text-selected-fg' : 'text-fg',
                  address === label ? '[overflow-wrap:anywhere]' : 'truncate']" data-testid="daemon-row-name">{{ label }}</span>
                <span v-if="p.id === daemons.current" class="shrink-0 rounded bg-accent-soft px-1 text-caption font-medium text-accent">{{ t('Current', '当前') }}</span>
                <Spinner v-if="daemons.switching === p.id" class="shrink-0" />
              </span>
              <!-- The address keeps its line; the status wraps under it when
                   the panel is as narrow as the sidebar. -->
              <span class="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-caption tabular-nums text-dim">
                <span v-if="address !== label" class="max-w-full shrink-0 truncate font-mono" data-testid="daemon-row-address">{{ address }}</span>
                <span
                  class="min-w-0 [overflow-wrap:anywhere]"
                  :class="row.status === 'online' ? 'text-muted' : row.status === 'needs-pairing' || row.status === 'checking' ? 'text-dim' : 'text-warning'"
                  data-testid="daemon-row-status"
                  >{{ row.text }}</span
                >
                <span v-if="row.status === 'online' && row.working" class="shrink-0 text-muted" data-testid="daemon-row-working">{{ t(`${row.working} running`, `${row.working} 个运行中`) }}</span>
                <span
                  v-if="row.status === 'online' && row.waiting"
                  class="shrink-0 font-semibold text-warning"
                  :title="t('Waiting for an answer', '等待应答')"
                  data-testid="daemon-row-waiting"
                  >? {{ row.waiting }}</span
                >
              </span>
              <span v-if="p.followAtStartup" class="block text-caption text-accent" data-testid="daemon-follow-label">{{ t('Follow on startup', '启动时关注') }}</span>
              <dl v-if="p.id === daemons.current && details.length" class="mt-1.5 grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-caption" data-testid="daemon-detail">
                <template v-for="r in details" :key="r.k">
                  <dt class="text-dim">{{ r.k }}</dt>
                  <dd class="min-w-0 truncate font-mono tabular-nums text-muted" :title="r.v">{{ r.v }}</dd>
                </template>
              </dl>
            </span>
          </button>
          <span class="absolute right-1.5 top-1.5 flex items-center gap-0.5 opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 max-md:right-1 max-md:top-1 max-md:opacity-100">
            <IconButton
              v-for="action in actions" :key="action.kind"
              :icon="action.icon" :size="13"
              class="flex h-7 w-7 items-center justify-center rounded-control text-dim hover:bg-hover hover:text-fg max-md:size-10"
              :title="action.label" :aria-label="action.label + ' ' + label"
              :data-testid="'daemon-' + action.kind"
              @click.stop="view = { kind: action.kind, id: p.id }"
            />
          </span>
        </li>
      </ul>
      <div class="border-t border-line p-1.5">
        <button
          class="flex h-9 w-full items-center gap-2 max-md:h-11 rounded-control px-2.5 text-ui text-muted outline-none hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
          data-testid="daemon-add"
          @click="view = { kind: 'pair' }"
        >
          <Icon name="plus" :size="14" />
          {{ t('Add daemon', '添加 daemon') }}
        </button>
      </div>
    </div>

    <!-- add or pair again -->
    <div v-else-if="view.kind === 'pair'" class="p-3">
      <DaemonPair :key="'pair' + (view.id ?? '') + daemons.pairRequest.n" :id="view.id" :inline="inline" @cancel="back(view.id)" />
    </div>

    <!-- rename or move -->
    <div v-else-if="view.kind === 'edit'" class="p-3">
      <DaemonForm :key="'edit' + view.id" :id="view.id" @cancel="back(view.id)" @done="back(view.id)" @show="show" />
    </div>

    <!-- remove -->
    <div v-else-if="view.kind === 'remove' && removing" class="space-y-3 p-3" data-testid="daemon-remove-confirm">
      <h3 class="text-sm font-semibold [overflow-wrap:anywhere]">{{ t('Remove ', '移除 ') + profileLabel(removing) + t('?', '？') }}</h3>
      <p class="text-ui text-muted">
        {{
          t(
            'Its pairing and the drafts kept for it in this browser are forgotten. Nothing changes on the daemon; revoke this device on the daemon host.',
            '此浏览器中保存的配对凭据和草稿将被清除，daemon 上的内容不受影响；如需吊销该设备，请在 daemon 主机上操作。',
          )
        }}
      </p>
      <div class="flex justify-end gap-2">
        <Button size="sm" variant="ghost" data-testid="daemon-remove-cancel" @click="back(removing.id)">{{ t('Cancel', '取消') }}</Button>
        <Button size="sm" data-testid="daemon-remove-ok" @click="remove(removing.id)">{{ t('Remove', '移除') }}</Button>
      </div>
    </div>
  </div>
</template>
