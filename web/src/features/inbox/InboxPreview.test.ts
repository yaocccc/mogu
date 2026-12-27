import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Events, Methods, type SessionMeta } from '@/protocol/types'
import { bootTestPage, flush, info, items, meta, snapshot } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'
import type { Task } from './tasks'

enableAutoUnmount(afterEach)
const task = (over: Partial<Task> = {}): Task => ({
  key: 'local/a', kind: 'working', hostId: '', host: 'Local', offline: false, title: 'Review',
  cwd: '/p', project: 'p', projectLabel: 'p', backend: '', logo: '', open() {}, at: 25, logicalId: 'a', session: 's', ...over,
})

async function ready(over: Partial<SessionMeta>, list = items('Current work'), itemBase = 0) {
  const env = await bootTestPage({}, { live: [live('s', '/file', 'working', { logicalId: 'a' })] })
  const tab = env.sessions.tabBySession('s')!
  const data = { logicalId: 'a', bindingEpoch: 3, ...over }
  await env.reply(Methods.SessionSubscribe, { ...snapshot('s', 1, list, data), itemBase })
  tab.draft = 'local draft'
  tab.unread = true
  const ui = mount((await import('./InboxPreview.vue')).default, { props: { task: task() }, attachTo: document.body })
  return { env, ui, tab, socket: env.sock(), data }
}

it('reuses a subscribed window without reading or changing the tab and binds answers to the current dialog', async () => {
  const { ui, tab, socket, data } = await ready({
    status: 'waiting', dialogs: [{ id: 'ask', method: 'confirm', title: 'Review?', created: 2, bindingEpoch: 3 }],
  })
  await flush()
  expect(ui.text()).toContain('Current work')
  const yes = ui.get('[data-testid="dialog-yes"]')
  await Promise.all([yes.trigger('click'), yes.trigger('click')])
  expect(socket.sent.filter(f => f.method === Methods.SessionDialog).map(f => f.params)).toEqual([
    { session: 's', dialog: 'ask', bindingEpoch: 3, confirmed: true },
  ])
  expect(ui.text()).toContain('Review?')
  socket.event(Events.SessionPatch, { session: 's', revision: 2, meta: meta('s', { ...data, status: 'working', dialogs: [] }) })
  socket.fail(socket.request(Methods.SessionDialog)!.id!, 'not_found')
  await flush()
  expect(ui.text()).not.toContain('Review?')
  expect(tab.draft).toBe('local draft')
  expect(tab.unread).toBe(true)
  expect(socket.methods().filter(x => x === Methods.SessionSubscribe)).toHaveLength(1)
  expect(socket.request(Methods.InboxMark)).toBeUndefined()
})

it('keeps a dialog claim across navigation while the original RPC is unresolved', async () => {
  const { ui, socket } = await ready({ status: 'waiting', dialogs: [
    { id: 'ask', method: 'confirm', title: 'Review?', created: 2, bindingEpoch: 3 },
  ] })
  await ui.get('[data-testid="dialog-yes"]').trigger('click')
  await ui.setProps({ task: task({ offline: true }) })
  await ui.setProps({ task: task() })
  await ui.get('[data-testid="dialog-yes"]').trigger('click')
  expect(socket.methods().filter(m => m === Methods.SessionDialog)).toHaveLength(1)
})

it('requires explicit questionnaire submission in the board and discards stale choices across epochs', async () => {
  const dialog = { id: 'ask', method: 'select', title: 'Review', created: 1, bindingEpoch: 3,
    questionnaire: { active: 0, questions: [{ question: 'Which branch?', options: ['main', 'feature'] }] } }
  const { ui, socket, data } = await ready({ status: 'waiting', dialogs: [dialog] })
  await ui.get('[data-testid="quest-row-1"]').trigger('click')
  expect(socket.request(Methods.SessionDialog)).toBeUndefined()
  socket.event(Events.SessionPatch, { session: 's', revision: 2, meta: meta('s', {
    ...data, bindingEpoch: 4, dialogs: [{ ...dialog, bindingEpoch: 4 }],
  }) })
  await flush()
  expect(ui.get('[data-testid="quest-row-1"]').attributes('aria-selected')).toBe('false')
  await ui.get('[data-testid="quest-row-0"]').trigger('click')
  await ui.get('[data-testid="quest-submit"]').trigger('click')
  expect(socket.request(Methods.SessionDialog)?.params).toMatchObject({ bindingEpoch: 4, answer: { choices: ['main'] } })
})

async function remotePreview() {
  const env = await bootTestPage()
  const { addPairedDaemon } = await import('@/stores/daemons')
  const { activeHosts } = await import('@/stores/active')
  const url = 'ws://127.0.0.1:9123/ws'
  const { id } = addPairedDaemon({ url, credential: 'mogu_dev_' + 'f'.repeat(32), deviceId: 'fake' })
  activeHosts.set(id, { url, status: 'online', list: { info: env.daemonStore.daemon.info!, projects: [], viewed: '', rows: [] }, working: 1, waiting: 0 })
  const front = env.sock()
  const row = task({ hostId: id, key: id + '/a', session: undefined, kind: 'unread' })
  const ui = mount((await import('./InboxPreview.vue')).default, { props: { task: row } })
  async function handshake() {
    await flush()
    const s = env.sock()
    expect(s).not.toBe(front)
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info())
    await flush()
    return s
  }
  return { env, ui, front, row, handshake }
}

it.each(['confirm', 'submit'])('lets an in-flight private %s finish on its original peer during navigation', async action => {
  const { ui, row, handshake } = await remotePreview()
  const socket = await handshake()
  socket.reply(socket.request(Methods.SessionOpen)!.id!, { session: { session: 's', logicalId: 'a' } })
  await flush()
  const confirm = action === 'confirm'
  const dialogs = confirm ? [{ id: 'd', method: 'confirm', title: 'Proceed?', created: 1 }] : []
  socket.reply(socket.request(Methods.SessionSubscribe)!.id!, snapshot('s', 1, [], {
    logicalId: 'a', dialogs, busy: true, activeRoute: 'route',
  }))
  await flush()
  if (confirm) await ui.get('[data-testid="dialog-yes"]').trigger('click')
  else {
    await ui.get('[data-testid="inbox-input"]').setValue('Continue')
    await ui.get('form').trigger('submit')
  }
  const method = confirm ? Methods.SessionDialog : Methods.SessionSubmit
  const request = socket.request(method)!
  expect(request.params).toMatchObject({ session: 's' })
  await ui.setProps({ task: { ...row, key: row.hostId + '/b', logicalId: 'b' } })
  expect(socket.closed).toBe(false)
  socket.reply(request.id!, confirm ? {} : { ...request.params as object, logicalId: 'a', state: 'accepted' })
  await flush()
  expect(socket.closed).toBe(true)
  expect(socket.methods().filter(m => m === method)).toHaveLength(1)
})

it('cold opens only the selected host, ignores old selections, reads history and resyncs gaps', async () => {
  const { env, ui, front, row, handshake } = await remotePreview()
  const old = await handshake()
  expect(old.request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'a' })
  await ui.setProps({ task: { ...row, key: row.hostId + '/b', logicalId: 'b' } })
  expect(old.closed).toBe(true)
  expect(old.request(Methods.SessionSubscribe)).toBeUndefined()
  old.reply(old.request(Methods.SessionOpen)!.id!, { session: { session: 's', logicalId: 'a' } })
  const s = await handshake()
  s.reply(s.request(Methods.SessionOpen)!.id!, { session: { session: 's', logicalId: 'b' } })
  await flush()
  const snap = snapshot('s', 1, items('selected message'), { logicalId: 'b' })
  s.reply(s.request(Methods.SessionSubscribe)!.id!, { ...snap, itemBase: 1 })
  await flush()
  await ui.get('[data-testid="inbox-older"]').trigger('click')
  expect(s.request(Methods.SessionHistory)?.params).toMatchObject({ session: 's', before: 1, revision: 1 })
  s.reply(s.request(Methods.SessionHistory)!.id!, { itemBase: 0, revision: 2, items: items('stale result') })
  await flush()
  expect(ui.text()).not.toContain('stale result')
  await ui.get('[data-testid="inbox-older"]').trigger('click')
  s.reply(s.request(Methods.SessionHistory)!.id!, { itemBase: 0, revision: 1, items: items('older result') })
  await flush()
  expect(ui.text()).toContain('older result')
  s.event(Events.SessionPatch, { session: 's', revision: 3, items: { start: 0, items: items('skipped patch') } })
  await flush()
  expect(s.methods().filter(x => x === Methods.SessionSubscribe)).toHaveLength(2)
  s.reply(s.request(Methods.SessionSubscribe)!.id!, { ...snap, revision: 3, items: items('new baseline') })
  await flush()
  expect(ui.text()).toContain('new baseline')
  s.event(Events.SessionPatch, { session: 's', revision: 4, meta: meta('s', { logicalId: 'b', dialogs: [
    { id: 'd1', method: 'input', title: 'Release name', bindingEpoch: 6, created: 100 },
  ] }) })
  await flush()
  await ui.get('[data-testid="dialog-input"]').setValue('version two')
  await ui.get('[data-testid="dialog-submit"]').trigger('click')
  expect(s.request(Methods.SessionDialog)?.params).toEqual({ dialog: 'd1', session: 's', bindingEpoch: 6, value: 'version two' })
  expect(front.request(Methods.SessionDialog)).toBeUndefined()
  expect(front.request(Methods.SessionOpen)).toBeUndefined()
  expect(front.request(Methods.SessionSubscribe)).toBeUndefined()
  await ui.setProps({ task: { ...row, offline: true } })
  expect(s.closed).toBe(true)
  expect(env.sessions.sessions.tabs).toHaveLength(0)
})

it.each([true, false])('waits for the foreground subscription without a duplicate peer (cold open: %s)', async cold => {
  const env = await bootTestPage({}, { live: cold ? [] : [live('s', '/file', 'working', { logicalId: 'a' })] })
  if (cold) env.sessions.openSession({ logicalId: 'a' }, true)
  const foreground = env.sock()
  const ui = mount((await import('./InboxPreview.vue')).default, { props: { task: task() } })
  await flush()
  expect(ui.find('[role="status"]').exists()).toBe(false)
  expect(env.sock()).toBe(foreground)
  if (cold) await env.reply(Methods.SessionOpen, { session: { logicalId: 'a', session: 's' } })
  await env.reply(Methods.SessionSubscribe, snapshot('s', 1, items('shared window'), { logicalId: 'a' }))
  expect(ui.text()).toContain('shared window')
})

const older = '[data-testid="inbox-older"]'

it('prepends to the live window and anchors only the prepend, not streaming or reader motion during the RPC', async () => {
  const { ui, socket, env, tab } = await ready({}, items('tail'), 1)
  const area = ui.get('[data-testid="transcript"]')
  const node = area.element as HTMLElement
  Object.defineProperty(node, 'scrollHeight', {
    get: () => 500 + (node.textContent?.includes('stream') ? 40 : 0) + (node.textContent?.includes('older row') ? 100 : 0),
  })
  await area.trigger('wheel', { deltaY: -5 })
  node.scrollTop = 30
  await ui.get(older).trigger('click')
  socket.event(Events.SessionPatch, {
    session: 's', revision: 2, deltas: [{ index: 1, id: 'tail', text: ' stream' }],
    meta: meta('s', { logicalId: 'a', dialogs: [{ id: 'ask', method: 'confirm', title: 'Still here?', created: 3 }] }),
  })
  await flush()
  expect(ui.text()).toContain('tail stream')
  node.scrollTop = 15
  await env.reply(Methods.SessionHistory, { revision: 1, itemBase: 0, items: items('older row') })
  expect(ui.text()).toContain('older row')
  expect(ui.text()).toContain('Still here?')
  expect(node.scrollTop).toBe(115)
  expect(tab.snapshot?.itemBase).toBe(1)
  socket.event(Events.SessionPatch, { session: 's', revision: 3, deltas: [{ index: 1, id: 'tail', text: ' continues' }] })
  await flush()
  expect(ui.text()).toContain('tail stream continues')
  expect(ui.text()).toContain('older row')
})

it('restarts conflicted chunks from byte zero and expands only the original stub amid live output', async ({ onTestFinished }) => {
  const full = JSON.stringify({ id: 'large', role: 'user', text: 'Expanded message' })
  const stub = { id: 'large', role: 'user', deferredBytes: full.length }
  const { ui, socket, env, tab } = await ready({}, [stub, ...items('tail')], 4)
  vi.useFakeTimers()
  onTestFinished(() => { vi.useRealTimers() })
  const chunk = Methods.SessionItemChunk
  await ui.get('[data-testid="inbox-full"]').trigger('click')
  await env.reply(chunk, { revision: 1, next: 3, data: btoa('bad'), done: false })
  expect(env.pending(chunk)?.params).toMatchObject({ index: 4, revision: 1, offset: 3 })
  // The daemon can cancel deferred hydration before emitting the patch.
  await env.fail(chunk, 'conflict')
  socket.event(Events.SessionPatch, { session: 's', revision: 2, items: { start: 5, items: items('replacement') } })
  await vi.advanceTimersByTimeAsync(500)
  expect(env.pending(chunk)?.params).toMatchObject({ index: 4, revision: 2, offset: 0 })
  // A patch overtaking a non-final chunk also requires a fresh byte stream.
  socket.event(Events.SessionPatch, { session: 's', revision: 3, deltas: [{ index: 5, id: 'replacement', text: ' stream' }] })
  await env.reply(chunk, { revision: 2, next: 5, data: btoa(full.slice(0, 5)), done: false })
  await vi.advanceTimersByTimeAsync(500)
  expect(env.pending(chunk)?.params).toMatchObject({ index: 4, revision: 3, offset: 0 })
  await env.reply(chunk, { revision: 3, next: 5, data: btoa(full.slice(0, 5)), done: false })
  socket.event(Events.SessionPatch, { session: 's', revision: 4, deltas: [{ index: 5, id: 'replacement', text: 'ed' }] })
  await env.reply(chunk, { revision: 3, next: full.length, data: btoa(full.slice(5)), done: true })
  expect(ui.text()).toContain('Expanded message')
  expect(ui.text()).toContain('replacement streamed')
  expect(tab.snapshot?.items[0].deferredBytes).toBe(full.length)
})

it('rejects a late full item after a replacement reuses its id and size', async () => {
  const full = JSON.stringify({ id: 'large', role: 'user', text: 'obsolete' })
  const stub = { id: 'large', role: 'user', deferredBytes: full.length }
  const { ui, socket, env } = await ready({}, [stub])
  await ui.get('[data-testid="inbox-full"]').trigger('click')
  socket.event(Events.SessionPatch, { session: 's', revision: 2, items: { start: 0, items: [stub] } })
  await env.reply(Methods.SessionItemChunk, { revision: 1, next: full.length, data: btoa(full), done: true })
  expect(ui.text()).not.toContain('obsolete')
  expect(ui.get('[data-testid="inbox-full"]').attributes('disabled')).toBeUndefined()
})

it.for(['page', 'item'])('keeps the %s read pending across sustained revision conflicts without polling the daemon', async (kind, { onTestFinished }) => {
  const full = JSON.stringify({ id: 'large', role: 'user', text: 'Expanded message' })
  const stub = { id: 'large', role: 'user', deferredBytes: full.length }
  const { ui, socket, env } = await ready({}, [stub, ...items('tail')], 1)
  vi.useFakeTimers()
  onTestFinished(() => { vi.useRealTimers() })
  const method = kind === 'page' ? Methods.SessionHistory : Methods.SessionItemChunk
  const stream = (revision: number) => socket.event(Events.SessionPatch, {
    session: 's', revision, deltas: [{ index: 2, id: 'tail', text: '+' }],
  })
  await ui.get(kind === 'page' ? older : '[data-testid="inbox-full"]').trigger('click')
  for (let revision = 1; revision <= 3; revision++) {
    expect(env.pending(method)?.params).toMatchObject({ revision })
    if (kind === 'item') {
      await env.reply(method, { revision, next: 3, data: btoa('bad'), done: false })
      expect(env.pending(method)?.params).toMatchObject({ offset: 3 })
    }
    stream(revision + 1)
    await env.fail(method, 'conflict')
    if (revision < 3) await vi.advanceTimersByTimeAsync(500)
  }
  for (let revision = 5; revision <= 20; revision++) {
    stream(revision)
    await vi.advanceTimersByTimeAsync(100)
    expect(env.pending(method)).toBeUndefined()
  }
  expect(ui.find('[role="alert"]').exists()).toBe(false)
  expect(ui.get('[data-testid="inbox-cancel-read"]').isVisible()).toBe(true)
  await vi.advanceTimersByTimeAsync(1200)
  if (kind === 'page') {
    expect(env.pending(method)?.params).toMatchObject({ revision: 20, before: 1 })
    await env.reply(method, { revision: 20, itemBase: 0, items: items('earlier message') })
    expect(ui.text()).toContain('earlier message')
  } else {
    expect(env.pending(method)?.params).toMatchObject({ revision: 20, index: 1, offset: 0 })
    await env.reply(method, { revision: 20, next: full.length, data: btoa(full), done: true })
    expect(ui.text()).toContain('Expanded message')
  }
  expect(ui.text()).toContain('tail' + '+'.repeat(19))
})

it('rechecks edits before the page boundary and offers a manual retry for a conflict without a new revision', async ({ onTestFinished }) => {
  const { ui, socket, env } = await ready({}, items('tail'), 1)
  vi.useFakeTimers()
  onTestFinished(() => { vi.useRealTimers() })
  await ui.get(older).trigger('click')
  for (let revision = 1; revision <= 3; revision++) {
    expect(env.pending(Methods.SessionHistory)?.params).toMatchObject({ revision, before: 1 })
    if (revision === 1) {
      socket.event(Events.SessionPatch, { session: 's', revision: 2, deltas: [{ index: 0, id: 'hidden', text: ' changed' }] })
      await env.reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('hidden') })
      expect(ui.text()).not.toContain('hidden')
    } else {
      if (revision < 3) socket.event(Events.SessionPatch, { session: 's', revision: revision + 1 })
      await env.fail(Methods.SessionHistory, 'conflict', undefined, 'Transcript changed')
    }
    await vi.advanceTimersByTimeAsync(1000)
  }
  expect(env.pending(Methods.SessionHistory)).toBeUndefined()
  expect(ui.get('[role="alert"]').text()).toContain('Transcript changed')
  await ui.get(older).trigger('click')
  await env.reply(Methods.SessionHistory, { revision: 3, itemBase: 0, items: items('manual page') })
  expect(ui.text()).toContain('manual page')
})

it('cancels a pending read without applying its late response', async () => {
  const { ui, env } = await ready({}, items('tail'), 1)
  await ui.get(older).trigger('click')
  await ui.get('[data-testid="inbox-cancel-read"]').trigger('click')
  await env.reply(Methods.SessionHistory, { revision: 1, itemBase: 0, items: items('cancelled page') })
  expect(ui.text()).not.toContain('cancelled page')
  expect(ui.get(older).attributes('disabled')).toBeUndefined()
})

it('does not retry an old read after leaving and returning to the same tab', async ({ onTestFinished }) => {
  const { ui, socket, env } = await ready({}, items('tail'), 1)
  vi.useFakeTimers()
  onTestFinished(() => { vi.useRealTimers() })
  await ui.get(older).trigger('click')
  await env.fail(Methods.SessionHistory, 'conflict')
  await ui.setProps({ task: task({ key: 'local/b', logicalId: 'b', session: 'other', offline: true }) })
  socket.event(Events.SessionPatch, { session: 's', revision: 2 })
  await ui.setProps({ task: task() })
  await vi.advanceTimersByTimeAsync(1000)
  expect(env.pending(Methods.SessionHistory)).toBeUndefined()
  expect(ui.find('[role="alert"]').exists()).toBe(false)
  expect(ui.get(older).attributes('disabled')).toBeUndefined()
})

it('isolates old page replies from a new read after a private window reset', async () => {
  const { ui, handshake } = await remotePreview()
  const socket = await handshake()
  socket.reply(socket.request(Methods.SessionOpen)!.id!, { session: { session: 's', logicalId: 'a' } })
  await flush()
  const baseline = { ...snapshot('s', 1, items('tail'), { logicalId: 'a' }), itemBase: 1 }
  socket.reply(socket.request(Methods.SessionSubscribe)!.id!, baseline)
  await flush()
  await ui.get(older).trigger('click')
  const old = socket.request(Methods.SessionHistory)!
  socket.event(Events.SessionPatch, { session: 's', revision: 2, windowReset: true })
  socket.reply(socket.request(Methods.SessionSubscribe)!.id!, { ...baseline, revision: 2 })
  await flush()
  await ui.get(older).trigger('click')
  socket.reply(old.id!, { revision: 1, itemBase: 0, items: items('obsolete') })
  await flush()
  expect(ui.text()).not.toContain('obsolete')
  expect(ui.get(older).attributes('disabled')).toBeDefined()
  socket.event(Events.SessionPatch, { session: 's', revision: 3, deltas: [{ index: 1, id: 'tail', text: ' continues' }] })
  socket.reply(socket.request(Methods.SessionHistory)!.id!, { revision: 2, itemBase: 0, items: items('new page') })
  await flush()
  expect(ui.text()).toContain('new page')
  expect(ui.text()).toContain('tail continues')
})

it('preserves locally expanded context through deltas without mutating the shared window', async () => {
  const env = await bootTestPage({}, { live: [live('s', '/file', 'working', { logicalId: 'a' })] })
  const foreground = env.sock()
  const full = JSON.stringify({ id: 'large', role: 'user', text: 'Expanded context' })
  const stub = { id: 'large', role: 'user', deferredBytes: full.length }
  await env.reply(Methods.SessionSubscribe, snapshot('s', 1, [stub, ...items('reply')], { logicalId: 'a' }))
  const ui = mount((await import('./InboxPreview.vue')).default, { props: { task: task() } })
  await ui.get('button').trigger('click')
  await env.reply(Methods.SessionItemChunk, { revision: 1, next: full.length, data: btoa(full), done: true })
  expect(ui.text()).toContain('Expanded context')
  foreground.event(Events.SessionPatch, { session: 's', revision: 2, deltas: [{ index: 1, id: 'reply', text: ' streamed' }] })
  await flush()
  expect(ui.text()).toContain('reply streamed')
  expect(ui.text()).toContain('Expanded context')
  expect(env.sessions.tabBySession('s')!.snapshot?.items[0].deferredBytes).toBe(full.length)
  foreground.event(Events.SessionPatch, { session: 's', revision: 3, items: { start: 0, items: items('different') } })
  await flush()
  expect(ui.text()).not.toContain('Expanded context')
})

it.each([true, false])('settles a definitive admission refusal after navigation (returned: %s)', async returned => {
  const { ui, socket } = await ready({ busy: true, activeRoute: 'route' })
  const input = () => ui.get('[data-testid="inbox-input"]')
  await input().setValue('Keep me')
  await ui.get('[data-testid="inbox-send"]').trigger('click')
  const request = socket.request(Methods.SessionSubmit)!
  await ui.setProps({ task: task({ offline: true }) })
  if (returned) await ui.setProps({ task: task() })
  socket.push({ id: request.id, error: { code: 'conflict', message: 'Refused', notDelivered: true } })
  await flush()
  if (!returned) await ui.setProps({ task: task() })
  await flush()
  expect((input().element as HTMLTextAreaElement).value).toBe('Keep me')
  expect(input().attributes('disabled')).toBeUndefined()
  expect(socket.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
})

it('resolves ambiguous follow-ups by operation ID only, preserving ordinary input', async () => {
  const { ui, socket, tab } = await ready({ busy: true, activeRoute: 'route', activeThinking: 'high' })
  await ui.get('[data-testid="inbox-input"]').setValue('Please also check tests')
  await ui.get('[data-testid="inbox-send"]').trigger('click')
  const submitted = socket.request(Methods.SessionSubmit)!
  expect(submitted.params).toMatchObject({ session: 's', routeId: 'route', thinking: 'high', text: 'Please also check tests' })
  const { operationId } = submitted.params as { operationId: string }
  socket.fail(submitted.id!, 'unknown')
  await flush()
  const lookup = socket.request(Methods.OperationsGet)!
  expect(lookup.params).toEqual({ operationId })
  socket.reply(lookup.id!, { operationId, logicalId: 'a', state: 'unknown' })
  await flush()
  expect((ui.get('[data-testid="inbox-input"]').element as HTMLTextAreaElement).value).toBe('Please also check tests')
  socket.event(Events.SessionOperationChanged, { operationId, logicalId: 'a', state: 'accepted' })
  await flush()
  expect((ui.get('[data-testid="inbox-input"]').element as HTMLTextAreaElement).value).toBe('')
  expect(socket.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  expect(tab.draft).toBe('local draft')
})

it('only follows a matching idle route and never submits after the preview changed', async () => {
  const { ui, socket, tab, data } = await ready({ source: 'owner', model: { id: 'm', provider: 'vendor' } })
  const routes = ['other', 'owner'].map(backendId => ({
    backendId, provider: 'vendor', model: 'm', routeId: 'route-' + backendId, available: true, thinking: ['medium'],
  }))
  const send = async () => {
    await ui.get('[data-testid="inbox-input"]').setValue('follow-up')
    await ui.get('[data-testid="inbox-send"]').trigger('click')
    expect(socket.request(Methods.SessionModels)?.params).toEqual({ session: 's' })
  }
  await send()
  socket.event(Events.SessionPatch, { session: 's', revision: 2, meta: meta('s', { ...data, bindingEpoch: 4 }) })
  await flush()
  socket.reply(socket.request(Methods.SessionModels)!.id!, { routes })
  await flush()
  expect(socket.request(Methods.SessionSubmit)).toBeUndefined()
  await send()
  socket.reply(socket.request(Methods.SessionModels)!.id!, { routes })
  await flush()
  expect(socket.request(Methods.SessionSubmit)?.params).toMatchObject({ text: 'follow-up', routeId: 'route-owner', thinking: 'medium' })
  const request = socket.request(Methods.SessionSubmit)!
  const { operationId } = request.params as { operationId: string }
  socket.reply(request.id!, { logicalId: 'a', operationId, state: 'failed', notDelivered: true })
  await flush()
  expect((ui.get('[data-testid="inbox-input"]').element as HTMLTextAreaElement).value).toBe('follow-up')
  expect(tab.draft).toBe('local draft')
  expect(socket.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
})

it('reports an abandoned route check instead of silently losing the follow-up on navigation', async () => {
  const { ui, socket } = await ready({ source: 'owner' })
  const { ui: shell } = await import('@/stores/ui')
  await ui.get('[data-testid="inbox-input"]').setValue('Unsent follow-up')
  await ui.get('[data-testid="inbox-send"]').trigger('click')
  expect(socket.request(Methods.SessionModels)).toBeDefined()
  await ui.setProps({ task: task({ offline: true }) })
  expect(shell.toasts.at(-1)?.text).toContain('not sent')
  socket.reply(socket.request(Methods.SessionModels)!.id!, { routes: [] })
  await flush()
  await ui.setProps({ task: task() })
  expect(socket.request(Methods.SessionSubmit)).toBeUndefined()
  expect((ui.get('[data-testid="inbox-input"]').element as HTMLTextAreaElement).value).toBe('Unsent follow-up')
})

it('does not send a stale preflight when a questionnaire replaces the editor', async () => {
  const { ui, socket, data } = await ready({ source: 'owner', model: { id: 'm', provider: 'vendor' } })
  await ui.get('[data-testid="inbox-input"]').setValue('stale draft')
  await ui.get('[data-testid="inbox-send"]').trigger('click')
  socket.event(Events.SessionPatch, { session: 's', revision: 2, meta: meta('s', { ...data, dialogs: [
    { id: 'review', created: 3, method: 'confirm', title: 'Proceed?' },
  ] }) })
  await flush()
  socket.reply(socket.request(Methods.SessionModels)!.id!, { routes: [
    { backendId: 'owner', provider: 'vendor', model: 'm', routeId: 'r', available: true, thinking: ['medium'] },
  ] })
  await flush()
  expect(socket.request(Methods.SessionSubmit)).toBeUndefined()
  expect(ui.text()).toContain('Proceed?')
})

it('submits exactly one custom alternative via the keyboard without combining single-select answers', async () => {
  const { ui, socket } = await ready({ dialogs: [{
    id: 'q', title: 'Release', created: 1, method: 'select',
    questionnaire: { active: 0, questions: [{ question: 'When?', options: ['Monday', 'Tuesday'] }] },
  }] })
  await ui.get('[data-testid="quest-row-1"]').trigger('click')
  const field = ui.get('[data-testid="quest-custom"]')
  await field.setValue('Later')
  await field.trigger('keydown', { key: 'Enter', metaKey: true })
  expect(socket.request(Methods.SessionDialog)?.params).toEqual({
    session: 's', dialog: 'q', bindingEpoch: 3, answer: { custom: ['Later'] },
  })
})

it('keeps the response pending after navigation and reconciles via its original receipt only', async () => {
  const { ui, socket, tab } = await ready({ busy: true, activeRoute: 'route' })
  await ui.get('[data-testid="inbox-input"]').setValue('Please check tests')
  await ui.get('[data-testid="inbox-input"]').trigger('keydown', { key: 'Enter', ctrlKey: true })
  const submitted = socket.request(Methods.SessionSubmit)!
  const { operationId } = submitted.params as { operationId: string }
  await ui.setProps({ task: task({ offline: true }) })
  socket.fail(submitted.id!, 'unknown')
  await flush()
  await ui.setProps({ task: task() })
  await flush()
  const lookup = socket.request(Methods.OperationsGet)!
  expect(lookup.params).toEqual({ operationId })
  socket.reply(lookup.id!, { operationId, logicalId: 'a', state: 'completed' })
  await flush()
  expect((ui.get('[data-testid="inbox-input"]').element as HTMLTextAreaElement).value).toBe('')
  expect(socket.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  expect(tab.draft).toBe('local draft')
})
