import type { Dialog } from '@/protocol/types'

/**
 * Which extension dialogs a session still waits for. Pure helpers shared by
 * the dialog host and the "waiting for an answer" hint (and their tests).
 */

/** dialogKey identifies a dialog across sessions. */
export function dialogKey(session: string, id: string): string {
  return session + '\u0000' + id
}

/** deadline is when a dialog expires on the daemon's clock (Unix ms), or 0. */
export function deadline(d: Pick<Dialog, 'created' | 'timeoutMs'>): number {
  return d.timeoutMs && d.timeoutMs > 0 && d.created ? d.created + d.timeoutMs : 0
}

/** expired: the daemon would refuse an answer now (daemonNow on its clock). */
export function expired(d: Pick<Dialog, 'created' | 'timeoutMs'>, daemonNow: number): boolean {
  const dl = deadline(d)
  return dl > 0 && daemonNow >= dl
}

/**
 * secondsLeft is the whole seconds before a dialog expires (rounded up), or
 * null. It never shows more than the limit: the clock offset measured at
 * connect may lag by the round trip.
 */
export function secondsLeft(d: Pick<Dialog, 'created' | 'timeoutMs'>, daemonNow: number): number | null {
  const dl = deadline(d)
  if (!dl) return null
  return Math.min(Math.ceil((d.timeoutMs ?? 0) / 1000), Math.max(0, Math.ceil((dl - daemonNow) / 1000)))
}

/** fractionLeft is the share of the time limit still left (1 → 0), or null. */
export function fractionLeft(d: Pick<Dialog, 'created' | 'timeoutMs'>, daemonNow: number): number | null {
  const dl = deadline(d)
  if (!dl || !d.timeoutMs) return null
  return Math.min(1, Math.max(0, (dl - daemonNow) / d.timeoutMs))
}

/**
 * pendingDialogs lists the dialogs to show, oldest first: those not answered
 * by this client and not expired. Dialogs with the same creation time keep
 * the daemon's order.
 */
export function pendingDialogs(session: string, dialogs: readonly Dialog[] | undefined | null, answered: ReadonlySet<string>, daemonNow: number): Dialog[] {
  if (!session || !dialogs?.length) return []
  return dialogs
    .map((d, i) => ({ d, i }))
    .sort((a, b) => (a.d.created || 0) - (b.d.created || 0) || a.i - b.i)
    .map((x) => x.d)
    .filter((d) => !answered.has(dialogKey(session, d.id)) && !expired(d, daemonNow))
}

/**
 * forgetAnswered drops the answers of a session whose dialogs the daemon no
 * longer lists, so the set never grows and a re-sent id shows again.
 */
export function forgetAnswered(answered: ReadonlySet<string>, session: string, dialogs: readonly Dialog[] | undefined | null): Set<string> | null {
  const prefix = session + '\u0000'
  const listed = new Set((dialogs ?? []).map((d) => d.id))
  let next: Set<string> | null = null
  for (const key of answered) {
    if (key.startsWith(prefix) && !listed.has(key.slice(prefix.length))) {
      next ??= new Set(answered)
      next.delete(key)
    }
  }
  return next
}
