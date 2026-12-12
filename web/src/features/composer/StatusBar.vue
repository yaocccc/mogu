<script setup lang="ts">
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { isBusy, tabMeta } from '@/stores/sessions'
import { routed } from '@/stores/routes'
import { connection } from '@/stores/connection'
import { compactNumber, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon, Region, Tooltip } from '@/ui'
import { contextLevel, gitChanges } from './status'

/**
 * The status line under the input box: the environment of the session on the
 * left (context use behind a layers icon, the Git branch and its changes, then any
 * extension widgets of region composer.footer), keyboard hints on the right.
 * It holds no controls; those stay inside the box.
 */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))
const busy = computed(() => isBusy(props.tab))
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
  return {
    level: contextLevel(value),
    label: pct || compactNumber(tokens) + ' tokens',
    used: window ? compactNumber(tokens) + '/' + compactNumber(window) : '',
    detail: t('Context', '上下文') + (pct ? ' ' + pct : '') + '\n' + counts,
  }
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

const hint = computed(() => {
  if (!props.tab || meta.value?.readOnly) return ''
  if (busy.value && routed()) return t('Enter submits · Esc stops · Shift+Enter new line', 'Enter 提交 · Esc 中止 · Shift+Enter 换行')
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
          <Icon name="layers" :size="12" class="shrink-0" />
          <span>{{ ctx.label }}</span>
          <span v-if="ctx.used" class="hidden text-dim sm:inline">{{ ctx.used }}</span>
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
