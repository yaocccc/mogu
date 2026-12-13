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

interface ItemBlock<K extends string> {
  kind: K
  key: string
  item: Item
  /** Absolute index, including the history outside the loaded window. */
  index: number
}
export type UserBlock = ItemBlock<'user'>
export type SystemBlock = ItemBlock<'system'>
export type OtherBlock = ItemBlock<'other'>
export type DeferredBlock = ItemBlock<'deferred'>

export interface TurnBlock {
  kind: 'turn'
  key: string
  parts: Part[]
  items: Item[]
  /** Index of the first item in the transcript items. */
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
  let group: ToolsPart | undefined
  for (const it of items) {
    if (isToolItem(it)) {
      // Append to our own group. Hidden thinking can split a long sequence of
      // calls into many tiny runs, so repeatedly copying the prefix is costly.
      if (!group) {
        group = { kind: 'tools', key: 'tools:' + it.id, items: [] }
        parts.push(group)
      }
      group.items.push(it)
      continue
    }
    const visible = hasVisibleText(it)
    if (showThinking || visible) group = undefined
    const thinking = it.role === 'thinking' ? (it.text ?? it.thinking ?? '') : (it.thinking ?? '')
    if (showThinking && thinking.trim()) parts.push({ kind: 'thinking', key: 'thinking:' + it.id, item: it, text: thinking })
    if (visible) parts.push({ kind: 'text', key: 'text:' + it.id, item: it })
  }
  return parts
}

function sameItems(a: Item[], b: readonly Item[], start = 0, end = b.length): boolean {
  if (a.length !== end - start) return false
  for (let i = 0; i < a.length; i++) if (a[i] !== b[start + i]) return false
  return true
}

function samePart(a: Part, b: Part): boolean {
  if (a.key !== b.key) return false
  if (a.kind === 'tools') return b.kind === 'tools' && sameItems(a.items, b.items)
  if (a.kind === 'thinking') return b.kind === 'thinking' && a.item === b.item && a.text === b.text
  return b.kind === 'text' && a.item === b.item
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
  const base = opts.itemBase ?? 0
  let i = 0
  while (i < items.length) {
    const item = items[i]
    const index = base + i
    let block: Block
    if (!item.deferredBytes && isTurnItem(item)) {
      const start = i++
      while (i < items.length && !items[i].deferredBytes && isTurnItem(items[i])) i++
      const key = 'turn:' + item.id
      const old = prev?.get(key)
      if (old?.kind === 'turn' && old.index === index && sameItems(old.items, items, start, i)) block = old
      else {
        const run = items.slice(start, i)
        const parts = partsOf(run, opts)
        if (old?.kind === 'turn') {
          const byKey = new Map<string, Part>()
          for (const part of old.parts) byKey.set(part.key, part)
          parts.forEach((part, k) => {
            const was = byKey.get(part.key)
            if (was && samePart(was, part)) parts[k] = was
          })
        }
        block = { kind: 'turn', key, items: run, parts, index }
      }
    } else {
      i++
      const kind = item.deferredBytes ? 'deferred' : item.role === 'user' ? 'user'
        : ['system', 'compaction', 'branch_summary'].includes(item.role) ? 'system' : 'other'
      const key = kind + ':' + (kind === 'deferred' ? index : item.id)
      const old = prev?.get(key)
      block = old?.kind === kind && old.item === item && old.index === index ? old : { kind, key, item, index }
    }
    cache.set(block.key, block)
    blocks.push(block)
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
