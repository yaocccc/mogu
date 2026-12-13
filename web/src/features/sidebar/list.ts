import { Methods, type ScanStatus, type SessionSummary } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { MoguError } from '@/protocol/errors'

import { t } from '@/lib/i18n'
import { routeLabel } from '@/stores/routes'

export function availability(value?: string) {
  switch (value) {
    case undefined: case '': case 'available': return ''
    case 'missing': return t('Native history missing', '缺少原生历史')
    case 'unavailable': return t('History unavailable', '历史不可用')
    case 'unknown': return t('Availability unknown', '可用性未知')
    default: return t('Availability: ', '可用性：') + routeLabel(value)
  }
}
/** Keep filters fixed while following metadata page cursors. Never merge a
 * changed listing or a response from a different daemon into this page. */
export async function sessionRows(cwd: string, limit: number, hidden = false, request = call): Promise<{sessions:SessionSummary[]; discovery:ScanStatus[]}> {
  const generation = connection.generation
  for (let attempt=0; ;attempt++) {
    const out: SessionSummary[] = [], seen = new Set<string>()
    const scans = new Map<string, ScanStatus>()
    let cursor: string | undefined
    try {
      do {
        const res = await request(Methods.SessionsList,{cwd,limit,...(hidden ? {hidden} : {}),...(cursor ? {cursor} : {})})
        if (generation !== connection.generation) throw new Error('connection changed')
        out.push(...(res.sessions ?? []))
        for (const s of res.discovery ?? []) scans.set(s.instance,s)
        cursor = res.next
        if (cursor && seen.has(cursor)) throw new Error('repeated history cursor')
        if (cursor) seen.add(cursor)
      } while (cursor)
      return { sessions:out, discovery:[...scans.values()] }
    } catch(e) {
      if (!(attempt === 0 && e instanceof MoguError && e.reason === 'list_changed' && connection.generation === generation)) throw e
    }
  }
}
