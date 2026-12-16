<script setup lang="ts">
import { computed } from 'vue'
import { workingParts } from '@/lib/working'
import { daemonNow } from '@/stores/daemon'
import { useClock } from '@/ui/timing'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { compactNumber, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { openLayer, ui } from '@/stores/ui'
import { Icon, Region, Tooltip } from '@/ui'
import ContextDialog from './ContextDialog.vue'
import { contextLevel, gitChanges } from './status'

// Both headers show context; only the desktop header includes Git.
const props = defineProps<{ tab: Tab | null; header?: boolean; inline?: boolean }>()
const meta = computed(() => tabMeta(props.tab))
const offline = computed(() => connection.state !== 'open')

const ctx = computed(() => {
  const s = meta.value?.stats
  const tokens = s?.contextTokens
  if (tokens == null || !Number.isFinite(tokens) || tokens < 0) return null
  const limit = s?.contextWindow && s.contextWindow > 0 ? s.contextWindow : meta.value?.model?.contextWindow
  const window = limit && Number.isFinite(limit) && limit > 0 ? limit : undefined
  const supplied = s?.contextPercent
  const value = supplied != null && Number.isFinite(supplied) && supplied >= 0 ? supplied : window ? tokens * 100 / window : undefined
  const pct = value == null ? '' : percent(value, 1)
  const counts = tokens.toLocaleString() + (window ? ' / ' + window.toLocaleString() : '') + ' tokens'
  const level = contextLevel(value)
  return {
    level, pct, value,
    tone: level === 'danger' ? 'text-danger' : level === 'warning' ? 'text-warning' : 'text-muted',
    label: pct || compactNumber(tokens) + ' tokens',
    used: window ? compactNumber(tokens) + '/' + compactNumber(window) : '',
    detail: t('Context', '上下文') + (pct ? ' ' + pct : '') + '\n' + counts,
  }
})
function openContext() {
  if (!props.tab || !ctx.value || ui.layers.length) return
  openLayer(ContextDialog, { tab: props.tab, detail: ctx.value.detail, percent: ctx.value.value })
}
const now = useClock(1000, daemonNow, () => !!props.inline && !!meta.value?.working?.active)
const run = computed(() => {
  const w = meta.value?.working
  return w?.active ? workingParts(w, now.value, true) : []
})

const git = computed(() => meta.value?.git ?? null)
const changes = computed(() => gitChanges(git.value))
const gitTitle = computed(() => {
  const g = git.value
  if (!g?.branch) return ''
  const c = changes.value
  if (!c) return t('Branch ', '分支 ') + g.branch + t(' · no changes', ' · 无改动')
  return t('Branch ', '分支 ') + g.branch + ' · ' + t(`${c.files} changed`, `${c.files} 处改动`) + (c.lines ? ' (' + c.lines + ')' : '')
})
</script>

<template>
  <div
    v-if="inline" class="flex h-7 min-w-0 items-center gap-1.5 font-mono text-meta text-muted tabular-nums"
    role="status" data-testid="task-metrics"
  >
    <template v-if="run.length > 1">
      <span class="truncate" data-testid="task-stats">{{ run.slice(0, -1).join(' · ') }}</span>
      <span aria-hidden="true">·</span>
    </template>
    <span class="shrink-0" data-testid="task-time">{{ run.at(-1) ?? '…' }}</span>
  </div>
  <template v-else-if="header">
    <Tooltip v-if="ctx" placement="bottom" :text="narrow ? '' : ctx.detail" class="pointer-events-auto shrink-0 [&>[role=tooltip]]:right-0 [&>[role=tooltip]]:left-auto [&>[role=tooltip]]:translate-x-0">
      <button
        type="button" aria-haspopup="dialog" :aria-label="ctx.detail.replace('\n', ' · ')"
        class="flex h-9 cursor-pointer items-center justify-center gap-1.5 rounded-control font-mono text-meta tabular-nums max-md:h-10 max-md:min-w-10 max-md:px-1.5"
        :class="ctx.tone" :data-level="ctx.level" data-testid="header-ctx" @click="openContext"
      >
        <Icon name="layers" :size="narrow ? 14 : 12" />
        <span>{{ narrow ? ctx.pct : ctx.label }}</span>
        <span v-if="!narrow && ctx.used" class="text-dim">{{ ctx.used }}</span>
      </button>
    </Tooltip>
    <span v-if="!narrow && git?.branch" class="flex min-w-0 max-w-48 items-center gap-1 font-mono text-meta text-muted" :title="gitTitle" data-testid="header-branch">
      <Icon name="branch" :size="12" class="shrink-0" />
      <span class="min-w-0 truncate">{{ git.branch }}</span>
      <span v-if="changes" class="shrink-0 tabular-nums" data-testid="header-git-changes">
        <template v-if="changes.added || changes.deleted"
          ><span class="text-success">+{{ changes.added }}</span> <span class="text-danger">−{{ changes.deleted }}</span></template
        >
        <template v-else>{{ t(`${changes.files} changed`, `${changes.files} 处改动`) }}</template>
      </span>
    </span>
  </template>
  <div v-else class="flex min-h-6 min-w-0 items-center gap-3 px-1 pt-1.5 text-meta text-dim empty:hidden" data-testid="composer-status">
    <Region id="composer.footer" :tab="tab" />
    <span v-if="offline" class="ml-auto shrink-0 text-warning">{{ t('Not connected', '未连接') }}</span>
  </div>
</template>
