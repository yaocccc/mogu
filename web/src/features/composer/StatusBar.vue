<script setup lang="ts">
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { isBusy, tabMeta } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { compactNumber, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon, Region, Tooltip } from '@/ui'
import { contextLevel, gitChanges } from './status'

/**
 * The status line under the input box: the environment of the session on the
 * left (context use as a small ring, the Git branch and its changes, then any
 * extension widgets of region composer.footer), keyboard hints on the right.
 * It holds no controls; those stay inside the box.
 */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const busy = computed(() => isBusy(props.tab))
const offline = computed(() => connection.state !== 'open')

const ctx = computed(() => {
  const s = meta.value?.stats
  if (!s?.contextTokens) return null
  const value = Number.isFinite(s.contextPercent) ? Math.min(100, Math.max(0, s.contextPercent ?? 0)) : 0
  return {
    value,
    level: contextLevel(value),
    pct: percent(s.contextPercent, 1),
    used: compactNumber(s.contextTokens) + '/' + compactNumber(s.contextWindow),
    detail:
      t('Context', '上下文') +
      ' ' +
      percent(s.contextPercent, 1) +
      '\n' +
      (s.contextTokens ?? 0).toLocaleString() +
      ' / ' +
      (s.contextWindow ?? 0).toLocaleString() +
      ' ' +
      t('tokens', 'tokens'),
  }
})
// A 14px ring: r 5.5, stroke 2.
const R = 5.5
const CIRC = 2 * Math.PI * R
const dash = computed(() => {
  const v = ctx.value?.value ?? 0
  const on = v > 0 ? Math.max(CIRC * 0.04, (CIRC * v) / 100) : 0
  return on.toFixed(2) + ' ' + CIRC.toFixed(2)
})
const ringClass = computed(() => (ctx.value?.level === 'danger' ? 'stroke-danger' : ctx.value?.level === 'warning' ? 'stroke-warning' : 'stroke-meter'))

const git = computed(() => meta.value?.git ?? null)
const changes = computed(() => gitChanges(git.value))
const gitTitle = computed(() => {
  const g = git.value
  if (!g?.branch) return ''
  const c = changes.value
  if (!c) return t('Branch ', '分支 ') + g.branch + t(' · no changes', ' · 无改动')
  return t('Branch ', '分支 ') + g.branch + ' · ' + t(`${c.files} changed`, `${c.files} 处改动`) + (c.lines ? ' (' + c.lines + ')' : '')
})

const hint = computed(() => {
  if (!props.tab || meta.value?.readOnly) return ''
  return busy.value
    ? t('Enter steers · Esc stops · Shift+Enter new line', 'Enter 引导 · Esc 中止 · Shift+Enter 换行')
    : t('Enter sends · Shift+Enter new line', 'Enter 发送 · Shift+Enter 换行')
})
</script>

<template>
  <div class="flex min-h-6 min-w-0 items-center gap-3 px-1 pt-1.5 text-meta text-dim" data-testid="composer-status">
    <div class="flex min-w-0 flex-1 items-center gap-3">
      <Tooltip v-if="ctx" :text="ctx.detail" class="shrink-0">
        <span
          class="flex items-center gap-1.5 font-mono tabular-nums"
          :class="ctx.level === 'danger' ? 'text-danger' : ctx.level === 'warning' ? 'text-warning' : ''"
          tabindex="0"
          :aria-label="ctx.detail.replace('\n', ' · ')"
          data-testid="footer-ctx"
          :data-level="ctx.level"
        >
          <svg width="14" height="14" viewBox="0 0 14 14" class="shrink-0 -rotate-90" aria-hidden="true">
            <circle cx="7" cy="7" :r="R" fill="none" class="stroke-meter-track" stroke-width="2" />
            <circle
              v-if="ctx.value > 0"
              cx="7"
              cy="7"
              :r="R"
              fill="none"
              :class="ringClass"
              stroke-width="2"
              stroke-linecap="round"
              :stroke-dasharray="dash"
              data-testid="footer-ctx-ring"
            />
          </svg>
          <span>{{ ctx.pct }}</span>
          <span class="hidden text-dim sm:inline">{{ ctx.used }}</span>
        </span>
      </Tooltip>
      <span v-if="git?.branch" class="flex min-w-0 items-center gap-1 font-mono" :title="gitTitle" data-testid="footer-branch">
        <Icon name="branch" :size="12" class="shrink-0" />
        <span class="min-w-0 truncate">{{ git.branch }}</span>
        <span v-if="changes" class="shrink-0 tabular-nums" data-testid="footer-git-changes">
          <template v-if="changes.added || changes.deleted"
            ><span class="text-success">+{{ changes.added }}</span> <span class="text-danger">−{{ changes.deleted }}</span></template
          >
          <template v-else>{{ t(`${changes.files} changed`, `${changes.files} 处改动`) }}</template>
        </span>
      </span>
      <Region id="composer.footer" :tab="tab" />
    </div>
    <span v-if="offline" class="shrink-0 text-warning" data-testid="footer-hint">{{ t('Not connected', '未连接') }}</span>
    <span v-else-if="hint" class="hidden shrink-0 sm:inline" data-testid="footer-hint">{{ hint }}</span>
  </div>
</template>
