import { toRaw, type ShallowRef } from 'vue'
import type { SessionMeta, Snapshot } from '@/protocol/types'

export interface TabSnapshotLike {
  snapshot: Snapshot | null
}

export interface TabSnapshotRefs {
  meta: ShallowRef<SessionMeta | null>
  firstUser: ShallowRef<string>
}

export const tabSnapshotRefs = new WeakMap<object, TabSnapshotRefs>()

export function firstUserLine(s: Snapshot | null): string {
  if (!s || s.itemBase) return ''
  return (s.items.find(i => i.role === 'user')?.text || '').slice(0, 80)
}

export function tabMeta(tab?: TabSnapshotLike | null): SessionMeta | null {
  if (!tab) return null
  const refs = tabSnapshotRefs.get(toRaw(tab))
  return refs ? refs.meta.value : (tab.snapshot?.meta ?? null)
}
