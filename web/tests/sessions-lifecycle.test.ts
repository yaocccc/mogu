import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { flush, info, items, snapshot, startTestDaemon } from './helpers'
import { declareModels, route, routedMeta, routeSetup, setup, unsubscribed, view } from './sessions-helpers'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('requests tool displays and bounded subscriptions on v3', async () => {
  const env = await setup()
  env.store.openSession({ session: 'h', logicalId: 'L' })
  expect(env.sock().request(Methods.ClientEnableFeatures)).toBeUndefined()
  const params = env.pending(Methods.SessionSubscribe)?.params
  expect(params).toMatchObject({ session: 'h', lazyToolDetails: true })
  expect(params).toMatchObject({ toolDisplay: true, maxBytes: env.store.HISTORY_BYTES })
  await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L' }))
})

describe('native owner actions', () => {
  it('forks the original user entry from the message action during a later run', async () => {
    const env = await setup()
    const { mount } = await import('@vue/test-utils')
    const { default: Actions } = await import('@/features/transcript/MessageActions.vue')
    const tab = env.store.openSession({ session: 'h' })!
    const target = { phase: 'live' as const, bindingEpoch: 2 }
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [
      { id: 'entry/0', role: 'user', text: 'question' }, { id: 'reply', role: 'assistant', text: 'complete' },
      { id: 'entry/2', role: 'user', text: 'next' }, { id: 'tail', role: 'assistant', running: true },
    ], { ...routedMeta, ...target, busy: true, actions: { fork: true } }))
    tab.staged = { routeId: 'different' }
    tab.draft = 'keep'
    const w = mount(Actions, { props: { item: tab.snapshot!.items[0], index: 0, session: 'h', tab, readonly: false } })
    try {
      await w.get('[data-action="fork"]').trigger('click')
      expect(env.pending(Methods.SessionFork)?.params).toEqual({ session: 'h', entry: 'entry/0', target })
      env.sock().event('session.patch', { session: 'h', revision: 2, meta: snapshot('h', 2, [], { ...routedMeta, ...target }).meta })
      await env.reply(Methods.SessionFork, { file: 'child', nativeId: 'child', cwd: '/p', turn: 1 })
      expect(w.find('[data-action="fork"]').exists()).toBe(false)
      expect(env.pending(Methods.SessionOpen)).toBeUndefined()
      expect(tab.draft).toBe('keep')
      expect(tab.staged).toEqual({ routeId: 'different' })
    } finally { w.unmount() }
  })

  it('cancels a paused queue entry without resuming the queue', async () => {
    const op = { logicalId: 'L', operationId: 'op', state: 'queued' }
    const { tab, pending, reply } = await routeSetup({
      queuePaused: true, pendingOperations: [op], queuedPreviews: { op: { text: 'pending' } },
    })
    const { mount } = await import('@vue/test-utils')
    const { default: Queue } = await import('@/features/transcript/QueuedMessages.vue')
    const w = mount(Queue, { props: { tab } })
    try {
      expect(w.findAll('[data-testid="queued-message"]').map(b => b.text())).toEqual(['pending'])
      expect(w.find('[data-testid="queue-resume"]').exists()).toBe(true)
      await w.get('[data-testid="queue-cancel"]').trigger('click')
      expect((await reply(Methods.SessionCancelPending, { ...op, state: 'cancelled' })).params)
        .toEqual({ session: 'h', operationId: 'op' })
      expect(pending(Methods.SessionResumePending)).toBeUndefined()
    } finally { w.unmount() }
  })
})


describe('session store', () => {
  it('follows only visible work and waits, respecting a closed view on reconnect but not a daemon switch', async () => {
    const remote = { session: 'a', logicalId: 'A', file: '/x/a', cwd: '/x', status: 'waiting' }
    const local = { session: 'b', logicalId: 'B', cwd: '/p', status: 'working' }
    const { store, connection, sock } = await setup({}, false, [remote, { ...remote, session: 'alias' }, local,
      { session: 'i', status: 'idle' }, { session: 'hidden', status: 'working', hidden: true }])
    const handles = () => store.activeTabs.value.map(t => t.session)
    expect(handles()).toEqual(['a', 'b'])
    expect(store.activeTabs.value[0].cwd).toBe('/x')
    expect(sock().sent.filter(f => f.method === Methods.SessionSubscribe).map(f => f.params)).toEqual([
      { session: 'a', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true }, { session: 'b', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true },
    ])
    const draft = store.activeTab.value!
    expect(store.isDraft(draft)).toBe(true)
    store.closeSession(store.activeTabs.value[0].id)
    const reconnect = async (url: string) => {
      await startTestDaemon(connection, sock, {}, url)
      sock().event('sessions.live', { sessions: [remote] })
      await flush()
    }
    await reconnect('ws://127.0.0.1:8765/ws')
    expect(handles()).toEqual(['b'])
    expect(store.activeTab.value!.id).toBe(draft.id)
    await reconnect('ws://127.0.0.1:8766/ws')
    expect(handles()).toEqual(['a'])
    expect(store.activeTab.value).toBeNull()
  })

  it('ignores live handles received before daemon.info on reconnect and follows the fresh snapshot', async () => {
    const { sock, reply } = await setup()
    sock().drop()
    await vi.advanceTimersByTimeAsync(300)
    sock().open()
    sock().event('sessions.live', { sessions: [{ session: 'stale', logicalId: 'L', status: 'working' }] })
    await flush()
    await reply(Methods.DaemonInfo, info())
    expect(sock().methods()).not.toContain(Methods.ClientEnableFeatures)
    expect(sock().methods()).not.toContain(Methods.SessionSubscribe)
    await reply(Methods.SessionsLive, { sessions: [{ session: 'fresh', logicalId: 'L', status: 'working' }] })
    expect(sock().request(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'fresh' })
  })

  it('reminds on a new question after closing a running view, without stealing focus', async () => {
    const {store, sock, reply} = await setup()
    const draft = store.activeTab.value!
    const live = async (status: string, hidden = false) => {
      sock().event('sessions.live', { sessions: [{ session: 'h', logicalId: 'L', status, hidden }] })
      await flush()
    }
    const count = () => sock().methods().filter(m => m === Methods.SessionSubscribe).length
    await live('idle')
    await live('working', true)
    expect(count()).toBe(0)
    await live('working')
    await live('waiting')
    expect(count()).toBe(1)
    const tab = store.tabByLogicalId('L')!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L', status: 'working', busy: true }))
    await live('working')
    store.closeSession(tab.id)
    await live('working')
    expect(count()).toBe(1)
    await live('waiting')
    expect(count()).toBe(1)
    expect(store.activeTab.value).toBe(draft)
    expect(store.activeTabs.value.map(t => t.summary)).toMatchObject([{ logicalId: 'L', status: 'waiting' }])
    store.closeSession(store.activeTabs.value[0].id)
    await live('waiting')
    expect(store.activeTabs.value).toEqual([])
    await live('working')
    expect(store.activeTabs.value).toEqual([])
    expect(count()).toBe(1)
    await live('idle')
    await live('working')
    expect(count()).toBe(2)
    expect(store.activeTab.value).toBe(draft)
  })

  it('resubscribes a parked logical tab by the fresh live handle without reopening it', async () => {
    const {store, sock, reply, pending} = await routeSetup()
    const tab = store.activeTab.value!
    const viewport = store.sessionViewport(tab)
    viewport.following = false
    tab.draft = 'later'
    const draft = store.newDraft()
    expect(store.sessionViewport(draft).following).toBe(true)
    await flush()
    store.sweep(Date.now() + store.IDLE_KEEP_MS + 1)
    expect(tab.phase).toBe('parked')
    sock().event('sessions.live', {sessions:[{logicalId:'L',session:'fresh',status:'working'}]})
    await flush()
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'fresh' })
    await reply(Methods.SessionSubscribe,snapshot('fresh',1,[],{ logicalId:'L', status:'working', busy:true }))
    expect(store.activeTabs.value).toEqual([tab])
    expect(store.activeTab.value).toBe(draft)
    expect(tab.draft).toBe('later')
    expect(tab.phase).toBe('ready')
    expect(store.sessionViewport(tab)).toBe(viewport)
    expect(viewport.following).toBe(false)
    store.sweep(Date.now() + 2 * store.IDLE_KEEP_MS)
    expect(tab.phase).toBe('ready')
  })

  it('turns a draft into a session strictly in order: new → subscribe → submit', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.activeTab.value!
    expect(store.isDraft(tab)).toBe(true)
    store.setDraft(tab.id, 'hello')
    await declareModels(tab)
    const order = () => sock().methods().filter(m => m.startsWith('session.') || m === Methods.ModelsPreview)
    expect(order()).toEqual([])
    const sent = store.send(tab.id, 'hello')
    expect(order()).toEqual([Methods.SessionNew])
    await flush()
    expect(tab.pending).toBe('hello')
    expect(tab.draft).toBe('')
    expect(order()).toEqual([Methods.SessionNew])
    const created = await reply(Methods.SessionNew, { session: { session: 'h1', logicalId: 'L', cwd: '/home/u/proj' } })
    expect(created.params).toMatchObject({ routeId: 'r', creationId: expect.any(String), cwd: '/home/u/proj' })
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe])
    await reply(Methods.SessionSubscribe, snapshot('h1', 1, [], routedMeta))
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe, Methods.SessionSubmit])
    const operationId = tab.receipt!.operationId
    expect(sock().request(Methods.SessionSubmit)!.params).toMatchObject({ session: 'h1', text: 'hello', routeId: 'r', operationId })
    expect(operationId).not.toEqual((created.params as { creationId: string }).creationId)
    await reply(Methods.SessionSubmit, { operationId, logicalId: 'L', state: 'completed' })
    await expect(sent).resolves.toBe(true)
    expect(store.getTab(tab.id)!.sending).toBe(false)
    expect(store.getTab(tab.id)!.pending).toBe('')
  })


  it('holds the draft until an unsent receipt after disconnect and never resends', async () => {
    const { store, sock, reply, sockets, tab, submitId } = await routeSetup()
    const sent = store.send(tab.id, 'do it')
    await flush()
    const operationId = submitId()
    expect(sock().request(Methods.SessionSubmit)?.params).toMatchObject({ operationId, text: 'do it' })
    sock().drop()
    await flush(10)
    const t = store.getTab(tab.id)!
    expect(await sent).toBe(false)
    expect(t.draft).toBe('')
    expect((await import('@/stores/queuedInput')).queuedIds('L')).toEqual([operationId])
    expect(t.pending).toBe('')
    expect(t.sending).toBe(false)
    // Reconcile by operation ID and reopen the viewed logical session.
    await vi.advanceTimersByTimeAsync(300)
    expect(sockets).toHaveLength(2)
    const s2 = sockets[sockets.length - 1]
    s2.open()
    s2.reply(s2.request(Methods.DaemonInfo)!.id!, info())
    await flush(10)
    expect(s2.request(Methods.OperationsGet)?.params).toEqual({ operationId })
    expect(s2.request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'L' })
    await reply(Methods.OperationsGet, { operationId, logicalId: 'L', state: 'interrupted_unsent' })
    expect(t.draft).toBe('do it')
    await reply(Methods.SessionOpen, { session: { session: 'h4', logicalId: 'L' } })
    expect(s2.request(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h4' })
    await reply(Methods.SessionSubscribe, snapshot('h4', 2, [], routedMeta))
    expect(t.draft).toBe('do it')
    expect(s2.methods()).not.toContain(Methods.SessionSubmit)
  })

  it('after a daemon restart reloads the viewed session by logical ID, parks the others and moves unsaved text to New session', async () => {
    const { store, sock, reply, sockets, ui } = await setup()
    const saved = store.openSession({ session: 'h5' })!
    await reply(Methods.SessionSubscribe, snapshot('h5', 1, items('a'), { logicalId: 'A', file: '/s/one.jsonl' }))
    expect(store.getTab(saved.id)!.file).toBe('/s/one.jsonl')
    const other = store.openSession({ session: 'h12' })!
    await reply(Methods.SessionSubscribe, snapshot('h12', 1, items('b'), { logicalId: 'B', file: '/s/other.jsonl' }))
    const fresh = store.openSession({ session: 'h6' })!
    await reply(Methods.SessionSubscribe, snapshot('h6', 1, []))
    store.setDraft(fresh.id, 'unsent')
    store.activate(saved.id)
    sock().drop()
    await flush()
    await vi.advanceTimersByTimeAsync(300)
    expect(sockets).toHaveLength(2)
    const s2 = sockets[sockets.length - 1]
    s2.open()
    s2.reply(s2.request(Methods.DaemonInfo)!.id!, info({ pid: 200, startedAt: 2000 }))
    await flush(10)
    // Only the viewed session is reloaded; the other saved one waits, parked.
    expect(s2.sent.filter((f) => f.method === Methods.SessionOpen).map((f) => f.params)).toEqual([{ logicalId: 'A' }])
    expect(store.getTab(other.id)!.phase).toBe('parked')
    // The never-saved session is gone; its text is in the project's New session.
    expect(store.getTab(fresh.id)).toBeUndefined()
    expect(store.sessions.tabs.find((t) => store.isDraft(t))!.draft).toBe('unsent')
    expect(ui.ui.toasts.some((t) => /restarted|重启/.test(t.text))).toBe(true)
    // Viewing the parked one reopens it by logical ID.
    store.activate(other.id)
    await flush()
    expect(s2.sent.filter((f) => f.method === Methods.SessionOpen).map((f) => f.params)).toContainEqual({ logicalId: 'B' })
  })

  it.each(['opening', 'sync-failed'])('keeps input on a file-only fork instead of starting a session while %s', async phase => {
    const { store, sock, fail } = await setup()
    const tab = store.openSession({ file: '/s/fork.jsonl', cwd: '/p' })!
    if (phase === 'sync-failed') await fail(Methods.SessionOpen, 'unavailable')
    expect(tab.phase).toBe(phase)
    store.setDraft(tab.id, 'for the fork')
    const before = sock().sent.length
    const sent = store.send(tab.id, tab.draft)
    await flush()
    expect(sock().methods().slice(before)).toEqual([])
    expect(await sent).toBe(false)
    expect(store.isDraft(tab)).toBe(false)
    expect(tab.draft).toBe('for the fork')
  })

  it.each(['retry', 'reconnect'])('resumes a file-only fork on %s until it has a logical ID', async mode => {
    const { store, sock, reply, fail, pending } = await setup()
    const file = '/s/fork.jsonl'
    const tab = store.openSession({ file, cwd: '/p' })!
    store.setDraft(tab.id, 'unsent')
    await fail(Methods.SessionOpen, mode === 'retry' ? 'unavailable' : 'unknown')
    expect(tab.phase).toBe('sync-failed')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    if (mode === 'retry') void store.resubscribe(tab)
    else {
      sock().drop()
      await vi.advanceTimersByTimeAsync(300)
      sock().open()
      await reply(Methods.DaemonInfo, info())
    }
    expect(pending(Methods.SessionOpen)?.params).toEqual({ file })
    await reply(Methods.SessionOpen, { session: { session: 'h', logicalId: 'fork', file, cwd: '/p' } })
    expect(pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h' })
    expect([tab.logicalId, tab.draft]).toEqual(['fork', 'unsent'])
  })

  it('does not retry a file-only fork on a different daemon', async () => {
    const { store, sock, connection, fail } = await setup()
    const tab = store.openSession({ file: '/s/fork.jsonl' })!
    await fail(Methods.SessionOpen, 'unavailable')
    await startTestDaemon(connection, sock, {}, 'ws://127.0.0.1:8766/ws')
    void store.resubscribe(tab)
    await flush()
    expect(sock().methods()).not.toContain(Methods.SessionOpen)
  })

  it('reopens a file selection by logical ID when the handle is gone', async () => {
    const { store, sock, reply, fail } = await setup()
    const tab = store.openSession({ file: '/s/two.jsonl' })!
    expect(sock().request(Methods.SessionOpen)!.params).toEqual({ file: '/s/two.jsonl' })
    await reply(Methods.SessionOpen, { session: { session: 'h7', logicalId: 'L', file: '/s/two.jsonl', cwd: '/w' } })
    await fail(Methods.SessionSubscribe, 'not_found')
    expect(sock().sent.filter(f => f.method === Methods.SessionOpen).map(f => f.params))
      .toEqual([{ file: '/s/two.jsonl' }, { logicalId: 'L' }])
    expect(store.getTab(tab.id)!.cwd).toBe('/w')
  })

  it('submits a staged route and thinking atomically and keeps the local choice', async () => {
    const { store, sock, tab, reply, submitId, pending } = await routeSetup({})
    const { chooseRoute } = await import('@/stores/routes')
    await declareModels(tab, [route, { ...route, routeId: 'other' }])
    expect(chooseRoute(tab, { ...route, routeId: 'other' }, 'high')).toBe(true)
    const sent = store.send(tab.id, 'go')
    await flush()
    expect(pending(Methods.SessionSubmit)?.params).toEqual({
      session: 'h', operationId: submitId(), intent: 'next', text: 'go',
      routeId: 'other', thinking: 'high',
    })
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'completed' })
    await expect(sent).resolves.toBe(true)
    expect(tab.staged).toEqual({ routeId: 'other', thinking: 'high' })
    expect(sock().methods().filter(m => m.startsWith('session.'))).toEqual([Methods.SessionSubscribe, Methods.SessionSubmit])
  })

  it('keeps the draft when another client posts while imported models are loading', async () => {
    const { store, tab, sock, fail, pending } = await routeSetup({
      phase: 'cold', source: 'cx', activeRoute: undefined, model: { provider: 'test', id: 'm2' },
    }, { cached: false })
    const { loadPreview } = await import('@/stores/modelPreviews')
    const loading = loadPreview(tab)
    const sent = store.send(tab.id, 'same text')
    expect(await sent).toBe(false)
    expect(tab.receipt).toBeUndefined()
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 0, items: [{ id: 'u', role: 'user', text: 'same text' }] } })
    await fail(Methods.SessionModels, 'busy')
    await loading
    expect(sock().methods().filter(m => m === Methods.SessionModels)).toHaveLength(1)
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
    expect(tab.draft).toBe('same text')
  })

  it('restores an interrupted submission despite other users, deferred items and prepended history', async () => {
    const { store, sock, reply } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, items('previous'), routedMeta), itemBase: 1 })
    await declareModels(tab)
    const sent = store.send(tab.id, 'my text')
    store.setDraft(tab.id, 'new edits')
    const page = loadOlder(tab)
    await reply(Methods.SessionHistory, { revision: 1, itemBase: 0, items: [{ id: 'old', role: 'user', text: 'my text' }] })
    expect(await page).toBe(true)
    expect(tab.firstEcho?.text).toBe('my text')
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 2, items: [
      { id: 'u', role: 'user', text: 'someone else' },
      { id: 'stub', role: 'user', deferredBytes: 100, text: 'my text' },
    ] } })
    const { queuedIds } = await import('@/stores/queuedInput')
    const operationId = tab.receipt!.operationId
    expect(queuedIds('L')).toEqual([operationId])
    expect(tab.draft).toBe('new edits')
    sock().event('session.operationChanged', { operationId, logicalId: 'L', state: 'interrupted_unsent' })
    sock().drop()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('my text\nnew edits')
    expect(sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it.each([true, false])('settles a chunked attachment by receipt, not caption or content (match: %s)', async match => {
    const { store, tab, sock, reply, submitId } = await routeSetup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const { queuedIds, returned } = await import('@/stores/queuedInput')
    const image = { mimeType: 'image/png', data: 'AAAA'.repeat(18000) }
    const onSubmit = vi.fn()
    const sent = store.send(tab.id, 'look', { images: [image], onSubmit })
    store.setDraft(tab.id, 'new edits')
    const json = JSON.stringify({ id: 'u', role: 'user', text: 'look [image1]', images: [match ? image : { ...image, data: 'BBBB' + image.data }] })
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 0, items: [
      { id: 'u', role: 'user', deferredBytes: json.length },
    ] } })
    const read = loadDeferred(tab, 0)
    await reply(Methods.SessionItemChunk, { revision: 2, data: btoa(json.slice(0, 32768)), next: 32768, done: false })
    const operationId = submitId()
    expect(queuedIds('L')).toEqual([operationId])
    expect(tab.draft).toBe('new edits')
    await reply(Methods.SessionItemChunk, { revision: 2, data: btoa(json.slice(32768)), next: json.length, done: true })
    expect(await read).toBe(true)
    expect(tab.snapshot!.items[0].images).toEqual(JSON.parse(json).images)
    expect(queuedIds('L')).toEqual([operationId])
    sock().event('session.operationChanged', { operationId, logicalId: 'L', state: match ? 'completed' : 'interrupted_unsent' })
    expect(queuedIds('L')).toEqual([])
    sock().drop()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe(match ? 'new edits' : 'look\nnew edits')
    expect(returned[tab.id]).toEqual(match ? undefined : [image])
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('keeps Pi image markers and identical captions separate from the submitted operation', async () => {
    const { store, tab, sock, submitId } = await routeSetup()
    const { queuedIds } = await import('@/stores/queuedInput')
    const img = { mimeType: 'image/png', data: 'AAAA' }
    const sent = store.send(tab.id, '  look  ', { images: [img] })
    const post = (start: number, data: string) => sock().event('session.patch', {
      session: 'h', revision: start + 2, items: { start, items: [
        { id: 'u' + start, role: 'user', text: 'look [image1]', images: [{ ...img, data }] },
      ] },
    })
    post(0, 'BBBB')
    sock().event('session.operationChanged', { operationId: 'other', logicalId: 'L', state: 'completed' })
    const operationId = submitId()
    expect(queuedIds('L')).toEqual([operationId])
    expect(sock().request(Methods.SessionSubmit)?.params).toMatchObject({ text: '  look  ', images: [img] })
    post(1, img.data)
    expect(queuedIds('L')).toEqual([operationId])
    sock().event('session.operationChanged', { operationId, logicalId: 'L', state: 'completed' })
    expect(queuedIds('L')).toEqual([])
    sock().drop()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('')
  })

  it('drops the pending bubble once the transcript has the message, before the reply', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h11' })!
    await reply(Methods.SessionSubscribe, snapshot('h11', 1, [{ id: 'u0', role: 'user', text: 'old' }], routedMeta))
    await declareModels(tab)
    const sent = store.send(tab.id, 'new')
    await flush()
    expect(store.getTab(tab.id)!.firstEcho?.text).toBe('new')
    sock().event('session.patch', { session: 'h11', revision: 2, items: { start: 1, items: [{ id: 'u1', role: 'user', text: 'new' }] } })
    await flush()
    const t = store.getTab(tab.id)!
    expect(t.firstEcho).toBeUndefined()
    expect(t.pending).toBe('')
    expect(t.sending).toBe(true) // still waiting for the reply
    await reply(Methods.SessionSubmit, { operationId: tab.receipt!.operationId, logicalId: 'L', state: 'completed' })
    await expect(sent).resolves.toBe(true)
  })

  it('does not restore a draft that already reached the transcript when the reply is lost', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h12' })!
    await reply(Methods.SessionSubscribe, snapshot('h12', 1, [], routedMeta))
    await declareModels(tab)
    void store.send(tab.id, 'once')
    await flush()
    sock().event('session.patch', { session: 'h12', revision: 2, items: { start: 0, items: [{ id: 'u1', role: 'user', text: 'once' }] } })
    sock().event('session.operationChanged', { operationId: tab.receipt!.operationId, logicalId: 'L', state: 'accepted' })
    await flush()
    expect((await import('@/stores/queuedInput')).queuedIds('L')).toEqual([])
    sock().drop()
    await flush(10)
    const t = store.getTab(tab.id)!
    expect(t.draft).toBe('')
    expect(t.sending).toBe(false)
  })

  it('keeps one tab per session', async () => {
    const { store, reply } = await setup()
    const a = store.openSession({ session: 'h9' })!
    await reply(Methods.SessionSubscribe, snapshot('h9', 1, []))
    const b = store.openSession({ session: 'h9' })!
    expect(b.id).toBe(a.id)
  })
})

describe('background subscriptions (no tabs to close)', () => {
  it('releases an idle session IDLE_KEEP_MS after it was left, keeps its draft, and reloads it when viewed again', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h20')
    store.setDraft(tab.id, 'half written')
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 10_000)
    expect(unsubscribed(sock())).toEqual([])
    await vi.advanceTimersByTimeAsync(20_000)
    expect(unsubscribed(sock())).toEqual(['h20'])
    const parked = store.getTab(tab.id)!
    expect(parked.phase).toBe('parked')
    expect(parked.session).toBe('')
    expect(parked.draft).toBe('half written')
    store.activate(tab.id)
    await flush()
    expect(sock().request(Methods.SessionOpen)!.params).toEqual({ logicalId: tab.logicalId })
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('keeps running and waiting sessions; the idle clock starts when the run ends', async () => {
    const env = await setup()
    const { store, sock } = env
    const run = await view(env, 'h21', { busy: true, working: { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } })
    const ask = await view(env, 'h22', { dialogs: [{ id: 'd1', method: 'confirm', title: 'Sure?' }] })
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 3)
    expect(unsubscribed(sock())).toEqual([])
    // The run ends while viewed elsewhere: marked unread, then kept IDLE_KEEP_MS more.
    sock().event('session.patch', { session: 'h21', revision: 2, meta: { busy: false, working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await flush()
    expect(store.getTab(run.id)!.unread).toBe(true)
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 10_000)
    expect(unsubscribed(sock())).toEqual([])
    await vi.advanceTimersByTimeAsync(20_000)
    expect(unsubscribed(sock())).toEqual(['h21'])
    expect(store.getTab(ask.id)!.phase).toBe('ready')
    expect(store.getTab(run.id)!.unread).toBe(true) // still marked until viewed
    store.activate(run.id)
    expect(store.getTab(run.id)!.unread).toBe(false)
  })

  it('marks a session that starts waiting for an answer while viewed elsewhere', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h23')
    store.newDraft()
    sock().event('session.patch', { session: 'h23', revision: 2, meta: { dialogs: [{ id: 'd1', method: 'confirm', title: 'Sure?' }] } })
    await flush()
    expect(store.getTab(tab.id)!.unread).toBe(true)
  })

  it('viewing a session again before IDLE_KEEP_MS keeps it subscribed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h24')
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 60_000)
    store.activate(tab.id)
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 2)
    expect(unsubscribed(sock())).toEqual([])
    expect(store.getTab(tab.id)!.phase).toBe('ready')
  })

  it('keeps at most MAX_BACKGROUND loaded sessions: the idle one left longest ago goes first', async () => {
    const env = await setup()
    const { store, sock } = env
    const run = await view(env, 'h-run', { busy: true })
    const first = await view(env, 'first')
    await view(env, 'oldest')
    store.activate(first.id) // Leave order now differs from creation order.
    vi.advanceTimersByTime(1)
    for (let i = 2; i < store.MAX_BACKGROUND; i++) await view(env, 'h-' + i)
    expect(unsubscribed(sock())).toEqual([])
    await view(env, 'extra')
    expect(unsubscribed(sock())).toEqual(['oldest'])
    expect(store.getTab(run.id)!.phase).toBe('ready')
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('stops checking while disconnected', async () => {
    const env = await setup()
    const { store, sock } = env
    await view(env, 'h25')
    store.newDraft()
    const first = sock()
    first.drop()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 2)
    expect(unsubscribed(first)).toEqual([])
  })

  it('deleting the viewed session shows the New session; nothing is ever closed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h26')
    store.setDraft(tab.id, 'gone with it')
    store.forgetSession({ file: '/s/h26.jsonl' })
    expect(store.getTab(tab.id)).toBeUndefined()
    expect(store.isDraft(store.activeTab.value)).toBe(true)
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('has one New session per daemon that keeps its text, and a clean one after the first send', async () => {
    const env = await setup()
    const { store, reply } = env
    const draft = store.activeTab.value!
    store.setDraft(draft.id, 'plan')
    await view(env, 'h27')
    expect(store.newDraft().id).toBe(draft.id)
    expect(store.activeTab.value!.draft).toBe('plan')
    await declareModels(draft)
    const sent = store.send(draft.id, 'plan')
    await flush()
    await reply(Methods.SessionNew, { session: { session: 'h28', logicalId: 'L', cwd: '/home/u/proj' } })
    await reply(Methods.SessionSubscribe, snapshot('h28', 1, [], routedMeta))
    await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    const fresh = store.newDraft()
    expect(fresh.id).not.toBe(draft.id)
    expect(fresh.draft).toBe('')
    expect(store.sessions.tabs.filter((t) => store.isDraft(t))).toHaveLength(1)
  })
})

describe('the Active list', () => {
  it('lists each viewed or created session once, newest first; New session drafts are not listed', async () => {
    const env = await setup()
    const { store, reply } = env
    const draft = store.activeTab.value!
    expect(store.activeTabs.value).toEqual([])
    const a = await view(env, 'h40')
    const b = await view(env, 'h41')
    store.openSession({ session: 'h40' }) // viewed again: not moved, not repeated
    store.newDraft()
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([b.id, a.id])
    // The New session joins with its first send.
    await declareModels(draft)
    const sent = store.send(draft.id, 'hello')
    await flush()
    await reply(Methods.SessionNew, { session: { session: 'h42', logicalId: 'L', cwd: '/home/u/proj' } })
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([draft.id, b.id, a.id])
    await reply(Methods.SessionSubscribe, snapshot('h42', 1, [], routedMeta))
    await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    expect(store.activeTabs.value.map((t) => t.session)).toEqual(['h42', 'h41', 'h40'])
  })

  it('closing unsubscribes only, keeps the draft by logical ID, and shows the next, the previous, then Home', async () => {
    const env = await setup()
    const { store, sock } = env
    const a = await view(env, 'h43')
    const b = await view(env, 'h44')
    const c = await view(env, 'h45')
    store.setDraft(b.id, 'keep me')
    store.activate(b.id)
    store.closeSession(b.id)
    expect(store.activeTab.value!.id).toBe(a.id) // the next one
    expect(store.getTab(b.id)).toBeUndefined()
    expect(unsubscribed(sock())).toEqual(['h44'])
    store.closeSession(a.id)
    expect(store.activeTab.value!.id).toBe(c.id) // no next: the previous one
    store.closeSession(c.id)
    expect(store.activeTab.value).toBeNull() // the list is empty
    expect(store.activeTabs.value).toEqual([])
    expect(unsubscribed(sock())).toEqual(['h44', 'h43', 'h45'])
    expect(sock().methods()).not.toContain(Methods.SessionClose)
    // Closing a background one leaves the viewed session alone.
    const d = await view(env, 'h46')
    const e = await view(env, 'h47')
    store.closeSession(d.id)
    expect(store.activeTab.value!.id).toBe(e.id)
    // The draft of a closed session comes back when it is viewed again.
    const again = store.openSession({ logicalId: b.logicalId })!
    expect(again.draft).toBe('keep me')
  })

  it('a session released in the background stays on the list until closed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h48')
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS + 10_000)
    expect(unsubscribed(sock())).toEqual(['h48'])
    expect(store.getTab(tab.id)!.phase).toBe('parked')
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([tab.id])
    store.closeSession(tab.id)
    expect(store.activeTabs.value).toEqual([])
    expect(unsubscribed(sock())).toEqual(['h48']) // nothing more to release
  })
})

