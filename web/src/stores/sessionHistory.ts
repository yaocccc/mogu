import { markRaw, reactive, shallowReactive, shallowRef, toRaw, watch } from 'vue'
import { Codes, Methods, type Item, type Snapshot } from '@/protocol/types'
import { errorCode } from '@/protocol/errors'
import { call, connection } from './connection'
import { activeTab, type Tab } from './sessions'
import { t } from '@/lib/i18n'

/** One outstanding read for the visible window. A tab switch (even away and
 * back), disconnect, resubscribe or intervening patch invalidates the read. */
export const historyRead = shallowRef<{ tab: string; index?: number } | null>(null)

// Reading back can use a larger page without enlarging the live subscription.
const olderPageBytes = 256 * 1024
const quietMs = 350
const maxAttempts = 4
// Only the mounted transcript supplies candidates, in distance-to-center order.
interface Candidate { index?: number; key: string }
let nearby: Candidate[] = []
let retry: Candidate | undefined
const attempts = new Map<string, number>()
const failures = reactive(new Set<string>())
let timer: ReturnType<typeof setTimeout> | undefined

function keyFor(tab: Tab, index?: number): string {
  const snap = tab.snapshot
  const base = snap?.itemBase ?? 0
  if (index === undefined) return base > 0 ? 'page:' + base : ''
  const stub = snap?.items[index - base]
  return stub?.deferredBytes ? JSON.stringify([index, stub.id || snap?.revision]) : ''
}
export function historyFailed(tab: Tab, index?: number) {
  return tab === activeTab.value && failures.has(keyFor(tab, index))
}
function ready(tab?: Tab | null): tab is Tab {
  return !!tab && tab === activeTab.value && !!tab.session && !!tab.snapshot && tab.phase === 'ready' && connection.state === 'open'
}
function candidate(tab: Tab) {
  return [retry, ...nearby].find(c => c && c.key === keyFor(tab, c.index) && !failures.has(c.key))
}
function schedule() {
  const tab = activeTab.value
  if (!ready(tab) || timer !== undefined || historyRead.value || !candidate(tab)) return
  timer = setTimeout(() => {
    timer = undefined
    const c = candidate(tab)
    if (ready(tab) && c && !historyRead.value) void run(tab, c)
  }, quietMs)
}

export function historyViewport(tab: Tab, indices: number[], top: boolean) {
  if (!ready(tab)) return
  nearby = indices.map(index => ({ index, key: keyFor(tab, index) })).filter(c => c.key)
  const page = keyFor(tab)
  if (top && page) nearby.push({ key: page })
  schedule()
}
function stopTimer() { clearTimeout(timer); timer = undefined }
watch([activeTab, () => activeTab.value?.phase, () => activeTab.value?.session, () => connection.generation, () => connection.state], () => {
  stopTimer()
  nearby = []; retry = undefined
  attempts.clear(); failures.clear()
}, { flush: 'sync' })
// Streamed revisions postpone reads until quiet. A stub without an id cannot
// safely be identified across revisions (including an explicit retry).
watch(() => activeTab.value?.snapshot, () => { stopTimer(); schedule() }, { flush: 'sync' })

async function readWindow(tab: Tab, c: Candidate, read: (snap: Snapshot, current: () => boolean) => Promise<Snapshot | null>): Promise<boolean> {
  if (!ready(tab) || historyRead.value || !tab.snapshot) return false
  const snap = tab.snapshot
  const op = { tab: tab.id, index: c.index }
  historyRead.value = op
  let valid = true
  const current = () => valid && historyRead.value === op
  const stop = watch([activeTab, () => tab.snapshot, () => tab.phase, () => tab.session, () => connection.state, () => connection.generation], () => {
    valid = false
  }, { flush: 'sync' })
  try {
    const result = await read(snap, current)
    if (!result || !current()) return false
    // Layout may have changed completely. Wait for a fresh measurement.
    nearby = []; retry = undefined
    attempts.delete(c.key)
    tab.snapshot = markRaw(result)
    return true
  } catch (err) {
    if (current() && errorCode(err) !== Codes.Conflict) failures.add(c.key)
    return false
  } finally {
    stop()
    historyRead.value = null
    if ((attempts.get(c.key) ?? 0) >= maxAttempts && keyFor(tab, c.index) === c.key) failures.add(c.key)
    schedule()
  }
}

function invalidReply(): Error {
  return new Error(t('History changed or the reply was incomplete. Try again.', '历史已更新或响应不完整，请重试。'))
}

function run(tab: Tab, c: Candidate) {
  attempts.set(c.key, (attempts.get(c.key) ?? 0) + 1)
  return c.index !== undefined ? startItem(tab, c, c.index) : readWindow(tab, c, async (snap) => {
    const before = snap.itemBase ?? 0
    if (before <= 0) return null
    const page = await call(Methods.SessionHistory, { session: tab.session, before, revision: snap.revision, maxBytes: olderPageBytes })
    if (page.revision !== snap.revision || !Number.isSafeInteger(page.itemBase) || page.itemBase < 0 || !Array.isArray(page.items) || !page.items.length || page.itemBase + page.items.length !== before) throw invalidReply()
    return { ...snap, itemBase: page.itemBase, items: page.items.concat(snap.items) }
  })
}

function manual(tab: Tab, index?: number): Promise<boolean> {
  const key = keyFor(tab, index)
  if (!ready(tab) || !key || historyRead.value) return Promise.resolve(false)
  stopTimer()
  failures.delete(key); attempts.delete(key)
  retry = { key, index }
  return run(tab, retry)
}
export function loadOlder(tab: Tab) { return manual(tab) }
export function loadDeferred(tab: Tab, index: number) { return manual(tab, index) }

function startItem(tab: Tab, c: Candidate, index: number): Promise<boolean> {
  return readWindow(tab, c, async (snap, current) => {
    const local = index - (snap.itemBase ?? 0)
    const stub = snap.items[local]
    const size = stub?.deferredBytes
    if (!size || size < 0 || !Number.isSafeInteger(size)) return null
    const item = await readItem(tab.session, snap.revision, index, stub, current, size)
    if (!item) return null
    const items = snap.items.slice()
    items[local] = item
    return { ...snap, items }
  })
}

// Deferred items advertise their size. For explicit tool reads the daemon
// instead signals the end on the last chunk, without sizing the original first.
async function readItem(session: string, revision: number, index: number, stub: Item, current: () => boolean, size?: number): Promise<Item | null> {
  const decoder = new TextDecoder('utf-8', { fatal: true })
  const parts: string[] = []
  let offset = 0
  for (;;) {
    const c = await call(Methods.SessionItemChunk, { session, index, revision, offset })
    if (!current()) return null
    if (c.revision !== revision || !Number.isSafeInteger(c.next) || c.next <= offset || typeof c.done !== 'boolean' || typeof c.data !== 'string') throw invalidReply()
    if (size !== undefined && (c.next > size || c.done !== (c.next === size))) throw invalidReply()
    const binary = atob(c.data)
    if (binary.length !== c.next - offset) throw invalidReply()
    const bytes = Uint8Array.from(binary, (ch) => ch.charCodeAt(0))
    parts.push(decoder.decode(bytes, { stream: !c.done }))
    if (c.done) break
    offset = c.next
  }
  const item = JSON.parse(parts.join('')) as Item
  // A daemon may omit an exceptionally long id/role from the placeholder.
  if (!item || typeof item.id !== 'string' || typeof item.role !== 'string' || (stub.id && item.id !== stub.id) || (stub.role && item.role !== stub.role) || item.deferredBytes || item.toolSummary) throw invalidReply()
  if (stub.toolSummary && (item.running || (stub.toolId && item.toolId !== stub.toolId))) throw invalidReply()
  return item
}

// The snapshot is immutable. An untouched prefix survives patches and page
// prepends by identity; replacements and resubscriptions get fresh keys even
// when a tool ID is reused. Keep full payloads out of the reactive snapshot.
const details = shallowReactive(new WeakMap<Item, Item>())
type ToolRead = 'loaded' | 'conflict' | 'failed'
const reads = new WeakMap<Item, Promise<ToolRead>>()

export function toolContent(item: Item): Item {
  return item.toolSummary ? details.get(toRaw(item)) ?? item : item
}

export function currentTool(tab: Tab | null | undefined, item: Item): Item {
  const live = item.id && tab?.snapshot?.items.find(i => i.id === item.id)
  return toolContent(live || item)
}

/** Only invoked by an explicitly opened card or inspector, never the viewport. */
export function loadToolDetails(tab: Tab | null | undefined, item: Item): Promise<ToolRead> {
  const stub = toRaw(item)
  if (!stub.toolSummary || details.has(stub)) return Promise.resolve('loaded')
  if (!ready(tab) || !tab.snapshot) return Promise.resolve('failed')
  const pending = reads.get(stub)
  if (pending) return pending
  const { items, revision, itemBase = 0 } = tab.snapshot
  const local = items.indexOf(stub)
  if (local < 0) return Promise.resolve('failed')
  const index = local + itemBase
  const session = tab.session
  const generation = connection.generation
  const sameItem = () => ready(tab) && tab.session === session && connection.generation === generation &&
    tab.snapshot?.items[index - (tab.snapshot.itemBase ?? 0)] === stub
  const current = () => sameItem() && tab.snapshot?.revision === revision
  const loading = readItem(session, revision, index, stub, current).then((full): ToolRead => {
    if (!full || !current()) return sameItem() ? 'conflict' : 'failed'
    details.set(stub, full)
    return 'loaded'
  }).catch((err): ToolRead => sameItem() && errorCode(err) === Codes.Conflict ? 'conflict' : 'failed')
    .finally(() => reads.delete(stub))
  reads.set(stub, loading)
  return loading
}
