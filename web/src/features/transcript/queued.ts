/**
 * queuedTexts lists the messages waiting in the session queues in the order the backend will
 * deliver them: steering first, then follow-ups. Both are shown the same way
 * ("queued"); blank entries are skipped.
 */
export function queuedTexts(meta: { steering?: string[] | null; followUp?: string[] | null } | null | undefined): string[] {
  return [...(meta?.steering ?? []), ...(meta?.followUp ?? [])].filter((s) => typeof s === 'string' && s.trim() !== '')
}
