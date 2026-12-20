import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { Tab } from '@/stores/sessions'
import { connection } from '@/stores/connection'
import { language } from '@/lib/i18n'
import { meta, readyTab } from '../../../tests/helpers'
import QueuedMessages from './QueuedMessages.vue'
import { queuedTexts } from './queued'

// Stands in for the store's session.dequeue (tested with the composer).
const taken = vi.hoisted(() => [] as string[])
vi.mock('@/stores/sessions', async (load) => ({
  ...(await load<typeof import('@/stores/sessions')>()),
  takeBackQueued: async (tab: Tab) => void taken.push(tab.id),
}))

let w: VueWrapper | undefined
beforeEach(() => {
  language.value = 'en'
  connection.state = 'open'
  taken.length = 0
})
afterEach(() => {
  connection.state = 'idle'
  w?.unmount()
  w = undefined
})

describe('queued messages', () => {
  it('lists steering then follow-ups, without their kind, and skips blanks', () => {
    expect(queuedTexts({ steering: ['a', '  '], followUp: ['b'] })).toEqual(['a', 'b'])
    expect(queuedTexts(null)).toEqual([])
    expect(queuedTexts(meta('h'))).toEqual([])
  })

  it('shows faded bubbles with one "Queued" label and takes them back with the button', async () => {
    w = mount(QueuedMessages, { props: { tab: readyTab({ actions: { dequeue: true }, steering: ['turn left'], followUp: ['then stop'] }) } })
    const bubbles = w.findAll('[data-testid="queued-message"]')
    expect(bubbles.map((b) => b.text())).toEqual(['turn left', 'then stop'])
    expect(w.get('[data-testid="queued-label"]').text()).toBe('Queued · 2')
    expect(w.text()).not.toMatch(/steer|follow-up|引导/i)
    expect(w.html()).not.toContain('border-dashed')
    await w.get('[data-testid="queued-take-back"]').trigger('click')
    expect(taken).toEqual(['t1'])
  })

  it('shows the native queue without a withdrawal action when not advertised', () => {
    w = mount(QueuedMessages, { props: { tab: readyTab({ steering: ['visible'] }) } })
    expect(w.get('[data-testid="queued-message"]').text()).toBe('visible')
    expect(w.find('[data-testid="queued-take-back"]').exists()).toBe(false)
  })

  it('has no take-back for a read-only session and nothing when the queue is empty', () => {
    w = mount(QueuedMessages, { props: { tab: readyTab({ actions: { dequeue: true }, steering: ['x'], readOnly: true }) } })
    expect(w.find('[data-testid="queued-message"]').exists()).toBe(true)
    expect(w.find('[data-testid="queued-take-back"]').exists()).toBe(false)
    w.unmount()
    w = mount(QueuedMessages, { props: { tab: readyTab({ steering: [], followUp: [] }) } })
    expect(w.find('[data-testid="queued"]').exists()).toBe(false)
  })
})
