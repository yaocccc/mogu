import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { Methods, type SessionsListParams, type SessionsListResult, type SessionSummary } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { errorMessage, MoguError } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { knownSummaryTitle } from '@/lib/format'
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

const indexed = { indexed: true, limit: 20 }

/** A downward wheel lets the resume list grow even without a scrollbar. */
export function nearEnd(el: HTMLElement, e: Event) {
  if (e instanceof WheelEvent && e.deltaY <= 0) return false
  return el.scrollTop + el.clientHeight >= el.scrollHeight - 64
}
const changed = (e: unknown) => e instanceof MoguError && e.reason === 'list_changed'

function sameVersion(row: SessionSummary, old: SessionSummary) {
  return !!row.logicalId && old.logicalId === row.logicalId && old.modified === row.modified && old.availability === row.availability
}

// Preserve only a known display title for the same session/version during
// refresh. All identity, availability and action fields come from the new page.
function retainTitles(page: SessionsListResult, previous?: SessionsListResult) {
  if (!page.titlesPending || !previous || !page.sessions?.length) return page
  const sessions = page.sessions.map(row => {
    if (!row.logicalId || knownSummaryTitle(row)) return row
    const old = previous.sessions?.find(s => sameVersion(row, s))
    return old && knownSummaryTitle(old)
      ? { ...row, indexName: old.indexName, nativeName: old.nativeName, title: old.title }
      : row
  })
  return { ...page, sessions }
}

export function useSessionPages(mode: 'resume' | 'subtasks' = 'resume') {
  const pages = createSessionPages(mode)
  onScopeDispose(pages.reset)
  return pages
}

/** One cursor chain per scope. Dynamic owners must reset it on removal.
 * Refresh the head and pages awaiting titles. Subtasks also refresh
 * dispatch results, which can change without reordering the rows. */
export function createSessionPages(mode: 'sidebar' | 'resume' | 'subtasks') {
  const pages = shallowRef<SessionsListResult[]>([])
  const publishedHead = shallowRef<SessionsListResult>()
  // Keep incomplete pages in the cursor chain so sessions.changed can retry
  // them. Only publish new rows once the whole page is ready.
  const ready = computed(() => {
    if (mode === 'subtasks') return pages.value
    const stop = pages.value.findIndex(p => p.titlesPending && p.sessions?.some(s => !knownSummaryTitle(s)))
    return stop < 0 ? pages.value : pages.value.slice(0, stop)
  })
  const waiting = computed(() => ready.value.length < pages.value.length)
  const visible = computed(() => {
    if (ready.value.length || !waiting.value || !publishedHead.value) return ready.value
    // A deletion can pull a cold title onto the first page. Keep showing
    // surviving rows from the new snapshot, not stale actions or deleted rows.
    const previous = publishedHead.value.sessions ?? []
    const head = pages.value[0]
    // An updated survivor with its own title is safe to show in its new
    // position. Only reusing a previous title requires the same version.
    const sessions = head.sessions?.filter(row => previous.some(old =>
      sameVersion(row, old) || (row.logicalId && row.logicalId === old.logicalId && knownSummaryTitle(row))))
    return [{ ...head, sessions }]
  })
  const sessions = computed(() => visible.value.flatMap(p => p.sessions ?? []))
  const total = computed(() => pages.value[0]?.total)
  const next = computed(() => visible.value.at(-1)?.next)
  const pending = computed(() => pages.value.some(p => p.titlesPending))
  const busy = ref(false)
  const appending = ref(false)
  const error = ref('')
  const loading = computed(() => !visible.value.length && !error.value)
  let epoch = 0
  let refreshQueued = false
  let subtaskRestarted = false
  const removedDuringLoad: ((row: SessionSummary) => boolean)[] = []
  let params: SessionsListParams | undefined
  let request = call

  // Detach a transport immediately, invalidating both queued and late replies.
  // The sidebar can keep displaying pages while its workspace changes sockets.
  function detach() {
    epoch++
    params = undefined
    request = call
    busy.value = appending.value = false
    removedDuringLoad.length = 0
    refreshQueued = false
    error.value = ''
  }
  function reset() {
    detach()
    pages.value = []
    publishedHead.value = undefined
  }

  function publish(result: SessionsListResult[], excluded = removedDuringLoad) {
    pages.value = excluded.length ? result.map(page => ({
      ...page, sessions: page.sessions?.filter(row => !excluded.some(matches => matches(row))),
    })) : result
    if (mode === 'sidebar' && ready.value.length) publishedHead.value = pages.value[0]
  }

  function remove(matches: (row: SessionSummary) => boolean) {
    // Also filter an older reply still in flight, without cancelling a queued refresh.
    if (busy.value) removedDuringLoad.push(matches)
    if (pages.value.some(page => page.sessions?.some(matches))) publish(pages.value, [matches])
  }

  function start(scope: SessionsListParams) {
    reset()
    return attach(scope)
  }

  function attach(scope: SessionsListParams, send = call) {
    params = mode === 'subtasks' ? { ...scope, indexed: true, limit: 200 } : { ...scope, ...indexed }
    request = send
    return load()
  }

  async function load(append = false) {
    if (busy.value) {
      if (!append) refreshQueued = true
      return
    }
    if (!params || (append && (waiting.value || !next.value))) return
    if (!append) subtaskRestarted = false
    const id = epoch
    // A pinned workspace owns a separate socket. A guest chat reconnecting
    // changes the foreground generation, but cannot supersede that socket.
    const generation = request === call ? connection.generation : undefined
    const current = () => id === epoch && (generation == null || generation === connection.generation)
    busy.value = true
    appending.value = append
    error.value = ''
    try {
      const result = [...pages.value]
      const indices = append ? [result.length] : [0, ...result.flatMap((p, i) => i && (mode === 'subtasks' || p.titlesPending) ? [i] : [])]
      for (const i of indices) {
        const cursor = result[i - 1]?.next
        let page: SessionsListResult
        try {
          page = await request(Methods.SessionsList, cursor ? { ...params, cursor } : params)
        } catch (e) {
          if (!changed(e) || !current()) throw e
          // Subtasks automatically call more() after a restart. Bound retries
          // across the whole chain, not just this request.
          if (mode === 'subtasks') {
            if (subtaskRestarted) throw e
            subtaskRestarted = true
          }
          page = await request(Methods.SessionsList, params)
          if (current()) publish([retainTitles(page, result[0])])
          return
        }
        if (!current()) return
        if (page.next && result.slice(0, i).some(p => p.next === page.next)) throw new Error('repeated history cursor')
        page = retainTitles(page, result[i])
        if (page.next !== result[i]?.next) {
          result.splice(i, result.length - i, page)
          break
        }
        result[i] = page
      }
      publish(result)
    } catch (e) {
      if (current()) error.value = routeLabel(errorMessage(e))
    } finally {
      if (id === epoch) {
        busy.value = appending.value = false
        removedDuringLoad.length = 0
        if (current() && refreshQueued) {
          refreshQueued = false
          void load()
        }
      }
    }
  }

  return { pages, sessions, total, next, pending, waiting, busy, appending, loading, error, reset, remove, start, detach, attach, refresh: () => load(), more: () => load(true) }
}

/** Only an explicit archive-clear operation may enumerate the whole scope.
 * Never confirm a partial result or mix generations after a reconnect. */
export async function archiveSnapshot(current: () => boolean) {
  for (let attempt = 0; attempt < 2; attempt++) {
    const out: SessionSummary[] = []
    const seen = new Set<string>()
    let cursor: string | undefined
    try {
      do {
        const page = await call(Methods.SessionsList, { ...indexed, cwd: '', hidden: true, ...(cursor ? { cursor } : {}) })
        if (!current()) return
        out.push(...(page.sessions ?? []))
        cursor = page.next
        if (cursor && seen.has(cursor)) throw new Error('repeated archive cursor')
        if (cursor) seen.add(cursor)
        if (!cursor && page.total != null && (page.total !== out.length || new Set(out.map(s => s.logicalId)).size !== page.total)) {
          throw new Error('incomplete archive')
        }
      } while (cursor)
      return out
    } catch (e) {
      if (attempt === 0 && changed(e) && current()) continue
      throw e
    }
  }
}
