<script setup lang="ts">
import { computed } from 'vue'
import { narrow } from '@/lib/media'
import { baseName, relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { BrandIcon, Icon, Spinner, type MenuEntry } from '@/ui'
import { closeDrawer } from '@/stores/ui'
import SidebarRowAction from './SidebarRowAction.vue'
import { useHoldMenu } from './holdMenu'
import type { RowState } from './history'

export interface SessionRow {
  key: string
  state: RowState
  title: string
  hint: string
  host: string
  project: string
  prefix: boolean
  logo: string
  brandTooltip: string
  worktree?: string
  depth: number
  current: boolean
  unread: boolean
  availability?: string
  saved: boolean
  at: number
  menu: MenuEntry[]
  open: () => void
  attached: boolean
}
const props = defineProps<{ rows: SessionRow[]; now: number; grouped?: boolean }>()
const holdMenu = useHoldMenu()
const hasBrand = computed(() => props.rows.some(row => row.logo))

function elapsed(at: number) {
  const minutes = Math.max(0, Math.floor((props.now - at) / 60_000))
  if (!minutes) return t('now', '刚刚')
  if (minutes < 60) return `${minutes}m`
  if (minutes < 1440) return `${Math.floor(minutes / 60)}h`
  return `${Math.floor(minutes / 1440)}d`
}
</script>

<template>
  <ul class="space-y-px" :class="grouped && 'pl-5'">
    <li v-for="row in rows" :key="row.key" v-bind="narrow && row.menu.length ? holdMenu : {}"
      class="group relative rounded-control" :class="row.current ? 'bg-selected' : 'hover:bg-hover'"
      :data-testid="row.attached ? 'active-row' : row.saved ? 'history-row' : 'history-live'"
      :data-state="row.state" :data-depth="row.depth">
      <button class="mg-sidebar-entry gap-1.5 max-md:h-10"
        :style="row.depth > 1 ? { paddingLeft: row.depth * 12 + 'px' } : undefined"
        :title="row.hint" :aria-current="row.current ? 'page' : undefined"
        :data-testid="row.attached ? 'active-entry' : 'session-entry'" :data-active="row.current" :data-state="row.state"
        @click="row.open(); closeDrawer()">
        <span v-if="row.depth" class="w-3 shrink-0 text-muted" aria-hidden="true">↳</span>
        <span class="row-label flex min-w-0 flex-1 items-center" :data-testid="row.attached ? 'active-row-label' : undefined"
          :title="(row.host ? row.host + ' ' : '') + (row.project ? row.project + '/' : '') + row.title">
          <span v-if="hasBrand" class="mr-2 flex size-4 shrink-0 items-center justify-center text-muted"
            :title="row.brandTooltip || undefined" data-testid="session-brand">
            <BrandIcon v-if="row.logo" :logo="row.logo" :size="15" />
          </span>
          <span v-if="!grouped && row.host" class="mr-1 max-w-[20%] shrink-0 truncate text-caption text-muted" data-testid="row-daemon">{{ row.host }}</span>
          <template v-if="!grouped && row.prefix && row.project">
            <span class="shrink-0 truncate text-dim" :class="row.host || row.worktree ? 'max-w-[24%]' : 'max-w-[40%]'" data-testid="row-project">{{ row.project }}</span>
            <span class="shrink-0 text-dim" aria-hidden="true">/</span>
          </template>
          <template v-if="row.worktree">
            <span class="max-w-[32%] shrink-0 truncate text-dim" :title="row.worktree" data-testid="recent-worktree">{{ baseName(row.worktree) }}</span>
            <span class="shrink-0 text-dim" aria-hidden="true">/</span>
          </template>
          <span class="min-w-0 flex-1 truncate" :class="[row.current && 'font-medium', row.state === 'working' ? 'mg-sweep' : 'text-fg']"
            :data-testid="row.attached ? 'active-title' : row.saved ? 'history-title' : 'entry-title'">{{ row.title }}<template v-if="row.availability"> {{ row.availability }}</template></span>
        </span>
        <span v-if="row.state || row.unread" class="row-status flex size-4 shrink-0 items-center justify-center" data-testid="row-status">
          <span v-if="row.state === 'waiting'" class="size-2 rounded-full bg-warning"
            :title="t('Waiting for an answer', '等待应答')" role="img" :aria-label="t('Waiting for an answer', '等待应答')" data-testid="waiting-mark" />
          <Spinner v-else-if="row.state === 'working'" class="size-4 text-accent" data-testid="active-spinner" />
          <span v-else-if="row.unread" class="flex text-status-done" :title="t('Finished while you were away', '在你离开时已完成')"
            data-testid="state-dot" data-dot="done"><Icon name="check" :size="14" :stroke="3" /></span>
        </span>
        <span v-if="!row.state && row.at" class="flex shrink-0 items-center justify-end text-ui tabular-nums text-muted" data-testid="row-meta"
          :class="row.menu.length > 0 && 'md:group-focus-within:invisible md:group-hover:invisible md:group-has-[[aria-expanded=true]]:invisible'">
          <span :title="relativeTime(row.at, now)" data-testid="history-time">{{ elapsed(row.at) }}</span>
        </span>
      </button>
      <SidebarRowAction v-if="row.menu.length" :current="row.current"
        :menu="{ entries: row.menu, label: t('Session actions', '会话操作'), testid: 'history-more' }"
        :actions-testid="row.attached ? 'active-actions' : 'row-actions'" />
    </li>
  </ul>
</template>

<style scoped>
/* Overlay the desktop actions without reflowing the title or hiding its status. */
@media (width >= 48rem) {
  li:is(:hover, :focus-within, :has([aria-expanded="true"])) > button:not(:last-child):has(.row-status) {
    --actions-width: 1.5rem;
    .row-label {
      mask-image: linear-gradient(to left, transparent var(--actions-width), black calc(var(--actions-width) + 1rem));
    }
    .row-status {
      translate: calc(-1 * var(--actions-width));
      z-index: 1;
    }
  }
}
</style>
