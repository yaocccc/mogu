<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import { dashboardNumber } from './calendar'
import { dash } from './state'
import WidgetCard from './WidgetCard.vue'

/** The Git worktree of the tab's directory (fs.git with line counts). */
const props = defineProps<{ cwd: string }>()

const g = computed(() => (dash.gitCwd === props.cwd ? dash.git : null))
const ready = computed(() => dash.gitCwd === props.cwd && dash.gitReady)

function files(n: number): string {
  return language.value === 'zh' ? `${dashboardNumber(n)} 个文件有改动` : `${dashboardNumber(n)} changed ${n === 1 ? 'file' : 'files'}`
}

const state = computed(() => {
  const s = g.value
  if (!s) return null
  const changed = s.changedFiles ?? 0
  if (s.truncated) return { text: dashboardNumber(changed) + t('+ changed files · partial', '+ 个文件有改动 · 不完整'), tone: 'text-warning' }
  if ((s.conflicts ?? 0) > 0) return { text: files(changed) + t(' · conflicts', ' · 有冲突'), tone: 'text-danger' }
  if (changed === 0) return { text: t('clean', '无改动'), tone: 'text-success' }
  return { text: files(changed), tone: 'text-muted' }
})
const counts = computed(() => {
  const s = g.value
  if (!s) return []
  return [
    { label: t('Staged', '已暂存'), n: s.staged ?? 0 },
    { label: t('Modified', '已修改'), n: s.modified ?? 0 },
    { label: t('Untracked', '未跟踪'), n: s.untracked ?? 0 },
  ].filter((c) => c.n > 0)
})
</script>

<template>
  <WidgetCard icon="branch" :title="t('Worktree', '工作区')" testid="widget-worktree">
    <p v-if="!g" class="text-muted">{{ ready ? t('Not a worktree or Git unavailable', '不是 Git 工作区或 Git 不可用') : t('Checking Git…', '正在检查 Git…') }}</p>
    <div v-else class="space-y-2">
      <p class="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
        <span class="truncate font-mono text-[12.5px] text-fg">{{ g.branch || 'HEAD' }}</span>
        <span class="text-dim">·</span>
        <span v-if="state" :class="state.tone">{{ state.text }}</span>
      </p>
      <p v-if="g.linesKnown" class="flex gap-3 font-mono tabular-nums" data-testid="worktree-lines">
        <span :class="g.addedLines ? 'text-success' : 'text-dim'">+{{ dashboardNumber(g.addedLines ?? 0) }}</span>
        <span :class="g.deletedLines ? 'text-danger' : 'text-dim'">−{{ dashboardNumber(g.deletedLines ?? 0) }}</span>
      </p>
      <p v-else class="text-muted">{{ t('Tracked lines unavailable', '已跟踪文件的行数不可用') }}</p>
      <p v-if="counts.length" class="flex flex-wrap gap-x-3 gap-y-1 text-[12px] text-muted">
        <span v-for="c in counts" :key="c.label">{{ c.label }} <span class="text-fg tabular-nums">{{ dashboardNumber(c.n) }}</span></span>
      </p>
    </div>
  </WidgetCard>
</template>
