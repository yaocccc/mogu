import type { RangeSummary, Item, SegmentDetails } from '@/protocol/types'
import { t } from '@/lib/i18n'

function ranges(value: unknown): string | undefined {
  const r = value as Partial<RangeSummary> | null
  if (!r || !Number.isSafeInteger(r.records) || (r.records ?? 0) <= 0 || !Array.isArray(r.ranges) || !r.ranges.length || r.ranges.length > 3) return
  if (r.more !== undefined && (!Number.isSafeInteger(r.more) || r.more < 0)) return
  const parts: string[] = []
  for (const p of r.ranges) {
    if (!Array.isArray(p) || p.length !== 2 || !p.every(Number.isSafeInteger) || p[0] <= 0 || p[1] < p[0]) return
    parts.push(p[0] === p[1] ? String(p[0]) : `${p[0]}–${p[1]}`)
  }
  if (r.more) parts.push(`…+${r.more}`)
  return `${r.records} (#${parts.join(', ')})`
}

export function handoffCaption(item?: Item): string {
  if (!item?.segmentId || !['user','history_gap'].includes(item.role)) return ''
  const h = (item.details as SegmentDetails | null)?.handoff
  if (!h) return ''
  const inc = ranges(h.included), omit = ranges(h.omitted)
  if (!inc || (h.target !== 'first' && h.target !== 'reused') || !(h.status === 'complete' && !h.omitted || h.status === 'excerpted' && omit)) return t('Handoff awaiting verification', '交接待核验')
  return [h.target === 'reused' ? t('Target reused','复用目标') : t('First use of target', '首次使用目标'), t('Included ', '已传递 ') + inc,
    omit ? t('Omitted ', '已省略 ') + omit : t('No omissions in this handoff', '本次交接无省略')].join(' · ')
}
