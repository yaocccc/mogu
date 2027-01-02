// @vitest-environment node
import { describe, expect, it } from 'vitest'
import type { Item } from '@/protocol/types'
import { buildBlocks, groupState, partsOf, type TurnBlock } from './blocks'

const user = (id: string, text = id): Item => ({ id, role: 'user', text })
const reply = (id: string, text = id, mi = 0): Item => ({ id, role: 'assistant', text, messageIndex: mi })
const tool = (id: string, name: string, mi: number, over: Partial<Item> = {}): Item => ({ id, role: 'tool', toolName: name, messageIndex: mi, ...over })

const think = (id: string, text = 'hmm ' + id, over: Partial<Item> = {}): Item => ({ id, role: 'assistant', thinking: text, ...over })
const groupsOf = (b: TurnBlock) => b.parts.map((p) => (p.kind === 'tools' ? p.key + '=' + p.items.map((i) => i.id).join(',') : p.kind))

describe('hidden thinking', () => {
  // Several assistant messages of one run: thinking, a call, thinking, more calls.
  const run: Item[] = [
    user('u1'),
    think('a1'),
    tool('t1', 'read', 1),
    think('a2'),
    tool('t2', 'bash', 2),
    tool('t3', 'read', 3),
    { id: 'th', role: 'thinking', text: 'a thinking-role item' },
    tool('t4', 'edit', 4),
  ]

  it('groups calls by message while thinking is shown', () => {
    const turn = buildBlocks(run).blocks[1] as TurnBlock
    expect(groupsOf(turn)).toEqual(['thinking', 'tools:t1=t1', 'thinking', 'tools:t2=t2,t3', 'thinking', 'tools:t4=t4'])
  })

  it('drops thinking and joins the calls it separated into one group', () => {
    const turn = buildBlocks(run, undefined, { thinking: false }).blocks[1] as TurnBlock
    expect(groupsOf(turn)).toEqual(['tools:t1=t1,t2,t3,t4'])
    // The data is untouched.
    expect(turn.items.map((i) => i.id)).toEqual(['a1', 't1', 'a2', 't2', 't3', 'th', 't4'])
  })

  it('splits merged calls at visible text, an error, a user message or a summary', () => {
    const items: Item[] = [
      think('a1'),
      tool('t1', 'read', 1),
      { id: 'a2', role: 'assistant', thinking: 'x', text: 'Visible reply', messageIndex: 2 },
      tool('t2', 'read', 2),
      think('a3'),
      tool('t3', 'bash', 3),
      { id: 'a4', role: 'assistant', error: true, messageIndex: 4 },
      tool('t4', 'read', 4),
      user('u2'),
      think('a5'),
      tool('t5', 'read', 5),
      { id: 's', role: 'compaction', text: 'Context compacted' },
      tool('t6', 'read', 6),
    ]
    const { blocks } = buildBlocks(items, undefined, { thinking: false })
    expect(blocks.map((b) => b.kind)).toEqual(['turn', 'user', 'turn', 'system', 'turn'])
    expect(groupsOf(blocks[0] as TurnBlock)).toEqual(['tools:t1=t1', 'text', 'tools:t2=t2,t3', 'text', 'tools:t4=t4'])
    expect(groupsOf(blocks[2] as TurnBlock)).toEqual(['tools:t5=t5'])
    expect(groupsOf(blocks[4] as TurnBlock)).toEqual(['tools:t6=t6'])
  })

  it('leaves a message with only thinking out', () => {
    const { blocks } = buildBlocks([user('u'), think('a1'), { id: 'th', role: 'thinking', text: 'more' }], undefined, { thinking: false })
    expect((blocks[1] as TurnBlock).parts).toEqual([])
    expect(partsOf([think('x', 'idea', { text: '' })], { thinking: false })).toEqual([])
  })

  it('keeps the merged group key while calls stream in, and reuses blocks only under the same option', () => {
    const items: Item[] = [user('u'), think('a1'), tool('t1', 'read', 1, { hasResult: true })]
    const one = buildBlocks(items, undefined, { thinking: false })
    expect(groupsOf(one.blocks[1] as TurnBlock)).toEqual(['tools:t1=t1'])
    const more = [...items, think('a2'), tool('t2', 'edit', 2, { running: true })]
    const two = buildBlocks(more, one, { thinking: false })
    expect(groupsOf(two.blocks[1] as TurnBlock)).toEqual(['tools:t1=t1,t2'])
    const three = buildBlocks([...more, think('a3'), tool('t3', 'bash', 3)], two, { thinking: false })
    expect(groupsOf(three.blocks[1] as TurnBlock)).toEqual(['tools:t1=t1,t2,t3'])
    // Unchanged items under the same option: the very same block.
    expect(buildBlocks(items, one, { thinking: false }).blocks[1]).toBe(one.blocks[1])
    // Switching the option lays the turn out again (the first group keeps its key).
    const shown = buildBlocks(items, one)
    expect(shown.blocks[1]).not.toBe(one.blocks[1])
    expect(groupsOf(shown.blocks[1] as TurnBlock)).toEqual(['thinking', 'tools:t1=t1'])
  })
})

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
    expect(groupsOf(turn)).toEqual(['thinking', 'text', 'tools:t1=t1,t2,t3', 'text'])
    expect((blocks[4] as { index: number }).index).toBe(9)
  })

  it('keeps a run of tools together across message ordinals', () => {
    const items = [tool('a', 'read', 3), tool('b', 'bash', 4), tool('c', 'read', 0)]
    expect(partsOf(items)).toEqual([{ kind: 'tools', key: 'tools:a', index: 0, indexes: [0, 1, 2], items }])
    expect(partsOf([])).toEqual([])
  })

  it('uses absolute positions for clipped turn and group ids without aliasing real ids', () => {
    const clipped = { id: '', role: 'tool', toolSummary: true }
    const { blocks } = buildBlocks([clipped, user('u'), { ...clipped }, user('v'), { ...clipped, id: '@20' }], undefined, { itemBase: 20 })
    const turns = blocks.filter(b => b.kind === 'turn')
    expect(turns.map(t => t.key)).toEqual(['turn:@20', 'turn:@22', 'turn:@@20'])
    expect(turns.map(t => t.parts[0].key)).toEqual(['tools:@20', 'tools:@22', 'tools:@@20'])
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
    const again = buildBlocks([u, a, t1], first)
    expect(again.blocks[0]).toBe(first.blocks[0])
    expect(again.blocks[1]).toBe(first.blocks[1])
    // The tool finishes: the turn is new, its text part is reused.
    const t1done = { ...t1, running: false, hasResult: true }
    const next = buildBlocks([u, a, t1done], again)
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
    const moved = buildBlocks([user('u0'), u], first)
    expect(moved.blocks[1]).not.toBe(first.blocks[0])
    expect((moved.blocks[1] as { index: number }).index).toBe(1)
  })

  it('aligns cached turns by absolute index across a page boundary and a deferred reply', () => {
    const tail = [tool('t', 'read', 1), user('u'), reply('a', 'done')]
    const first = buildBlocks(tail, undefined, { itemBase: 2 })
    const page = [user('earlier'), reply('b', 'checking'), ...tail]
    const full = buildBlocks(page, first)
    expect(full.blocks).toEqual(buildBlocks(page).blocks)
    expect(full.blocks[2]).toBe(first.blocks[1])
    expect(full.blocks[3]).toBe(first.blocks[2])
    const split = buildBlocks([page[0], { id: 'b', role: 'assistant', deferredBytes: 100 }, ...tail], full)
    expect(split.blocks[1].kind).toBe('deferred')
    expect(split.blocks[4]).toBe(first.blocks[2])
    expect(buildBlocks(page, split)).toEqual(full)
  })
})

describe('tool groups', () => {
  it('counts tools in first-seen order and distinguishes call states', () => {
    const s = groupState([
      tool('a', 'read', 1, { running: true }),
      tool('b', 'bash', 1, { error: true, hasResult: true }),
      tool('c', 'read', 1, { hasResult: true, estimatedTokens: 100 }),
      tool('d', '', 1),
    ])
    expect(s).toEqual({
      counts: [['read', 2], ['bash', 1], ['tool', 1]],
      running: true, failed: 1, interrupted: 1, tokens: 100,
    })
  })
})
