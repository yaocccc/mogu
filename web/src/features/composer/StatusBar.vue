<script setup lang="ts">
import { computed } from 'vue'
import { workingParts } from '@/lib/working'
import { daemon, daemonNow } from '@/stores/daemon'
import { useClock } from '@/ui/timing'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { compactNumber, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { openLayer, ui } from '@/stores/ui'
import { Icon, Region, Tooltip } from '@/ui'
import { bindingKey } from '@/stores/routes'
import ContextDialog from './ContextDialog.vue'
import { contextLevel, gitChanges, withLines } from './status'
import { gitLinesKey, useGitLines } from './useGitLines'

// Both headers show context and Git; the composer instance shows neither.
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
function openContext(event: MouseEvent) {
  if (!props.tab || !ctx.value || ui.layers.length) return
  openLayer(ContextDialog, {
    tab: props.tab, detail: ctx.value.detail, percent: ctx.value.value, trigger: event.currentTarget,
    scope: bindingKey(props.tab), binding: daemon.info?.pluginBindings?.['header.ctx_stat'],
  })
}
const now = useClock(1000, daemonNow, () => !!props.inline && !!meta.value?.working?.active)
const run = computed(() => {
  const w = meta.value?.working
  return w?.active ? workingParts(w, now.value, true) : []
})

const git = computed(() => meta.value?.git ?? null)
const counted = computed(() => gitChanges(git.value))
// SessionMeta.Git counts files only: the header asks fs.git for line
// counts of a changed work tree. The composer instance never asks.
const cwd = computed(() => meta.value?.cwd ?? '')
const linesKey = computed(() => {
  const g = git.value
  if (!props.header || offline.value || !g || !cwd.value || !counted.value || counted.value.known) return ''
  return gitLinesKey(cwd.value, g, !!meta.value?.busy)
})
const fetched = useGitLines(linesKey, cwd)
const changes = computed(() => withLines(counted.value, linesKey.value ? fetched.value : null, git.value?.branch ?? ''))
const gitTitle = computed(() => {
  const g = git.value
  if (!g?.branch) return ''
  const c = changes.value
  if (!c) return t('Branch ', '分支 ') + g.branch + t(' · no changes', ' · 无改动')
  return t('Branch ', '分支 ') + g.branch + ' · ' + t(`${c.files} changed`, `${c.files} 处改动`) + (c.lines ? ' (' + c.lines + ')' : '')
})
// Phones abbreviate only large counts; the title keeps the exact numbers.
const count = (n: number) => narrow.value && n >= 1000 ? compactNumber(n) : String(n)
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
    <!-- 16px from the context usage: the phone button's own 6px padding counts. -->
    <span
      v-if="git?.branch"
      class="pointer-events-auto flex h-9 max-w-48 shrink-[3] cursor-pointer items-center gap-1 font-mono text-meta text-muted max-md:h-10 max-md:max-w-[45%] max-[25rem]:max-w-1/3 max-[25rem]:gap-0.5"
      :class="ctx && 'ml-2 max-md:ml-0.5'" :title="gitTitle" data-testid="header-branch"
    >
      <Icon name="branch" :size="12" class="shrink-0" />
      <span class="min-w-0 truncate" data-testid="header-branch-name">{{ git.branch }}</span>
      <span v-if="changes?.lines" class="inline-flex shrink-0 gap-0.5 tabular-nums" data-testid="header-git-changes"
        ><span v-if="changes.added" class="text-success">+{{ count(changes.added) }}</span> <span v-if="changes.deleted" class="text-danger">−{{ count(changes.deleted) }}</span></span
      >
    </span>
  </template>
  <div v-else class="flex min-h-6 min-w-0 items-center gap-3 px-1 pt-1.5 text-meta text-dim empty:hidden" data-testid="composer-status">
    <Region id="composer.footer" :tab="tab" />
    <span v-if="offline" class="ml-auto shrink-0 text-warning">{{ t('Not connected', '未连接') }}</span>
  </div>
</template>
