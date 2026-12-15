import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { Methods, type SessionsListParams, type SessionsListResult, type SessionSummary } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { errorMessage, MoguError } from '@/protocol/errors'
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

const indexed = { indexed: true, limit: 20 }

/** A downward wheel lets the resume list grow even without a scrollbar. */
export function nearEnd(el: HTMLElement, e: Event) {
  if (e instanceof WheelEvent && e.deltaY <= 0) return false
  return el.scrollTop + el.clientHeight >= el.scrollHeight - 64
}
const changed = (e: unknown) => e instanceof MoguError && e.reason === 'list_changed'

/** One cursor chain per scope. Refresh the head and only already loaded pages
 * awaiting titles. An unchanged cursor authenticates the remaining pages. */
export function useSessionPages() {
  const pages = shallowRef<SessionsListResult[]>([])
  const sessions = computed(() => pages.value.flatMap(p => p.sessions ?? []))
  const total = computed(() => pages.value[0]?.total)
  const next = computed(() => pages.value.at(-1)?.next)
  const pending = computed(() => pages.value.some(p => p.titlesPending))
  const busy = ref(false)
  const error = ref('')
  const loading = computed(() => !pages.value.length && !error.value)
  let epoch = 0
  let refreshQueued = false
  let params: SessionsListParams | undefined
  let request = call

  // Detach a transport immediately, invalidating both queued and late replies.
  // The sidebar can keep displaying pages while its workspace changes sockets.
  function detach() {
    epoch++
    params = undefined
    request = call
    busy.value = false
    refreshQueued = false
    error.value = ''
  }
  function reset() {
    detach()
    pages.value = []
  }
  onScopeDispose(reset)

  function start(scope: SessionsListParams, logical: boolean) {
    reset()
    return attach(scope, logical)
  }

  function attach(scope: SessionsListParams, logical: boolean, send = call) {
    // File-only connections cannot negotiate cursors or indexed lists.
    params = { ...scope, ...(logical ? indexed : { limit: 500 }) }
    request = send
    return load()
  }

  async function load(append = false) {
    if (busy.value) {
      if (!append) refreshQueued = true
      return
    }
    if (!params || (append && !next.value)) return
    const id = epoch
    // A pinned workspace owns a separate socket. A guest chat reconnecting
    // changes the foreground generation, but cannot supersede that socket.
    const generation = request === call ? connection.generation : undefined
    const current = () => id === epoch && (generation == null || generation === connection.generation)
    busy.value = true
    error.value = ''
    try {
      const result = [...pages.value]
      const indices = append ? [result.length] : [0, ...result.flatMap((p, i) => i && p.titlesPending ? [i] : [])]
      for (const i of indices) {
        const cursor = result[i - 1]?.next
        let page: SessionsListResult
        try {
          page = await request(Methods.SessionsList, cursor ? { ...params, cursor } : params)
        } catch (e) {
          if (!changed(e) || !current()) throw e
          // The list moved: discard this chain and restart once.
          page = await request(Methods.SessionsList, params)
          if (current()) pages.value = [page]
          return
        }
        if (!current()) return
        if (page.next && result.slice(0, i).some(p => p.next === page.next)) throw new Error('repeated history cursor')
        if (page.next !== result[i]?.next) {
          result.splice(i, result.length - i, page)
          break
        }
        result[i] = page
      }
      pages.value = result
    } catch (e) {
      if (current()) error.value = routeLabel(errorMessage(e))
    } finally {
      if (id === epoch) {
        busy.value = false
        if (current() && refreshQueued) {
          refreshQueued = false
          void load()
        }
      }
    }
  }

  return { pages, sessions, total, next, pending, busy, loading, error, reset, start, detach, attach, refresh: () => load(), more: () => load(true) }
}

/** Only an explicit archive-clear operation may enumerate the whole scope.
 * Never confirm a partial result or mix generations after a reconnect. */
export async function archiveSnapshot(current: () => boolean) {
  const out: SessionSummary[] = []
  const seen = new Set<string>()
  let cursor: string | undefined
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
}
