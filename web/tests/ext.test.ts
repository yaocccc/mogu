import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent } from 'vue'
import {
  COLUMN_CLASS,
  GUTTER_VAR,
  commands,
  messageActions,
  parseCommand,
  regionComponents,
  registerCommand,
  registerMessageAction,
  registerRegion,
  registerSettingsSection,
  registerToolCard,
  resolveToolCard,
  runCommand,
  settingsSections,
  type Unregister,
} from '@/ext'
import type { Item } from '@/protocol/types'

const A = defineComponent({ name: 'A', render: () => null })
const B = defineComponent({ name: 'B', render: () => null })
const C = defineComponent({ name: 'C', render: () => null })
let undo: Unregister[] = []
afterEach(() => {
  undo.forEach((u) => u())
  undo = []
})
const tool = (name: string, details?: unknown): Item => ({ id: 't', role: 'tool', toolName: name, details })

describe('extension registries', () => {
  it('resolves tool cards by matcher, name, then fallback', () => {
    undo.push(registerToolCard('*', { card: A }))
    undo.push(registerToolCard('example', { card: B }))
    undo.push(registerToolCard('example', { card: C, match: (i) => (i.details as { kind?: string })?.kind === 'example-ui' }))
    expect(resolveToolCard(tool('bash'))?.card).toBe(A)
    expect(resolveToolCard(tool('example'))?.card).toBe(B)
    expect(resolveToolCard(tool('example', { kind: 'example-ui' }))?.card).toBe(C)
    undo.pop()!()
    expect(resolveToolCard(tool('example', { kind: 'example-ui' }))?.card).toBe(B)
  })

  it('orders message actions and applies when()', () => {
    undo.push(registerMessageAction('user', { id: 'b', label: () => 'B', order: 2, run: () => {} }))
    undo.push(registerMessageAction('*', { id: 'a', label: () => 'A', order: 1, run: () => {} }))
    undo.push(registerMessageAction('user', { id: 'x', label: () => 'X', when: () => false, run: () => {} }))
    const ctx = { item: { id: '1', role: 'user' }, index: 0, tab: null, session: 's', readonly: false }
    expect(messageActions(ctx).map((a) => a.id)).toEqual(['a', 'b'])
    expect(messageActions({ ...ctx, item: { id: '2', role: 'assistant' } }).map((a) => a.id)).toEqual(['a'])
  })

  it('lists region components in order and honours when()', () => {
    let show = false
    undo.push(registerRegion('overlay', B, { order: 2 }))
    undo.push(registerRegion('overlay', A, { order: 1 }))
    undo.push(registerRegion('overlay', C, { when: () => show }))
    expect(regionComponents('overlay')).toEqual([A, B])
    show = true
    expect(regionComponents('overlay')).toEqual([C, A, B])
  })

  it('lists everything registered for transcript.after, in order', () => {
    undo.push(registerRegion('transcript.after', B, { order: 5 }))
    undo.push(registerRegion('transcript.after', A))
    expect(regionComponents('transcript.after')).toEqual([A, B])
    // The shared column and the gutter variable are part of the contract.
    expect(COLUMN_CLASS).toContain('var(--mg-column')
    expect(GUTTER_VAR).toMatch(/^--/)
  })

  it('parses and runs client commands; other slash text is not one', () => {
    const ran: string[] = []
    undo.push(registerCommand({ name: 'new', description: () => 'new', run: (c) => void ran.push('new:' + c.args) }))
    undo.push(registerCommand({ name: 'new', description: () => 'later', run: () => void ran.push('later') }))
    expect(commands().map((c) => c.description())).toEqual(['later'])
    expect(parseCommand('/mogu-slow')).toBeNull()
    expect(parseCommand('hello')).toBeNull()
    expect(runCommand('/new  a b ', null)).toBe(true)
    expect(ran).toEqual(['later'])
    expect(runCommand('/compact', null)).toBe(false)
  })

  it('keeps one settings section per id', () => {
    undo.push(registerSettingsSection({ id: 's', title: () => 'one', component: A, order: 1 }))
    undo.push(registerSettingsSection({ id: 's', title: () => 'two', component: B, order: 1 }))
    undo.push(registerSettingsSection({ id: 'r', title: () => 'r', component: C, order: 0 }))
    expect(settingsSections().map((s) => s.title())).toEqual(['r', 'two'])
  })
})
