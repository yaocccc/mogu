import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { SessionMeta } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import { registerCommand, type Unregister } from '@/ext'
import { language } from '@/lib/i18n'
import { meta, snapshot } from '../../../tests/helpers'
import QueuedMessages from './QueuedMessages.vue'
import { queuedTexts } from './queued'

function tab(over: Partial<SessionMeta> = {}, session = 'h1'): Tab {
  return {
    id: 't1',
    session,
    file: '',
    cwd: '/p',
    phase: 'ready',
    snapshot: snapshot(session || 'x', 1, [], over),
    draft: '',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
  } as Tab
}

let w: VueWrapper | undefined
let undo: Unregister[] = []
const taken: string[] = []
beforeEach(() => {
  language.value = 'en'
  taken.length = 0
  // Stands in for the composer's command, which owns session.dequeue.
  undo.push(registerCommand({ name: 'dequeue', description: () => '', run: (ctx) => void taken.push(ctx.tab?.id ?? '') }))
})
afterEach(() => {
  w?.unmount()
  w = undefined
  undo.forEach((u) => u())
  undo = []
})

describe('queued messages', () => {
  it('lists steering then follow-ups, without their kind, and skips blanks', () => {
    expect(queuedTexts({ steering: ['a', '  '], followUp: ['b'] })).toEqual(['a', 'b'])
    expect(queuedTexts(null)).toEqual([])
    expect(queuedTexts(meta('h'))).toEqual([])
  })

  it('shows faded bubbles with one "Queued" label and takes them back through /dequeue', async () => {
    w = mount(QueuedMessages, { props: { tab: tab({ steering: ['turn left'], followUp: ['then stop'] }) } })
    const bubbles = w.findAll('[data-testid="queued-message"]')
    expect(bubbles.map((b) => b.text())).toEqual(['turn left', 'then stop'])
    expect(w.get('[data-testid="queued-label"]').text()).toBe('Queued · 2')
    expect(w.text()).not.toMatch(/steer|follow-up|引导/i)
    expect(w.html()).not.toContain('border-dashed')
    await w.get('[data-testid="queued-take-back"]').trigger('click')
    expect(taken).toEqual(['t1'])
  })

  it('has no take-back for a read-only session and nothing when the queue is empty', () => {
    w = mount(QueuedMessages, { props: { tab: tab({ steering: ['x'], readOnly: true }) } })
    expect(w.find('[data-testid="queued-message"]').exists()).toBe(true)
    expect(w.find('[data-testid="queued-take-back"]').exists()).toBe(false)
    w.unmount()
    w = mount(QueuedMessages, { props: { tab: tab({ steering: [], followUp: [] }) } })
    expect(w.find('[data-testid="queued"]').exists()).toBe(false)
  })
})
