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
  return deferredCard(item) || !item.deferredBytes && (item.role === 'assistant' || item.role === 'thinking' || isToolItem(item))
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
      // MessageIndex cannot split a run. Each finished call carries the
      // ordinal of its own result, even for calls from the same message.
      // Append in place to avoid copying the prefix across hidden thinking.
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

export function sameItems(a: Item[], b: readonly Item[], start = 0, end = b.length): boolean {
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

export interface BlockLayout {
  blocks: Block[]
  thinking: boolean
}

function layoutTurn(items: Item[], index: number, opts: LayoutOptions, old?: TurnBlock): TurnBlock {
  const key = 'turn:' + items[0].id
  const parts = partsOf(items, opts)
  if (old?.key === key) {
    // Most updates grow the final part. Index by key only if parts shifted.
    let byKey: Map<string, Part> | undefined
    parts.forEach((part, i) => {
      const prior = old.parts[i]
      if (prior && prior.key !== part.key) byKey ??= new Map(old.parts.map(p => [p.key, p]))
      const was = byKey ? byKey.get(part.key) : prior
      if (was && samePart(was, part)) parts[i] = was
    })
  }
  return { kind: 'turn', key, items, parts, index }
}

/** Both layouts are ordered by absolute item index. Walk them together so a
 * streamed tail or a prepended page can reuse history without rebuilding a map. */
export function buildBlocks(items: readonly Item[], prev?: BlockLayout, opts: LayoutOptions = {}): BlockLayout {
  const thinking = opts.thinking !== false
  const previous = prev?.thinking === thinking ? prev.blocks : []
  const blocks: Block[] = []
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
      blocks.push(turn && sameItems(turn.items, items, start, i)
        ? turn : layoutTurn(items.slice(start, i), index, opts, turn))
      continue
    }
    i++
    if (old && old.kind !== 'turn' && old.item === item) {
      blocks.push(old)
      continue
    }
    const kind = item.deferredBytes ? 'deferred' : item.role === 'user' ? 'user'
      : ['system', 'compaction', 'branch_summary'].includes(item.role) ? 'system' : 'other'
    const key = kind + ':' + (kind === 'deferred' ? index : item.id)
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
