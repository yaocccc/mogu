<script setup lang="ts">
import { useClock } from '@/ui/timing'
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { isBusy, tabMeta } from '@/stores/sessions'
import { daemonNow } from '@/stores/daemon'
import { COLUMN_CLASS } from '@/ext'
import { narrow } from '@/lib/media'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { Icon, Region } from '@/ui'
import { timeOf, workingParts } from '@/lib/working'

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

const now = useClock(1000, daemonNow, () => !narrow.value && !!(meta.value?.working?.active || meta.value?.busy))

type Line = { kind: 'spin' | 'done' | 'error' | 'muted'; text: string; parts?: string[] } | null

const metrics = (kind: 'spin' | 'done', parts: string[]): Line => ({ kind, text: parts.join(' · '), parts })

const line = computed<Line>(() => {
  const m = meta.value
  const tab = props.tab
  if (!tab) return null
  // A resubscribe to the same handle keeps its last snapshot until the new
  // one arrives: keep showing it rather than blinking the line away.
  const shown = tab.phase === 'ready' || (tab.phase === 'subscribing' && !!tab.session && m?.session === tab.session)
  if (!narrow.value && tab.sending && !shown) return { kind: 'spin', text: t('Starting…', '正在启动…') }
  if (!m || !shown) return null
  if (m.readOnly) {
    // An owner reported by the daemon is shown as received; other read-only
    // causes (e.g. an unverified handoff) are reported elsewhere.
    const owner = oneLine(m.owner)
    const text = owner ? t('Read-only', '只读') + ' · ' + owner : t('Read-only', '只读')
    return { kind: m.busy ? 'spin' : 'muted', text }
  }
  if (m.phase === 'failed') return { kind: 'error', text: t('Pi exited: ', 'Pi 已退出：') + oneLine(m.error) + t(' · send a message to retry', ' · 发送消息以重试') }
  if (narrow.value) return null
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
  <div v-else-if="narrow && isBusy(tab)" class="min-w-0 shrink-0" :class="COLUMN_CLASS" data-testid="task-row">
    <div class="px-1 py-0.5">
      <Region id="composer.metrics" single :tab="tab" inline />
    </div>
  </div>
</template>
