<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { daemonNow } from '@/stores/daemon'
import { COLUMN_CLASS } from '@/ext'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Icon } from '@/ui'
import { timeOf, workingParts } from './stats'

/**
 * The state of the tab's run, like the terminal client's working line: live
 * metrics while it works, the last run's metrics once it settles, read-only
 * and failure states. It sits right above the composer (region
 * composer.above), so it stays put while the transcript scrolls. It shares
 * the look of the status line under the input box: 12px, monospaced
 * figures, dim "·" separators (no colours of their own while the text
 * sweeps, so the sweep runs through them).
 */
const props = defineProps<{ tab: Tab | null }>()
const meta = computed(() => tabMeta(props.tab))

const now = ref(daemonNow())
let timer: ReturnType<typeof setInterval> | undefined
const ticking = computed(() => !!meta.value && (meta.value.working?.active || meta.value.busy))
watch(
  ticking,
  (on) => {
    clearInterval(timer)
    timer = undefined
    if (on) {
      now.value = daemonNow()
      timer = setInterval(() => (now.value = daemonNow()), 1000)
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => clearInterval(timer))

type Line = { kind: 'spin' | 'done' | 'error' | 'muted'; text: string; parts?: string[] } | null

const metrics = (kind: 'spin' | 'done', parts: string[]): Line => ({ kind, text: parts.join(' · '), parts })

const line = computed<Line>(() => {
  const m = meta.value
  const tab = props.tab
  if (!tab) return null
  if (tab.sending && tab.phase !== 'ready') return { kind: 'spin', text: t('Starting…', '正在启动…') }
  if (!m || tab.phase !== 'ready') return null
  if (m.readOnly) {
    // Only a named owner means another instance holds the writer lock; other
    // read-only causes (e.g. an unverified handoff) are reported elsewhere.
    const owner = oneLine(m.owner)
    const text = owner ? t('Read-only · held by another instance', '只读 · 由另一个实例写入') + ' · ' + owner : t('Read-only', '只读')
    return { kind: m.busy ? 'spin' : 'muted', text }
  }
  if (m.phase === 'failed') return { kind: 'error', text: t('Pi exited: ', 'Pi 已退出：') + oneLine(m.error) + t(' · send a message to retry', ' · 发送消息以重试') }
  if (m.compacting) return { kind: 'spin', text: t('Compacting context…', '正在压缩上下文…') }
  const w = m.working
  if (w?.active) return metrics('spin', workingParts(w, now.value, true))
  if (tab.sending || m.busy || m.phase === 'starting') return { kind: 'spin', text: t('Working…', '运行中…') }
  if (w?.present && timeOf(w.ended)) return metrics('done', workingParts(w, timeOf(w.ended), true))
  return null
})
</script>

<template>
  <div v-if="line" class="shrink-0" :class="COLUMN_CLASS">
    <div
      class="flex min-h-7 min-w-0 items-center gap-2 px-1 pt-1 text-meta"
      :class="line.kind === 'error' ? 'text-danger' : 'text-muted'"
      data-testid="working"
      :data-state="line.kind"
      role="status"
    >
      <!-- No spinner or tick in front: the line starts with "n turns" (a
           running line sweeps instead). Only an error keeps its icon. -->
      <Icon v-if="line.kind === 'error'" name="alert" :size="13" class="shrink-0" />
      <span class="min-w-0 truncate font-mono tabular-nums" :class="line.kind === 'spin' && 'mg-sweep'" :title="line.text"
        ><template v-if="line.parts"
          ><template v-for="(p, i) in line.parts" :key="i"
            ><span v-if="i" class="px-1.5" :class="line.kind !== 'spin' && 'text-dim'" aria-hidden="true">·</span
            ><span :class="line.kind !== 'spin' && i === 0 && 'text-fg/80'">{{ p }}</span></template
          ></template
        ><template v-else>{{ line.text }}</template></span
      >
    </div>
  </div>
</template>
