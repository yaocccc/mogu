import type { DequeueResult } from '@/protocol/types'

/**
 * mergeDraft puts messages taken back from the queue in front of the current
 * draft, separated by blank lines (internal/tui/receive.go mergeDraft).
 */
export function mergeDraft(q: DequeueResult | null | undefined, old: string): string {
  const parts = [...(q?.steering ?? []), ...(q?.followUp ?? [])].filter((p) => typeof p === 'string' && p !== '')
  if (old) parts.push(old)
  return parts.join('\n\n')
}

/**
 * queued lists the session's queued messages in delivery order (steering,
 * then follow-ups). They are shown alike, without their kind.
 */
export function queued(meta: { steering?: string[]; followUp?: string[] } | null | undefined): string[] {
  return [...(meta?.steering ?? []), ...(meta?.followUp ?? [])].filter((s) => typeof s === 'string' && s.trim() !== '')
}
