import { describe, expect, it } from 'vitest'
import type { Item } from '@/protocol/types'
import { buildBlocks, groupState, groupTools, toolCounts, type TurnBlock } from './blocks'

const user = (id: string, text = id): Item => ({ id, role: 'user', text })
const reply = (id: string, text = id, mi = 0): Item => ({ id, role: 'assistant', text, messageIndex: mi })
const tool = (id: string, name: string, mi: number, over: Partial<Item> = {}): Item => ({ id, role: 'tool', toolName: name, messageIndex: mi, ...over })

describe('buildBlocks', () => {
  it('lays out users, turns, summaries and unknown roles', () => {
    const items: Item[] = [
      user('u1'),
      { id: 'th', role: 'assistant', thinking: 'hmm', messageIndex: 2 },
      reply('a1', 'hello', 2),
      tool('t1', 'read', 2),
      tool('t2', 'bash', 2),
      tool('t3', 'read', 3),
      reply('a2', 'done', 4),
      { id: 's', role: 'system', text: 'Context compacted — earlier messages retained' },
      { id: 'c', role: 'custom', text: 'note' },
      user('u2'),
    ]
    const { blocks } = buildBlocks(items)
    expect(blocks.map((b) => b.kind)).toEqual(['user', 'turn', 'system', 'other', 'user'])
    const turn = blocks[1] as TurnBlock
    expect(turn.index).toBe(1)
    expect(turn.parts.map((p) => p.kind)).toEqual(['thinking', 'text', 'tools', 'text'])
    // One group per run of consecutive tools, whatever their MessageIndex: a
    // finished call carries the ordinal of its result record.
    const groups = turn.parts.filter((p) => p.kind === 'tools').map((p) => (p.kind === 'tools' ? p.items.map((i) => i.id) : []))
    expect(groups).toEqual([['t1', 't2', 't3']])
    expect((blocks[4] as { index: number }).index).toBe(9)
  })

  it('keeps a run of tools together across message ordinals', () => {
    expect(groupTools([tool('a', 'read', 3), tool('b', 'bash', 4), tool('c', 'read', 0)]).map((g) => g.map((i) => i.id))).toEqual([['a', 'b', 'c']])
    expect(groupTools([])).toEqual([])
  })

  it('shows a thinking-role item and an error reply without text', () => {
    const { blocks } = buildBlocks([{ id: 'x', role: 'thinking', text: 'plan' }, { id: 'e', role: 'assistant', error: true }])
    const turn = blocks[0] as TurnBlock
    expect(turn.parts.map((p) => p.kind)).toEqual(['thinking', 'text'])
  })

  it('reuses unchanged blocks and parts', () => {
    const u = user('u1')
    const a = reply('a1', 'one', 2)
    const t1 = tool('t1', 'read', 2, { running: true })
    const first = buildBlocks([u, a, t1])
    const again = buildBlocks([u, a, t1], first.cache)
    expect(again.blocks[0]).toBe(first.blocks[0])
    expect(again.blocks[1]).toBe(first.blocks[1])
    // The tool finishes: the turn is new, its text part is reused.
    const t1done = { ...t1, running: false, hasResult: true }
    const next = buildBlocks([u, a, t1done], again.cache)
    expect(next.blocks[0]).toBe(first.blocks[0])
    expect(next.blocks[1]).not.toBe(first.blocks[1])
    const [oldText, oldTools] = (first.blocks[1] as TurnBlock).parts
    const [newText, newTools] = (next.blocks[1] as TurnBlock).parts
    expect(newText).toBe(oldText)
    expect(newTools).not.toBe(oldTools)
  })

  it('does not reuse a block that moved', () => {
    const u = user('u1')
    const first = buildBlocks([u])
    const moved = buildBlocks([user('u0'), u], first.cache)
    expect(moved.blocks[1]).not.toBe(first.blocks[0])
    expect((moved.blocks[1] as { index: number }).index).toBe(1)
  })
})

describe('tool groups', () => {
  it('counts tools in first-seen order', () => {
    expect(toolCounts([tool('a', 'read', 1), tool('b', 'bash', 1), tool('c', 'read', 1)])).toEqual([
      ['read', 2],
      ['bash', 1],
    ])
  })

  it('tells running, failed, interrupted and done calls apart', () => {
    const s = groupState([
      tool('a', 'read', 1, { running: true }),
      tool('b', 'bash', 1, { error: true, hasResult: true }),
      tool('c', 'read', 1, { hasResult: true, estimatedTokens: 100 }),
      tool('d', 'read', 1),
    ])
    expect(s).toEqual({ running: true, failed: 1, interrupted: 1, tokens: 100 })
  })
})
