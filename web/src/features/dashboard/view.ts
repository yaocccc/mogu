import { computed, ref } from 'vue'
import type { ActivityWindow, PluginMeterCard } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemonNow } from '@/stores/daemon'
import { pluginMetersVisible } from '@/stores/pluginMeters'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { dash } from './state'
import { statsOf, validWindow } from './calendar'

/**
 * Presentation state shared by the dashboard widgets. `now` is the daemon's
 * clock, refreshed by the home view every half minute (countdowns and the
 * day boundary only need minute resolution).
 */
export const now = ref(daemonNow())

export function tickNow(): void {
  now.value = daemonNow()
}

/**
 * Invalid or empty contributions don't reserve a slot in the grid, nor do
 * plugins hidden in this browser's settings (the snapshot stays intact).
 */
export const meterCards = computed(() => {
  const cards = dash.data?.pluginMeters
  const visible: PluginMeterCard[] = []
  if (!Array.isArray(cards)) return visible
  for (const card of cards) {
    if (!card || typeof card.id !== 'string' || !card.id || !pluginMetersVisible(card.id) || typeof card.title !== 'string' || !Array.isArray(card.meters)) continue
    const title = oneLine(card.title)
    if (!title) continue
    const titleZh = typeof card.titleZh === 'string' ? oneLine(card.titleZh) : undefined
    const meters = card.meters.flatMap(m => {
      if (!m || typeof m.label !== 'string' || !Number.isFinite(m.percent) || m.percent < 0 || m.percent > 100) return []
      const label = oneLine(m.label)
      return label ? [{ ...m, label }] : []
    })
    if (meters.length) visible.push({ id: card.id, title, titleZh, meters })
  }
  return visible
})

export const disconnected = computed(() => connection.state !== 'open')
export const failed = computed(() => !!dash.off || !!dash.data?.failed)
export const unsupported = computed(() => dash.off === 'unsupported')
/** Waiting for the daemon's first (or a loading) snapshot. */
export const waiting = computed(() => !disconnected.value && dash.active && !failed.value && (!dash.data || !!dash.data.loading))
export const activityWindow = computed<ActivityWindow | null>(() => {
  const w = dash.data?.window
  return validWindow(w) ? w : null
})
export const stats = computed(() => statsOf(dash.data, now.value))
/** A cached snapshot whose statistics are still today's. */
export const cached = computed(() => !!dash.data?.stale && !!stats.value)
/** A cached snapshot from an earlier day: only the heatmap stays. */
export const staleDay = computed(() => !!dash.data?.stale && !!activityWindow.value && !stats.value && !waiting.value)

/** missingText explains why a statistics widget has nothing to show. */
export function missingText(): string {
  if (waiting.value) return t('Loading history…', '正在加载历史…')
  if (staleDay.value) return t("Today's statistics will appear after the history scan", '历史扫描完成后显示今日统计')
  if (disconnected.value) return t('Daemon disconnected', '与 daemon 断开')
  if (unsupported.value) return t('This daemon has no history statistics', '此 daemon 不提供历史统计')
  return t('History unavailable', '历史不可用')
}
