import { deferredCard } from '@/lib/toolStatus'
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
  index: number
  kind: 'text'
  key: string
  item: Item
}
export interface ThinkingPart {
  index: number
  kind: 'thinking'
  key: string
  running: boolean
  text: string
}
export interface ToolsPart {
  index: number
  /** Absolute row positions; hidden thoughts can leave gaps. */
  indexes: number[]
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
  return deferredCard(item) || !item.deferredBytes && (item.role === 'assistant' || item.role === 'thinking' || isToolItem(item))
}

// The wire format may clip a summary's id. Keep the fallback in a
// separate namespace even for a real id that starts with our marker.
export function itemKey(item: Item, index: number) {
  return !item.id ? '@' + index : item.id.startsWith('@') ? '@' + item.id : item.id
}

export function partsOf(items: Item[], opts: LayoutOptions = {}, old: Part[] = []): Part[] {
  const base = opts.itemBase ?? 0
  const parts: Part[] = []
  let group: ToolsPart | undefined
  for (let i = 0; i < items.length; i++) {
    const it = items[i]
    const index = base + i
    const id = itemKey(it, index)
    if (isToolItem(it)) {
      if (!group) {
        group = { kind: 'tools', key: 'tools:' + id, index, items: [], indexes: [] }
        parts.push(group)
      }
      group.items.push(it)
      group.indexes.push(index)
      continue
    }
    const thinking = it.role === 'thinking' ? (it.text ?? it.thinking ?? '') : (it.thinking ?? '')
    const thought = opts.thinking !== false && thinking.trim()
    const visible = it.error || (it.role !== 'thinking' && it.text?.trim())
    if (thought || visible) group = undefined
    if (thought) parts.push({ kind: 'thinking', key: 'thinking:' + id, index, running: !!it.running, text: thinking })
    if (visible) parts.push({ kind: 'text', key: 'text:' + id, index, item: it })
  }
  if (old.length) {
    let byKey: Map<string, Part> | undefined
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i]
      if (old[i] && old[i].key !== part.key) byKey ??= new Map(old.map(p => [p.key, p]))
      const was = byKey ? byKey.get(part.key) : old[i]
      if (was && was.index === part.index && samePart(was, part)) parts[i] = was
    }
  }
  return parts
}

export function sameItems(a: Item[], b: readonly Item[], start = 0, end = b.length): boolean {
  if (a.length !== end - start) return false
  for (let i = 0; i < a.length; i++) if (a[i] !== b[start + i]) return false
  return true
}

function samePart(a: Part, b: Part): boolean {
  if (a.key !== b.key) return false
  if (a.kind === 'tools') return b.kind === 'tools' && sameItems(a.items, b.items) && a.indexes.every((index, i) => b.indexes[i] === index)
  if (a.kind === 'thinking') return b.kind === 'thinking' && a.running === b.running && a.text === b.text
  return b.kind === 'text' && a.item === b.item
}

export interface BlockLayout {
  blocks: Block[]
  thinking: boolean
}

function layoutTurn(items: Item[], index: number, opts: LayoutOptions, old?: TurnBlock): TurnBlock {
  const key = 'turn:' + itemKey(items[0], index)
  const parts = partsOf(items, { ...opts, itemBase: index }, old?.parts)
  return { kind: 'turn', key, items, parts, index }
}

/** Both layouts are ordered by absolute item index. Walk them together so a
 * streamed tail or a prepended page can reuse history without rebuilding a map. */
export function buildBlocks(items: readonly Item[], prev?: BlockLayout, opts: LayoutOptions = {}): BlockLayout {
  const thinking = opts.thinking !== false
  const previous = prev?.blocks ?? []
  const blocks: Block[] = []
  const userOperations = new Set<string>()
  const base = opts.itemBase ?? 0
  let cursor = 0
  for (let i = 0; i < items.length;) {
    const item = items[i]
    const index = base + i
    while (cursor < previous.length && previous[cursor].index < index) cursor++
    const old = previous[cursor]?.index === index ? previous[cursor] : undefined

    if (isTurnItem(item)) {
      const start = i++
      while (i < items.length && isTurnItem(items[i])) i++
      const turn = old?.kind === 'turn' ? old : undefined
      blocks.push(turn && prev?.thinking === thinking && sameItems(turn.items, items, start, i)
        ? turn : layoutTurn(items.slice(start, i), index, opts, turn))
      continue
    }
    i++
    // A replay can have a new item ID. Keep the first visible prompt in
    // place without renumbering the snapshot or matching on its content.
    if (item.role === 'user' && !item.deferredBytes && item.operationId) {
      if (userOperations.has(item.operationId)) continue
      userOperations.add(item.operationId)
    }
    if (old && old.kind !== 'turn' && old.item === item) {
      blocks.push(old)
      continue
    }
    const kind = item.deferredBytes ? 'deferred' : item.role === 'user' ? 'user'
      : ['system', 'compaction', 'branch_summary'].includes(item.role) ? 'system' : 'other'
    const key = kind + ':' + (kind === 'deferred' ? index : itemKey(item, index))
    blocks.push({ kind, key, item, index })
  }
  return { blocks, thinking }
}

/** Summarize the group and count tools in first-seen order. */
export function groupState(items: readonly Item[]) {
  const counts = new Map<string, number>()
  let running = false
  let failed = 0
  let interrupted = 0
  let tokens = 0
  for (const it of items) {
    const name = it.toolName || 'tool'
    counts.set(name, (counts.get(name) ?? 0) + 1)
    if (it.error) failed++
    else if (it.running) running = true
    else if (!it.hasResult) interrupted++
    tokens += it.estimatedTokens ?? 0
  }
  return { counts: [...counts], running, failed, interrupted, tokens }
}
