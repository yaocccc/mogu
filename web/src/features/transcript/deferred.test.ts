import { afterEach, beforeAll, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { h, markRaw, nextTick } from 'vue'
import { install as plugins } from '@/features/plugins'
import { Methods, type Item } from '@/protocol/types'
import * as transport from '@/stores/connection'
import { activeTab, sessions, type Tab } from '@/stores/sessions'
import { info, snapshot } from '../../../tests/helpers'
import { daemon } from '@/stores/daemon'
import TranscriptView from './TranscriptView.vue'

const prefix: Item = { id: 'first', role: 'tool', toolName: 'read', hasResult: true }
const live = { id: 'work', role: 'tool', running: true }
const batch = (title: string): Item => ({
  ...live, toolName: 'review', toolId: 'w', text: 'x'.repeat(70 * 1024),
  display: { plugin: 'demo', expanded: true, blocks: [
    { kind: 'list', rows: [{ spans: [{ text: title }], key: '0', action: { id: 'grant', label: 'Inspect' } }] },
  ] },
})
const stub = (title: string) => ({ ...live, deferredBytes: JSON.stringify(batch(title)).length })
function windowOf(revision: number, item: Item, itemBase = 40) {
  return markRaw({ ...snapshot('s', revision, [prefix, item]), itemBase })
}

let wrapper: VueWrapper
beforeAll(() => plugins())
afterEach(() => {
  wrapper?.unmount()
  daemon.info = null
  sessions.tabs = []
  transport.connection.state = 'idle'
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function show(item = batch('initial')) {
  vi.useFakeTimers()
  daemon.info = info({ features: ['toolViewsV1'] })
  const call = vi.spyOn(transport, 'call')
  transport.connection.state = 'open'
  sessions.tabs = [{ id: 't', phase: 'ready', session: 's', snapshot: windowOf(1, item) } as Tab]
  sessions.activeId = 't'
  const tab = activeTab.value!
  wrapper = mount({ render: () => {
    const current = activeTab.value!
    return h(TranscriptView, { items: current.snapshot!.items, session: current.session })
  } })
  const el = wrapper.get('[data-testid="transcript"]').element
  Object.defineProperties(el, { clientHeight: { value: 500 }, scrollHeight: { value: 5000 } })
  el.scrollTop = 4500
  return { tab, call }
}

it.each([true, false])('keeps manual group and earlier choices when older calls merge (running: %s)', async running => {
  const { tab } = show()
  const suffix = Array.from({ length: 6 }, (_, i) => ({ ...prefix, id: 'run-' + running + i }))
  if (running) suffix.push(batch('active'))
  tab.snapshot = markRaw({ ...snapshot('s', 2, suffix), itemBase: 4 })
  await nextTick()
  const toggle = () => wrapper.get('[data-testid="tool-group-toggle"]').trigger('click')
  const earlier = () => wrapper.get('[data-testid="tool-group-earlier"]')
  if (!running) await toggle()
  await earlier().trigger('click')
  if (running) await toggle()
  const items = [{ ...prefix, id: 'older-' + running }, ...suffix]
  tab.snapshot = markRaw({ ...snapshot('s', 2, items), itemBase: 3 })
  await nextTick()
  expect(wrapper.find('[data-testid="tool-group-body"]').exists()).toBe(!running)
  if (running) await toggle()
  expect(earlier().attributes('aria-expanded')).toBe('true')
})

it('renders the current compact card on first load and every reset without waiting for a quiet tail', async () => {
  const compact = (title: string) => ({ ...stub(title), toolName: 'review', toolId: 'w', display: batch(title).display })
  const { tab, call } = show(compact('initial card'))
  const task = wrapper.get('[data-tool-view-key="0"]').element
  expect(task.textContent).toContain('initial card')
  tab.snapshot = windowOf(2, batch('older full item'))
  await nextTick()
  for (const revision of [3, 4]) {
    tab.snapshot = windowOf(revision, compact('progress ' + revision))
    await nextTick()
    expect(task.textContent).toContain('progress ' + revision)
    expect(wrapper.find('[data-testid="history-deferred"]').exists()).toBe(false)
  }
  await vi.advanceTimersByTimeAsync(16000)
  expect(task.textContent).toContain('progress 4')
  expect(tab.snapshot.items[1].deferredBytes).toBeTruthy()
  expect(call).not.toHaveBeenCalledWith(Methods.SessionItemChunk, expect.anything())
})

it('keeps the running tail in its group across resets and refreshes the real stub in chunks', async () => {
  const { tab, call } = show()
  const task = wrapper.get('[data-tool-view-key="0"]').element
  for (const revision of [2, 3]) {
    const title = `progress ${revision}`
    const json = JSON.stringify(batch(title))
    for (let offset = 0; offset < json.length; offset += 32768) {
      const next = Math.min(offset + 32768, json.length)
      call.mockResolvedValueOnce({ revision, data: btoa(json.slice(offset, next)), next, done: next === json.length })
    }
    tab.phase = 'subscribing'
    await nextTick()
    tab.snapshot = windowOf(revision, stub(title))
    tab.phase = 'ready'
    await nextTick()
    expect(wrapper.get('[data-testid="tool-group"]').attributes('data-count')).toBe('2')
    expect(wrapper.get('[data-tool-view-key="0"]').element).toBe(task)
    expect(wrapper.find('[data-testid="history-deferred"]').exists()).toBe(false)
    expect(tab.snapshot.items[1].deferredBytes).toBe(json.length)
    await vi.advanceTimersByTimeAsync(500)
    expect(call).toHaveBeenLastCalledWith(Methods.SessionItemChunk, { session: 's', revision, index: 41, offset: 65536 })
    expect(task.textContent).toContain(title)
    expect(tab.snapshot.items[1].deferredBytes).toBeUndefined()
  }
})

it('waits for a deferred final reply before attaching run stats', async () => {
  const { tab, call } = show()
  const reply = { id: 'answer', role: 'assistant' }
  const json = JSON.stringify({ ...reply, text: 'done' })
  const snap = windowOf(2, { ...reply, deferredBytes: json.length })
  snap.meta.working = { ...snap.meta.working, present: true, output: 256 }
  tab.snapshot = snap
  await nextTick()
  expect(wrapper.find('[data-testid="turn-stats"]').exists()).toBe(false)
  call.mockResolvedValueOnce({ revision: 2, data: btoa(json), next: json.length, done: true })
  await vi.advanceTimersByTimeAsync(500)
  expect(wrapper.get('[data-testid="turn-stats"]').text()).toContain('↓256')
})

it('exposes the normal retry on failure and replaces the preview with the retried result', async () => {
  const { tab, call } = show()
  call.mockRejectedValueOnce(new Error('offline'))
  const json = JSON.stringify(batch('retried'))
  tab.snapshot = windowOf(2, stub('retried'))
  await nextTick()
  await vi.advanceTimersByTimeAsync(500)
  expect(wrapper.find('[data-tool-view-key="0"]').exists()).toBe(false)
  call.mockResolvedValueOnce({ revision: 2, data: btoa(json), next: json.length, done: true })
  await wrapper.get('[data-testid="history-deferred"] button').trigger('click')
  await vi.advanceTimersByTimeAsync(10)
  expect(wrapper.get('[data-tool-view-key="0"]').text()).toContain('retried')
})

it('never borrows a tail across identities, completion, or reconnects', async () => {
  const { tab } = show(stub('first'))
  const marker = () => wrapper.find('[data-testid="history-deferred"]').exists()
  expect(marker()).toBe(true)
  for (const next of [
    windowOf(3, { ...stub('x'), id: 'other' }), windowOf(3, { ...stub('x'), id: '' }),
    windowOf(3, { ...stub('x'), running: false }), windowOf(3, stub('x'), 41),
  ]) {
    tab.snapshot = windowOf(2, batch('live'))
    await nextTick()
    tab.snapshot = next
    await nextTick()
    expect(marker()).toBe(true)
  }
  tab.snapshot = windowOf(4, batch('live'))
  await nextTick()
  transport.connection.generation++
  await nextTick()
  tab.snapshot = windowOf(5, stub('next'))
  await nextTick()
  expect(marker()).toBe(true)
  tab.snapshot = windowOf(6, batch('live'))
  await nextTick()
  sessions.tabs = [{ ...tab, id: 'other', snapshot: windowOf(7, stub('next')) }]
  sessions.activeId = 'other'
  await nextTick()
  expect(marker()).toBe(true)
})

it('expires stale progress if revisions keep interrupting the quiet period', async () => {
  const { tab, call } = show()
  const pending = stub('new')
  for (let revision = 2; revision <= 64; revision++) {
    tab.snapshot = windowOf(revision, pending)
    await nextTick()
    await vi.advanceTimersByTimeAsync(250)
  }
  expect(call).not.toHaveBeenCalled()
  expect(wrapper.find('[data-testid="history-deferred"]').exists()).toBe(true)
  expect(wrapper.find('[data-tool-view-key="0"]').exists()).toBe(false)
})
