import { computed, ref } from 'vue'
import type { ActivityWindow, PluginCard, PluginMeterCard } from '@/protocol/types'
import { connection } from '@/stores/connection'
import { daemon, daemonNow } from '@/stores/daemon'
import { checklistProgress } from '../plugins/cards'
import { isBuiltin, visibleWidgets, type BuiltinId } from './layout'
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
 * Invalid or empty contributions don't reserve a slot in the grid.
 */
export const meterCards = computed(() => {
  const cards = dash.data?.pluginMeters
  const visible: PluginMeterCard[] = []
  if (!Array.isArray(cards)) return visible
  for (const card of cards) {
    if (!card || typeof card.id !== 'string' || !card.id || typeof card.title !== 'string' || !Array.isArray(card.meters)) continue
    const title = oneLine(card.title)
    if (!title) continue
    const titleZh = typeof card.titleZh === 'string' ? oneLine(card.titleZh) : undefined
    const meters = card.meters.flatMap(m => {
      if (!m || typeof m.label !== 'string' || !Number.isFinite(m.percent) || m.percent < 0 || m.percent > 100) return []
      const label = oneLine(m.label)
      return label ? [{ ...m, label }] : []
    })
    if (meters.length) visible.push({
      id: card.id, title, titleZh, meters,
      variant: card.variant, popover: card.popover, details: card.details,
    })
  }
  return visible
})

type DisplayWidget =
  | { kind: 'builtin'; id: BuiltinId }
  | { kind: 'card'; id: `card:${string}`; card: PluginCard; progress?: string }
  | { kind: 'meter'; id: `meter:${string}`; card: PluginMeterCard }

/** Join live content to the local order by identity, never by title or index. */
export const displayWidgets = computed(() => {
  const byId = new Map<string, DisplayWidget>()
  const cards = dash.data?.pluginCards
  if (Array.isArray(cards)) for (const card of cards) {
    if (!card || typeof card.id !== 'string' || typeof card.title !== 'string' || typeof card.text !== 'string') continue
    const id = `card:${card.id}` as const
    const progress = checklistProgress(card, daemon.info?.features?.includes('pluginActionsV1') === true)
    byId.set(id, { kind: 'card', id, card, progress })
  }
  for (const card of meterCards.value) {
    const id = `meter:${card.id}` as const
    byId.set(id, { kind: 'meter', id, card })
  }
  const list: DisplayWidget[] = []
  for (const id of visibleWidgets()) {
    if (isBuiltin(id)) list.push({ kind: 'builtin', id })
    else {
      const w = byId.get(id)
      if (w) list.push(w)
    }
  }
  return list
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
