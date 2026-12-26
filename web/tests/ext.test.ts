// @vitest-environment node
import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent } from 'vue'
import {
  COLUMN_CLASS,
  commands,
  parseCommand,
  registerCommand,
  runCommand,
  type Unregister,
} from '@/ext'
import DisplayCard from '@/features/plugins/DisplayCard.vue'
import FileCard from '@/features/tools/FileCard.vue'
import OutputCard from '@/features/tools/OutputCard.vue'
import { overrideToolCard, resolveToolCard } from '@/features/tools/resolve'
import { messageActions } from '@/features/transcript/actions'
import type { Item } from '@/protocol/types'

const Custom = defineComponent({ name: 'Custom', render: () => null })
let undo: Unregister[] = []
afterEach(() => {
  undo.forEach((u) => u())
  undo = []
})
const tool = (name: string, extra: Partial<Item> = {}): Item => ({ id: 't', role: 'tool', toolName: name, ...extra })

describe('extension points', () => {
  it('resolves built-in tool cards, plugin displays, and test overrides', () => {
    expect(resolveToolCard(tool('bash')).card).toBe(OutputCard)
    expect(resolveToolCard(tool('read')).card).toBe(FileCard)
    expect(resolveToolCard(tool('edit')).card).toBe(FileCard)
    expect(resolveToolCard(tool('read', { display: { plugin: 'demo' } })).card).toBe(DisplayCard)
    undo.push(overrideToolCard('bash', { card: Custom }))
    expect(resolveToolCard(tool('bash')).card).toBe(Custom)
    undo.pop()!()
    expect(resolveToolCard(tool('bash')).card).toBe(OutputCard)
  })

  it('lists applicable message actions in order', () => {
    const base = { index: 0, tab: null, session: 's', readonly: false }
    expect(messageActions({ ...base, item: { id: '1', role: 'user', text: 'hi' } }).map((a) => a.id)).toEqual(['copy'])
    expect(messageActions({ ...base, item: { id: '2', role: 'assistant', text: 'ok' } }).map((a) => a.id)).toEqual(['copy'])
    expect(messageActions({ ...base, item: { id: '3', role: 'tool', text: 'out' } })).toEqual([])
  })

  it('keeps the shared column width contract', () => {
    expect(COLUMN_CLASS).toContain('var(--mg-column')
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
})
