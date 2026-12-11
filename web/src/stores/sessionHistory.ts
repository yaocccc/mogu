import { markRaw, shallowRef, watch } from 'vue'
import { Methods, type Item, type Snapshot } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { call, connection } from './connection'
import { activeTab, HISTORY_BYTES, type Tab } from './sessions'
import { t } from '@/lib/i18n'
import { toast } from './ui'

/** One outstanding read for the visible window. A tab switch (even away and
 * back), disconnect, resubscribe or intervening patch invalidates the read. */
export const historyRead = shallowRef<{ tab: string; index?: number } | null>(null)

async function readWindow(tab: Tab, index: number | undefined, read: (snap: Snapshot, current: () => boolean) => Promise<Snapshot | null>): Promise<boolean> {
  const snap = tab.snapshot
  if (!snap || activeTab.value !== tab || tab.phase !== 'ready' || !tab.session || connection.state !== 'open' || historyRead.value) return false
  const op = { tab: tab.id, index }
  historyRead.value = op
  const current = () => historyRead.value === op
  const stop = watch([activeTab, () => tab.snapshot, () => tab.phase, () => tab.session, () => connection.state, () => connection.generation], () => {
    if (current()) historyRead.value = null
  }, { flush: 'sync' })
  try {
    const result = await read(snap, current)
    if (!result || !current()) return false
    tab.snapshot = markRaw(result)
    return true
  } catch (err) {
    if (current()) toast('warning', t('History could not be loaded: ', '无法加载历史：') + errorMessage(err))
    return false
  } finally {
    stop()
    if (current()) historyRead.value = null
  }
}

function invalidReply(): Error {
  return new Error(t('History changed or the reply was incomplete. Try again.', '历史已更新或响应不完整，请重试。'))
}

export function loadOlder(tab: Tab): Promise<boolean> {
  return readWindow(tab, undefined, async (snap) => {
    const before = snap.itemBase ?? 0
    if (before <= 0) return null
    const page = await call(Methods.SessionHistory, { session: tab.session, before, revision: snap.revision, maxBytes: HISTORY_BYTES })
    if (page.revision !== snap.revision || !Number.isSafeInteger(page.itemBase) || page.itemBase < 0 || !Array.isArray(page.items) || !page.items.length || page.itemBase + page.items.length !== before) throw invalidReply()
    return { ...snap, itemBase: page.itemBase, items: page.items.concat(snap.items) }
  })
}

export function loadDeferred(tab: Tab, index: number): Promise<boolean> {
  return readWindow(tab, index, async (snap, current) => {
    const local = index - (snap.itemBase ?? 0)
    const stub = snap.items[local]
    const size = stub?.deferredBytes
    if (!size || size < 0 || !Number.isSafeInteger(size)) return null
    const decoder = new TextDecoder('utf-8', { fatal: true })
    const parts: string[] = []
    let offset = 0
    while (offset < size) {
      const c = await call(Methods.SessionItemChunk, { session: tab.session, index, revision: snap.revision, offset })
      if (!current()) return null
      if (c.revision !== snap.revision || !Number.isSafeInteger(c.next) || c.next <= offset || c.next > size || c.done !== (c.next === size) || typeof c.data !== 'string') throw invalidReply()
      const binary = atob(c.data)
      if (binary.length !== c.next - offset) throw invalidReply()
      const bytes = Uint8Array.from(binary, (ch) => ch.charCodeAt(0))
      parts.push(decoder.decode(bytes, { stream: !c.done }))
      offset = c.next
    }
    const item = JSON.parse(parts.join('')) as Item
    // A daemon may omit an exceptionally long id/role from the placeholder.
    if (!item || typeof item.id !== 'string' || typeof item.role !== 'string' || (stub.id && item.id !== stub.id) || (stub.role && item.role !== stub.role) || item.deferredBytes) throw invalidReply()
    const items = snap.items.slice()
    items[local] = item
    return { ...snap, items }
  })
}
