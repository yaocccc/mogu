import { reactive } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import { connection } from '@/stores/connection'
import { activeHosts } from '@/stores/active'
import { chatId, checkDaemon, daemons, profileById, credentialOf, type DaemonCheck } from '@/stores/daemons'

/**
 * Status of the saved daemons that are not the live connection, while the
 * switcher is open: a round of short probes (checkDaemon: daemon.info, then
 * sessions.live, then close) when it opens and about every 10 seconds
 * after, at most three at a time. Nothing runs while the page is hidden;
 * closing the switcher stops it, and answers of an older round are dropped.
 */
export const probes = reactive<Record<string, DaemonCheck>>({})

const EVERY = 10_000
const TIMEOUT = 3000
const CONCURRENCY = 3

type Checker = (url: string, credential: string, timeoutMs: number, signal: AbortSignal) => Promise<DaemonCheck>
const defaultCheck: Checker = (url, credential, ms, signal) => checkDaemon(url, credential, ms, { signal })

/** For tests: replaces the probe of one daemon. */
let checker = defaultCheck
export function setChecker(fn: Checker | null): void {
  checker = fn ?? defaultCheck
}

let active = false
let round = 0
let running = 0
let timer: ReturnType<typeof setInterval> | undefined
let abort: AbortController | null = null

/** liveId is the profile served by the live connection, or ''. */
export function liveId(): string {
  const s = connection.state
  return s === 'open' || s === 'connecting' || s === 'reconnecting' ? chatId() : ''
}

function hidden(): boolean {
  return typeof document !== 'undefined' && document.visibilityState === 'hidden'
}

async function runRound(only?: string): Promise<void> {
  if (!active || hidden() || (running && !only)) return
  const r = round
  const signal = abort!.signal
  const queue = daemons.profiles.map((p) => p.id).filter((id) => id !== liveId() && !activeHosts.has(id) && (!only || id === only))
  for (const id of queue) if (!probes[id] || only) probes[id] = { ...(probes[id] ?? { working: 0, waiting: 0 }), status: 'checking' }
  running++
  const work = async () => {
    for (let id = queue.shift(); id; id = queue.shift()) {
      const p = profileById(id)
      if (!p || activeHosts.has(id) || id === liveId()) continue
      const url = p.url
      let res: DaemonCheck
      try {
        res = await checker(url, credentialOf(id), TIMEOUT, signal)
      } catch {
        res = { status: 'offline', working: 0, waiting: 0 }
      }
      // A later round, a closed switcher or a changed address: drop it.
      if (r !== round || !active || profileById(id)?.url !== url) return
      if (!activeHosts.has(id) && id !== liveId()) probes[id] = res
    }
  }
  try {
    await Promise.all(Array.from({ length: Math.min(CONCURRENCY, queue.length) }, work))
  } finally {
    if (r === round) running = Math.max(0, running - 1)
  }
}

function onVisible() {
  if (!hidden()) void runRound()
}

/** startProbing begins the rounds (the switcher opened). */
export function startProbing(): void {
  if (active) return
  active = true
  round++
  abort = new AbortController()
  for (const id of Object.keys(probes)) if (!profileById(id)) delete probes[id]
  void runRound()
  timer = setInterval(() => void runRound(), EVERY)
  if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisible)
}

/** stopProbing ends them (the switcher closed): probes in flight are closed. */
export function stopProbing(): void {
  if (!active) return
  active = false
  round++
  running = 0
  clearInterval(timer)
  abort?.abort()
  abort = null
  if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisible)
}

/** probeNow checks one daemon at once (after editing it). */
export function probeNow(id: string): void {
  if (active) void runRound(id)
}

/** For tests. */
export function _probing(): { active: boolean; round: number } {
  return { active, round }
}

registerTestReset(() => {
  stopProbing()
  setChecker(null)
  round = 0
  for (const key of Object.keys(probes)) delete probes[key]
}, 'teardown')
