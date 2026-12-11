import type { Item } from '@/protocol/types'

/**
 * Display blocks of a transcript, as the terminal client lays it out:
 *
 * - a user message is one block;
 * - consecutive assistant, thinking and tool items form one assistant turn;
 *   inside it, each run of consecutive tool items forms one tool group
 *   ("3 calls · 2 read · 1 bash");
 * - system items (compaction and branch summaries) and any other role are
 *   blocks of their own.
 *
 * With thinking hidden (LayoutOptions.thinking false) a turn has no thinking
 * parts, and tool runs that only thinking separated (an assistant item with
 * thinking but no text and no error) join one tool group. Visible text, an
 * error or anything outside the turn still splits them. This only changes
 * the display; the items are untouched.
 *
 * buildBlocks reuses the previous Block objects (and their part objects)
 * when the items they cover are the same objects as before, so components
 * keep their props and only blocks whose items changed re-render.
 */

export interface TextPart {
  kind: 'text'
  key: string
  item: Item
}
export interface ThinkingPart {
  kind: 'thinking'
  key: string
  item: Item
  text: string
}
export interface ToolsPart {
  kind: 'tools'
  key: string
  items: Item[]
}
export type Part = TextPart | ThinkingPart | ToolsPart

export interface LayoutOptions {
  /** Show thinking (default). When false, thinking is dropped and tools separated only by it are merged. */
  thinking?: boolean
  /** Absolute index of the first item in a windowed transcript. */
  itemBase?: number
}

export interface UserBlock {
  kind: 'user'
  key: string
  item: Item
  /** Index of the item in the transcript items. */
  index: number
}
export interface TurnBlock {
  kind: 'turn'
  key: string
  parts: Part[]
  items: Item[]
  /** Index of the first item in the transcript items. */
  index: number
}
export interface SystemBlock {
  kind: 'system'
  key: string
  item: Item
  index: number
}
export interface OtherBlock {
  kind: 'other'
  key: string
  item: Item
  index: number
}
export interface DeferredBlock {
  kind: 'deferred'
  key: string
  item: Item
  index: number
}
export type Block = UserBlock | TurnBlock | SystemBlock | OtherBlock | DeferredBlock

export function isToolItem(item: Item): boolean {
  return item.role === 'tool' || item.role === 'toolResult'
}

function isTurnItem(item: Item): boolean {
  return item.role === 'assistant' || item.role === 'thinking' || isToolItem(item)
}

/**
 * groupTools returns the tool group of a run of consecutive tool items: one
 * group per run, as the terminal client does. MessageIndex cannot split it:
 * once a call has its result, the item carries the ordinal of the result
 * record, so the calls of one message end up with different indexes.
 */
export function groupTools(items: Item[]): Item[][] {
  return items.length ? [items] : []
}

/** hasVisibleText: the item shows text or an error of its own (thinking aside). */
function hasVisibleText(it: Item): boolean {
  return it.role !== 'thinking' && !!(it.text?.trim() || it.error)
}

export function partsOf(items: Item[], opts: LayoutOptions = {}): Part[] {
  const showThinking = opts.thinking !== false
  const parts: Part[] = []
  let i = 0
  while (i < items.length) {
    const it = items[i]
    if (isToolItem(it)) {
      let end = i
      while (end < items.length && isToolItem(items[end])) end++
      const run = items.slice(i, end)
      // Hidden thinking: join this run to the previous tool group when
      // nothing visible came between them (the key, from the group's first
      // call, stays the same while later calls join it).
      const last = parts[parts.length - 1]
      if (!showThinking && last?.kind === 'tools') last.items = [...last.items, ...run]
      else for (const g of groupTools(run)) parts.push({ kind: 'tools', key: 'tools:' + g[0].id, items: g })
      i = end
      continue
    }
    i++
    const thinking = it.role === 'thinking' ? (it.text ?? it.thinking ?? '') : (it.thinking ?? '')
    if (showThinking && thinking.trim()) parts.push({ kind: 'thinking', key: 'thinking:' + it.id, item: it, text: thinking })
    if (hasVisibleText(it)) parts.push({ kind: 'text', key: 'text:' + it.id, item: it })
  }
  return parts
}

function sameItems(a: Item[], b: Item[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false
  return true
}

function samePart(a: Part, b: Part): boolean {
  if (a.kind !== b.kind || a.key !== b.key) return false
  if (a.kind === 'tools') return sameItems(a.items, (b as ToolsPart).items)
  if (a.kind === 'thinking') return a.item === (b as ThinkingPart).item && a.text === (b as ThinkingPart).text
  return a.item === (b as TextPart).item
}

export type BlockCache = Map<string, Block> & { thinking?: boolean }

/**
 * buildBlocks lays out items. Pass the cache returned by the previous call
 * (it is replaced, not mutated) to reuse unchanged blocks; a cache made with
 * other options is ignored.
 */
export function buildBlocks(items: readonly Item[], prev?: BlockCache, opts: LayoutOptions = {}): { blocks: Block[]; cache: BlockCache } {
  const showThinking = opts.thinking !== false
  if (prev && (prev.thinking ?? true) !== showThinking) prev = undefined
  const blocks: Block[] = []
  const cache: BlockCache = new Map()
  cache.thinking = showThinking
  const keep = <B extends Block>(b: B, same: (old: B) => boolean): B => {
    const old = prev?.get(b.key) as B | undefined
    const out = old && old.kind === b.kind && same(old) ? old : b
    cache.set(out.key, out)
    blocks.push(out)
    return out
  }
  let i = 0
  while (i < items.length) {
    const it = items[i]
    const base = opts.itemBase ?? 0
    if (it.deferredBytes) {
      const index = base + i++
      keep<DeferredBlock>({ kind: 'deferred', key: 'deferred:' + index, item: it, index }, (o) => o.item === it)
      continue
    }
    if (isTurnItem(it)) {
      const start = i
      while (i < items.length && !items[i].deferredBytes && isTurnItem(items[i])) i++
      const run = items.slice(start, i)
      const fresh: TurnBlock = { kind: 'turn', key: 'turn:' + it.id, items: run, parts: [], index: base + start }
      const old = prev?.get(fresh.key)
      if (old && old.kind === 'turn' && old.index === fresh.index && sameItems(old.items, run)) {
        keep(old, () => true)
        continue
      }
      const parts = partsOf(run, opts)
      // Reuse unchanged parts so their components keep their props.
      if (old && old.kind === 'turn') {
        const byKey = new Map(old.parts.map((p) => [p.key, p]))
        for (let k = 0; k < parts.length; k++) {
          const was = byKey.get(parts[k].key)
          if (was && samePart(was, parts[k])) parts[k] = was
        }
      }
      fresh.parts = parts
      keep(fresh, () => false)
      continue
    }
    i++
    const index = base + i - 1
    if (it.role === 'user') keep({ kind: 'user', key: 'user:' + it.id, item: it, index }, (o) => o.item === it && o.index === index)
    else if (it.role === 'system' || it.role === 'compaction' || it.role === 'branch_summary')
      keep({ kind: 'system', key: 'system:' + it.id, item: it, index }, (o) => o.item === it && o.index === index)
    else keep({ kind: 'other', key: 'other:' + it.id, item: it, index }, (o) => o.item === it && o.index === index)
  }
  return { blocks, cache }
}

/** Tool counts of a group, in first-seen order: [["read", 2], ["bash", 1]]. */
export function toolCounts(items: Item[]): [string, number][] {
  const counts = new Map<string, number>()
  for (const it of items) {
    const name = it.toolName || 'tool'
    counts.set(name, (counts.get(name) ?? 0) + 1)
  }
  return [...counts]
}

/** Summary state of a tool group. */
export function groupState(items: Item[]): { running: boolean; failed: number; interrupted: number; tokens: number } {
  let running = false
  let failed = 0
  let interrupted = 0
  let tokens = 0
  for (const it of items) {
    if (it.error) failed++
    else if (it.running) running = true
    else if (!it.hasResult) interrupted++
    tokens += it.estimatedTokens ?? 0
  }
  return { running, failed, interrupted, tokens }
}
