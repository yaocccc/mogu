/** Tool names are independent of case and namespace. */
export const toolKind = (name?: string) => (name ?? '').toLowerCase().split('.').pop()!

export function callState(c: { status: string; error: string }, includeStarted = false) {
  const s = c.status.toLowerCase()
  if (s === 'cancelled' || s === 'canceled') return 'cancelled'
  if (c.error || s === 'error' || s === 'failed') return 'error'
  if (s === 'running' || s === 'pending' || (includeStarted && s === 'started')) return 'running'
  return 'done'
}

export function seconds(ms?: number): string {
  if (ms === undefined || ms < 0) return ''
  return ms < 1000 ? Math.round(ms) + 'ms' : (ms / 1000).toFixed(1) + 's'
}
