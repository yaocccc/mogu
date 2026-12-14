/**
 * queued lists the session's queued messages in delivery order (steering,
 * then follow-ups). They are shown alike, without their kind.
 */
export function queued(meta: { steering?: string[]; followUp?: string[] } | null | undefined): string[] {
  return [...(meta?.steering ?? []), ...(meta?.followUp ?? [])].filter((s) => typeof s === 'string' && s.trim() !== '')
}
