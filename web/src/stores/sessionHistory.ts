import { markRaw, reactive, shallowReactive, shallowRef, toRaw, watch } from 'vue'
import { Codes, Methods, type Item, type Snapshot } from '@/protocol/types'
import { errorCode } from '@/protocol/errors'
import { call, connection } from './connection'
import { activeTab, type Tab } from './sessions'
import { t } from '@/lib/i18n'
import { deferredCard } from '@/lib/toolStatus'
import { parseJSON } from '@/lib/values'

/** One outstanding read for the visible window. A tab switch (even away and
 * back), disconnect, resubscribe or intervening patch invalidates the read. */
export const historyRead = shallowRef<{ tab: string; index?: number } | null>(null)

// Reading back can use a larger page without enlarging the live subscription.
const olderPageBytes = 256 * 1024
const quietMs = 350
const pageWaitMs = 700
const maxAttempts = 4
// Only the mounted transcript supplies candidates, in distance-to-center order.
interface Candidate { index?: number; key: string }
let nearby: Candidate[] = []
let retry: Candidate | undefined
let attempts = new Map<string, number>()
const failures = reactive(new Set<string>())
let quietTimer: ReturnType<typeof setTimeout> | undefined
let pageTimer: ReturnType<typeof setTimeout> | undefined
let pageProbes = 0
let epoch = 0

function keyFor(tab: Tab, index?: number): string {
  const snap = tab.snapshot
  const base = snap?.itemBase ?? 0
  if (index === undefined) return base > 0 ? 'page:' + base : ''
  const stub = snap?.items[index - base]
  return stub?.deferredBytes && !deferredCard(stub) ? JSON.stringify([index, stub.id || snap?.revision]) : ''
}
export function historyFailed(tab: Tab, index?: number) {
  return tab === activeTab.value && failures.has(keyFor(tab, index))
}
function ready(tab?: Tab | null): tab is Tab {
  return !!tab && tab === activeTab.value && !!tab.session && !!tab.snapshot && tab.phase === 'ready' && connection.state === 'open'
}
function candidate(tab: Tab, pageOnly = false) {
  return [retry, ...nearby].find(c => c && (!pageOnly || c.index === undefined) &&
    c.key === keyFor(tab, c.index) && !failures.has(c.key))
}
function schedule() {
  const tab = activeTab.value
  if (!ready(tab) || historyRead.value) return
  function start(pageOnly: boolean) {
    if (!ready(tab) || historyRead.value) return
    const c = candidate(tab, pageOnly)
    if (c) void run(tab, c, pageOnly)
  }
  if (quietTimer === undefined && candidate(tab)) {
    quietTimer = setTimeout(() => { quietTimer = undefined; start(false) }, quietMs)
  }
  // A single page can fit between patches. Don't let a stream keep moving
  // its deadline, but still require quiet before starting multi-chunk reads.
  // After repeated stream probes, wait for quiet without requiring a manual retry.
  if (pageProbes >= maxAttempts || !candidate(tab, true)) {
    clearTimeout(pageTimer); pageTimer = undefined
  } else if (pageTimer === undefined) {
    pageTimer = setTimeout(() => { pageTimer = undefined; start(true) }, pageWaitMs)
  }
}

export function historyViewport(tab: Tab, indices: number[], top: boolean) {
  if (!ready(tab)) return
  nearby = indices.map(index => ({ index, key: keyFor(tab, index) })).filter(c => c.key)
  const page = keyFor(tab)
  if (top && page) nearby.push({ key: page })
  schedule()
}
function stopTimers() {
  clearTimeout(quietTimer); quietTimer = undefined
  clearTimeout(pageTimer); pageTimer = undefined
}
watch([activeTab, () => activeTab.value?.phase, () => activeTab.value?.session, () => connection.generation, () => connection.state], () => {
  epoch++
  stopTimers()
  historyRead.value = null
  nearby = []; retry = undefined
  pageProbes = 0
  attempts = new Map(); failures.clear()
}, { flush: 'sync' })
// A stub without an id cannot safely be identified across revisions.
watch(() => activeTab.value?.snapshot, () => {
  epoch++
  clearTimeout(quietTimer); quietTimer = undefined
  schedule()
}, { flush: 'sync' })

async function run(tab: Tab, c: Candidate, probe = false): Promise<boolean> {
  if (!ready(tab) || historyRead.value || !tab.snapshot) return false
  stopTimers()
  // A patch can overtake even a quiet read. Only stream probes have a
  // separate allowance, and a late conflict belongs to the old subscription.
  const budget = attempts
  const countAttempt = () => budget.set(c.key, (budget.get(c.key) ?? 0) + 1)
  if (probe) pageProbes++
  else countAttempt()
  const snap = tab.snapshot
  const op = { tab: tab.id, index: c.index }
  historyRead.value = op
  const started = epoch
  const current = () => epoch === started && historyRead.value === op
  try {
    const result = await readWindow(tab.session, snap, c.index, current)
    if (!result || !current()) return false
    // Layout may have changed completely. Wait for a fresh measurement.
    nearby = []; retry = undefined
    attempts.delete(c.key)
    if (c.index === undefined) pageProbes = 0
    tab.snapshot = markRaw(result)

    return true
  } catch (err) {
    if (errorCode(err) === Codes.Conflict) {
      if (probe) countAttempt()
    } else if (current()) failures.add(c.key)
    return false
  } finally {
    if (historyRead.value === op) historyRead.value = null
    if (attempts === budget && (attempts.get(c.key) ?? 0) >= maxAttempts && keyFor(tab, c.index) === c.key) failures.add(c.key)
    if (tab === activeTab.value) schedule()
  }
}

function invalidReply(): Error {
  return new Error(t('History changed or the reply was incomplete. Try again.', '历史已更新或响应不完整，请重试。'))
}

async function readWindow(session: string, snap: Snapshot, index: number | undefined, current: () => boolean): Promise<Snapshot | null> {
  const before = snap.itemBase ?? 0
  if (index === undefined) {
    if (before <= 0) return null
    const page = await call(Methods.SessionHistory, { session, before, revision: snap.revision, maxBytes: olderPageBytes })
    if (page.revision !== snap.revision || !Number.isSafeInteger(page.itemBase) || page.itemBase < 0 || !Array.isArray(page.items) || !page.items.length || page.itemBase + page.items.length !== before) throw invalidReply()
    return { ...snap, itemBase: page.itemBase, items: page.items.concat(snap.items) }
  }
  const local = index - before
  const stub = snap.items[local]
  const size = stub?.deferredBytes
  if (!size || size < 0 || !Number.isSafeInteger(size)) return null
  const item = await readItem(session, snap.revision, index, stub, current, size)
  if (!item) return null
  const items = snap.items.slice()
  items[local] = item
  return { ...snap, items }
}

function manual(tab: Tab, index?: number): Promise<boolean> {
  const key = keyFor(tab, index)
  if (!ready(tab) || !key || historyRead.value) return Promise.resolve(false)
  failures.delete(key); attempts.delete(key)
  if (index === undefined) pageProbes = 0
  retry = { key, index }
  return run(tab, retry)
}
export function loadOlder(tab: Tab) { return manual(tab) }
export function loadDeferred(tab: Tab, index: number) { return manual(tab, index) }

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
    const bytes = new Uint8Array(binary.length)
    for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i)
    parts.push(decoder.decode(bytes, { stream: !c.done }))
    if (c.done) break
    offset = c.next
  }
  const item = parseJSON(parts.join('')) as Item
  // A daemon may omit an exceptionally long id/role from the placeholder.
  if (!item || typeof item.id !== 'string' || typeof item.role !== 'string' || (stub.id && item.id !== stub.id) || (stub.role && item.role !== stub.role) || item.deferredBytes || item.toolSummary) throw invalidReply()
  if (stub.toolSummary && (item.running || item.source !== stub.source || (stub.toolId && item.toolId !== stub.toolId))) throw invalidReply()
  if (deferredCard(stub) && (!item.running || item.source !== stub.source ||
      !!item.error !== !!stub.error || !!item.hasResult !== !!stub.hasResult || (stub.toolId && item.toolId !== stub.toolId) ||
      (stub.toolName && item.toolName !== stub.toolName) || item.display?.plugin !== stub.display?.plugin)) throw invalidReply()
  return item
}

// The snapshot is immutable. An untouched prefix survives patches and page
// prepends by identity; replacements and resubscriptions get fresh keys even
// when a tool ID is reused. Keep full payloads out of the reactive snapshot.
const details = shallowReactive(new WeakMap<Item, Item>())
type ToolRead = 'loaded' | 'conflict' | 'failed'
const reads = new WeakMap<Item, Promise<ToolRead>>()

export function toolContent(item: Item): Item {
  return item.toolSummary || deferredCard(item) ? details.get(toRaw(item)) ?? item : item
}

const toolHint = new WeakMap<object, { id: string; abs: number }>()

export function currentTool(tab: Tab | null | undefined, item: Item): Item {
  const snap = tab?.snapshot
  if (!item.id || !snap) return toolContent(item)
  const items = snap.items
  const base = snap.itemBase ?? 0
  const rawTab = toRaw(tab)
  const hint = toolHint.get(rawTab)
  if (hint && hint.id === item.id) {
    const candidate = items[hint.abs - base]
    if (candidate?.id === item.id) return toolContent(candidate)
  }
  for (let i = 0; i < items.length; i++) {
    if (items[i].id === item.id) {
      toolHint.set(rawTab, { id: item.id, abs: base + i })
      return toolContent(items[i])
    }
  }
  return toolContent(item)
}

/** Only invoked by an explicitly opened card or inspector, never the viewport. */
export function loadToolDetails(tab: Tab | null | undefined, item: Item): Promise<ToolRead> {
  const stub = toRaw(item)
  if ((!stub.toolSummary && !deferredCard(stub)) || details.has(stub)) return Promise.resolve('loaded')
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
  const loading = readItem(session, revision, index, stub, current, stub.deferredBytes).then((full): ToolRead => {
    if (!full || !current()) return sameItem() ? 'conflict' : 'failed'
    details.set(stub, full)
    return 'loaded'
  }).catch((err): ToolRead => sameItem() && errorCode(err) === Codes.Conflict ? 'conflict' : 'failed')
    .finally(() => reads.delete(stub))
  reads.set(stub, loading)
  return loading
}
