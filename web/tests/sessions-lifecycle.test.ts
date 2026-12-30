import { describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { flush, info, items, snapshot, startTestDaemon } from './helpers'
import { setup, route, routedMeta, declareModels, routeSetup } from './sessions-helpers'

describe('guarded session stop', () => {
  const running = { logicalId: 'L', operationId: 'run', state: 'accepted' }
  const unknown = { ...running, operationId: 'other', state: 'unknown' }
  it('sends the observed epoch and unique accepted or send_attempting operation only on routed abort', async () => {
    const previous = {...running, operationId: 'old', reason: 'terminal_unknown'}
    const {store, tab, pending, reply} = await routeSetup({bindingEpoch: 0, pendingOperations: [running, unknown, previous]})
    tab.receipt = running // duplicate evidence for the same run
    const abort = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 0, operation: 'run'})
    await reply(Methods.SessionAbort, {}); await abort

    const attempting = { logicalId: 'L', operationId: 'req-run', state: 'send_attempting' }
    const req = await routeSetup({bindingEpoch: 3, pendingOperations: [attempting, unknown, previous]})
    const abortReq = req.store.abort(req.tab.id)
    expect(req.pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 3, operation: 'req-run'})
    await req.reply(Methods.SessionAbort, {}); await abortReq

    const activeSend = { logicalId: 'L', operationId: 'activeSend-1', state: 'send_attempting' }
    const st = await routeSetup({bindingEpoch: 4, pendingOperations: [running, activeSend]})
    const stop = st.store.abort(st.tab.id)
    expect(st.pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 4, operation: 'run'})
    await st.reply(Methods.SessionAbort, {}); await stop
  })
  it('chooses an abort target only from current daemon evidence', async () => {
    const {store, tab, pending, reply, sock} = await routeSetup()
    let revision = 1
    for (const ops of [[], [running], [{...running, reason:'terminal_unknown'}], [running, {...running,operationId:'other'}]]) {
      sock().event('session.patch',{session:'h',revision:++revision,meta:{...tab.snapshot!.meta,pendingOperations:ops}})
      tab.receipt = running // stale local copy is not membership evidence
      const abort = store.abort(tab.id)
      expect(pending(Methods.SessionAbort)?.params).toEqual(ops.length === 1 && ops[0] === running ? {session: 'h', operation:'run'} : {session: 'h'})
      await reply(Methods.SessionAbort, {}); await abort
    }
  })
  it('guards the observed binding without inferring an operation from a local receipt', async () => {
    const {store, tab, pending, reply} = await routeSetup({bindingEpoch: 2})
    tab.receipt = running
    const abort = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 2})
    await reply(Methods.SessionAbort, {}); await abort
  })
  it.each(['stale_operation', 'stale_binding'])('handles an abort refused as %s without retry or draft/receipt changes', async (reason) => {
    const {store, tab, sock, fail, ui} = await routeSetup({bindingEpoch: 2, pendingOperations: [running, unknown]})
    store.setDraft(tab.id, 'unsent')
    const before = store.pendingOperations(tab)
    const done = store.abort(tab.id)
    const frames = sock().sent.length
    await fail(Methods.SessionAbort, 'unavailable', reason); await done
    expect(sock().sent).toHaveLength(frames)
    expect(tab.draft).toBe('unsent')
    expect(store.pendingOperations(tab)).toEqual(before)
    expect(ui.ui.toasts.at(-1)).toMatchObject({level: 'info', text: expect.stringMatching(/nothing was stopped|未停止任何内容/)})
  })
  const restoredToast = (title?: string) => ({
    level: 'info',
    title,
    text: expect.stringMatching(/restored to editor|放回输入框/),
  })
  it('restores sanitized stopped drafts into empty and non-empty editors while preserving attachments without submitting', async () => {
    const { store, tab, reply, count, ui } = await routeSetup({ bindingEpoch: 2, pendingOperations: [running] })
    const { updateImages, editorImages } = await import('@/stores/attachments')
    const image = { mimeType: 'image/png', data: 'AQID' }
    updateImages(tab, [image])
    const abortWith = async (body: { draft?: string }) => {
      const done = store.abort(tab.id)
      await reply(Methods.SessionAbort, body)
      await done
      expect(editorImages[tab.id]).toMatchObject([image])
      expect(count()).toBe(0)
    }

    for (const [initial, draft, expected] of [
      ['', '\u001b]0;title\u0007\u001b[31mfirst line\u001b[0m\u202e\n\tsecond\u0000', 'first line\n\tsecond'],
      ['existing follow-up', 'queued prompt', 'queued prompt\n\nexisting follow-up'],
    ] as const) {
      store.setDraft(tab.id, initial)
      const focus = ui.ui.inputFocus
      await abortWith({ draft })
      expect(tab.draft).toBe(expected)
      expect(ui.ui.inputFocus).toBe(focus + 1)
      expect(ui.ui.toasts.at(-1)).toMatchObject(restoredToast())
    }

    const toasts = ui.ui.toasts.length
    const focus = ui.ui.inputFocus
    for (const body of [{}, { draft: '' }, { draft: '   \n\t ' }, { draft: '\u001b[31m\u001b[0m\u0007' }]) {
      await abortWith(body)
      expect(tab.draft).toBe('queued prompt\n\nexisting follow-up')
      expect(ui.ui.toasts).toHaveLength(toasts)
      expect(ui.ui.inputFocus).toBe(focus)
    }
  })
  it('restores a stopped draft to the originating tab in the background without stealing focus', async () => {
    const { store, tab, reply, ui } = await routeSetup({ bindingEpoch: 2, indexName: 'Source Chat', title: 'Source Chat', pendingOperations: [running] })
    const done = store.abort(tab.id)
    const other = store.newDraft()
    store.setDraft(other.id, 'other draft')
    const focus = ui.ui.inputFocus
    await reply(Methods.SessionAbort, { draft: 'stopped on source' })
    await done
    expect(tab.draft).toBe('stopped on source')
    expect(other.draft).toBe('other draft')
    expect(store.activeTab.value).toBe(other)
    expect(ui.ui.inputFocus).toBe(focus)
    expect(ui.ui.toasts.at(-1)).toMatchObject(restoredToast('Source Chat'))
  })
  it.each(['binding', 'session', 'tab'] as const)('ignores a late abort draft when the %s becomes stale', async (stale) => {
    const { store, tab, sock, reply, ui } = await routeSetup({ bindingEpoch: 2, pendingOperations: [running] })
    store.setDraft(tab.id, 'keep')
    const done = store.abort(tab.id)
    if (stale === 'binding') {
      sock().event('session.patch', { session: 'h', revision: 2, meta: { ...tab.snapshot!.meta, bindingEpoch: 3 } })
    } else if (stale === 'session') {
      sock().event('session.closed', { session: 'h' })
      await reply(Methods.SessionOpen, { session: { session: 'h2', logicalId: 'L' } })
      await reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { logicalId: 'L', activeRoute: 'r', bindingEpoch: 2 }))
    } else {
      store.closeSession(tab.id)
    }
    const focus = ui.ui.inputFocus
    await reply(Methods.SessionAbort, { draft: 'late draft' })
    await done
    expect(tab.draft).toBe('keep')
    expect(ui.ui.toasts).toHaveLength(0)
    expect(ui.ui.inputFocus).toBe(focus)
    if (stale === 'tab') {
      expect(store.getTab(tab.id)).toBeUndefined()
      expect(store.activeTab.value?.draft).toBe('')
    }
  })
})

describe('session store', () => {
  async function historyTab(list = items('tail'), itemBase = 1, revision = 1) {
    const env = await setup()
    const history = await import('@/stores/sessionHistory')
    const tab = env.store.openSession({ session: 'h' })!
    await env.reply(Methods.SessionSubscribe, { ...snapshot('h', revision, list), itemBase })
    const patch = () => env.sock().event('session.patch', { session: 'h', revision: tab.snapshot!.revision + 1 })
    return { ...env, ...history, tab, patch }
  }

  it('follows only visible work and waits, reusing views on reconnect but not across daemons', async () => {
    const remote = { session: 'a', logicalId: 'A', file: '/x/a', cwd: '/x', status: 'waiting' }
    const local = { session: 'b', logicalId: 'B', cwd: '/p', status: 'working' }
    const { store, connection, sock } = await setup({}, false, [remote, { ...remote, session: 'alias' }, local,
      { session: 'i', status: 'idle' }, { session: 'hidden', status: 'working', hidden: true }])
    const handles = () => store.sessions.tabs.filter(t => !store.isDraft(t)).map(t => t.session)
    expect(handles()).toEqual(['a', 'b'])
    const waiting = store.tabByLogicalId('A')!
    expect(waiting.cwd).toBe('/x')
    expect(sock().sent.filter(f => f.method === Methods.SessionSubscribe).map(f => f.params)).toEqual([
      { session: 'a', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true }, { session: 'b', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true },
    ])
    const draft = store.activeTab.value!
    expect(store.isDraft(draft)).toBe(true)
    const reconnect = async (url: string) => {
      await startTestDaemon(connection, sock, {}, url)
      sock().event('sessions.live', { sessions: [remote] })
      await flush()
    }
    await reconnect('ws://127.0.0.1:8765/ws')
    expect(handles()).toEqual(['a', 'b'])
    expect(store.tabByLogicalId('A')).toBe(waiting)
    expect(store.activeTab.value!.id).toBe(draft.id)
    await reconnect('ws://127.0.0.1:8766/ws')
    expect(handles()).toEqual(['a'])
    expect(store.tabByLogicalId('A')).not.toBe(waiting)
    expect(store.sharedDraft.value).toMatchObject({ draft: '' })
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

  it('follows new questions without duplicating subscriptions or stealing focus', async () => {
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
    await live('waiting')
    expect(store.tabLive(tab)?.status).toBe('waiting')
    await live('waiting')
    expect(store.sessions.tabs.filter(t => t.logicalId === 'L')).toEqual([tab])
    expect(count()).toBe(1)
    expect(store.activeTab.value).toBe(draft)
    await live('idle')
    await live('working')
    expect(store.tabLive(tab)?.status).toBe('working')
    expect(count()).toBe(1)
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
    expect(store.sessions.tabs.filter(t => !store.isDraft(t))).toEqual([tab])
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
    expect(created.params).toEqual({ routeId: 'r', cwd: '/home/u/proj', thinking: 'high' })
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe])
    await reply(Methods.SessionSubscribe, snapshot('h1', 1, [], routedMeta))
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe, Methods.SessionSubmit])
    const operationId = tab.receipt!.operationId
    expect(sock().request(Methods.SessionSubmit)!.params).toMatchObject({ session: 'h1', text: 'hello', routeId: 'r', operationId })
    await reply(Methods.SessionSubmit, { operationId, logicalId: 'L', state: 'completed' })
    await expect(sent).resolves.toBe(true)
    expect(store.getTab(tab.id)!.sending).toBe(false)
    expect(store.getTab(tab.id)!.pending).toBe('')
  })

  it('subscribes to a bounded window, loads one adjacent page on request, and resubscribes on reset', async () => {
    const { store, sock, reply, pending } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const sub = await reply(Methods.SessionSubscribe, { ...snapshot('h', 2, items('c')), itemBase: 2 })
    expect(sub.params).toEqual({ session: 'h', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true })
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    const page = loadOlder(tab)
    expect(await loadOlder(tab)).toBe(false)
    expect((await reply(Methods.SessionHistory, { revision: 2, itemBase: 1, items: items('b') })).params).toEqual({ session: 'h', before: 2, revision: 2, maxBytes: 262144 })
    expect(await page).toBe(true)
    expect(tab.snapshot?.items.map(i => i.id)).toEqual(['b', 'c'])
    sock().event('session.patch', { session: 'h', revision: 3, deltas: [{ index: 2, id: 'c', text: '!' }] })
    expect(tab.snapshot?.items[1].text).toBe('c!')
    sock().event('session.patch', { session: 'h', revision: 4, windowReset: true })
    expect(pending(Methods.SessionSubscribe)?.params).toEqual({ session: 'h', maxBytes: 65536, lazyToolDetails: true, toolDisplay: true })
    // The entire transcript fits in this window, so itemBase is omitted.
    await reply(Methods.SessionSubscribe, snapshot('h', 4, items('a', 'b', 'c')))
    expect(await loadOlder(tab)).toBe(false)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
  })

  it('prefetches a larger contiguous history page and keeps absolute patch indices', async () => {
    const { reply, pending, sock, historyViewport, tab } = await historyTab(items('tail'), 300, 3)
    historyViewport(tab, [], true)
    await vi.advanceTimersByTimeAsync(350)
    expect(pending(Methods.SessionHistory)?.params).toEqual({ session: 'h', before: 300, revision: 3, maxBytes: 262144 })
    const older = items(...Array.from({length: 256}, (_, i) => String(i + 44)))
    await reply(Methods.SessionHistory, { revision: 3, itemBase: 44, items: older })
    expect(tab.snapshot?.items.map(i => i.id)).toEqual([...older.map(i => i.id), 'tail'])
    sock().event('session.patch', { session: 'h', revision: 4, deltas: [{ index: 300, id: 'tail', text: '!' }] })
    await flush()
    expect(tab.snapshot?.items[256].text).toBe('tail!')
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
  })

  it('loads earlier history at the top during continuous patches without starting nearby chunks', async () => {
    const stub = { id: 'stub', role: 'user', deferredBytes: 100 }
    const { reply, pending, sock, historyViewport, tab } = await historyTab([stub, ...items('tail')], 2)
    const patch = () => sock().event('session.patch', {
      session: 'h', revision: tab.snapshot!.revision + 1, deltas: [{ index: 3, id: 'tail', text: '!' }],
    })
    const waitForPage = async () => {
      historyViewport(tab, [2], true)
      for (let i = 0; i < 25 && !pending(Methods.SessionHistory); i++) {
        patch()
        await vi.advanceTimersByTimeAsync(40)
        historyViewport(tab, [2], true)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 2, revision })
      expect(pending(Methods.SessionItemChunk)).toBeUndefined()
      return revision
    }
    const stale = await waitForPage()
    patch()
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock().methods().filter(m => m === Methods.SessionHistory)).toHaveLength(1)
    await reply(Methods.SessionHistory, { revision: stale, itemBase: 1, items: items('stale') })
    expect(tab.snapshot!.itemBase).toBe(2)
    const revision = await waitForPage()
    await reply(Methods.SessionHistory, { revision, itemBase: 1, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'stub', 'tail'])
    expect(tab.snapshot!.items[2].text).toBe('tail' + '!'.repeat(revision - 1))
  })

  it('pauses stale page probes without exhausting retries and resumes when patches stop', async () => {
    const { reply, pending, historyViewport, historyFailed, tab, patch } = await historyTab()
    historyViewport(tab, [], true)
    for (let i = 0; i < 4; i++) {
      for (let j = 0; j < 7; j++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
      patch()
      await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('stale') })
      expect(tab.snapshot!.itemBase).toBe(1)
      expect(historyFailed(tab)).toBe(false)
    }
    for (let i = 0; i < 10; i++) {
      patch()
      await vi.advanceTimersByTimeAsync(100)
    }
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(350)
    const revision = tab.snapshot!.revision
    expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
    await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'tail'])
  })

  it('bounds quiet page reads overtaken by patches every 500 ms', async () => {
    const { reply, pending, sock, historyViewport, historyFailed, tab } = await historyTab()
    historyViewport(tab, [], true)
    for (let revision = 1; revision <= 20; revision++) {
      await vi.advanceTimersByTimeAsync(500)
      sock().event('session.patch', { session: 'h', revision: revision + 1 })
      if (pending(Methods.SessionHistory)) {
        await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('stale') })
      }
      historyViewport(tab, [], true)
    }
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock().methods().filter(m => m === Methods.SessionHistory)).toHaveLength(4)
    expect(historyFailed(tab)).toBe(true)
    expect(tab.snapshot!.itemBase).toBe(1)
  })

  it('counts late probe conflicts across patches but not across tab switches', async () => {
    const { store, pending, fail, historyViewport, historyFailed, tab, patch } = await historyTab()
    for (let i = 0; i <= 4; i++) {
      historyViewport(tab, [], true)
      for (let j = 0; j < 7; j++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      expect(pending(Methods.SessionHistory)).toBeDefined()
      if (i === 0) {
        store.newDraft()
        store.activate(tab.id)
      } else patch()
      await fail(Methods.SessionHistory, 'conflict')
      expect(historyFailed(tab)).toBe(i === 4)
    }
  })

  it('renews exhausted page probes when a patch overtakes an explicit retry', async () => {
    const { reply, pending, fail, historyViewport, historyFailed, loadOlder, tab, patch } = await historyTab()
    historyViewport(tab, [], true)
    const waitForProbe = async () => {
      for (let i = 0; i < 7; i++) {
        patch()
        await vi.advanceTimersByTimeAsync(100)
      }
      const revision = tab.snapshot!.revision
      expect(pending(Methods.SessionHistory)?.params).toMatchObject({ before: 1, revision })
      return revision
    }
    for (let i = 0; i < 4; i++) {
      await waitForProbe()
      await fail(Methods.SessionHistory, 'conflict')
    }
    expect(historyFailed(tab)).toBe(true)
    const stale = tab.snapshot!.revision
    const retry = loadOlder(tab)
    patch()
    await reply(Methods.SessionHistory, { revision: stale, itemBase: 0, items: items('stale') })
    expect(await retry).toBe(false)
    expect(historyFailed(tab)).toBe(false)
    const revision = await waitForProbe()
    await vi.advanceTimersByTimeAsync(10)
    await reply(Methods.SessionHistory, { revision, itemBase: 0, items: items('older') })
    expect(tab.snapshot!.items.map(i => i.id)).toEqual(['older', 'tail'])
  })

  it('bounds history conflicts and waits for an explicit retry after failure', async () => {
    const { reply, pending, fail, historyViewport, historyFailed, loadOlder, tab } = await historyTab()
    historyViewport(tab, [], true)
    for (let i = 0; i < 4; i++) {
      await vi.advanceTimersByTimeAsync(350)
      await fail(Methods.SessionHistory, 'conflict')
    }
    expect(historyFailed(tab)).toBe(true)
    historyViewport(tab, [], true)
    await vi.advanceTimersByTimeAsync(2000)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    const retry = loadOlder(tab)
    await reply(Methods.SessionHistory, { revision: 1, itemBase: 0, items: items('older') })
    expect(await retry).toBe(true)
  })

  it('discards stale or noncontiguous pages without losing the loaded window', async () => {
    const { store, sock, reply } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, items('b')), itemBase: 2 })
    for (const mode of ['changed', 'left', 'gap']) {
      const rev = tab.snapshot!.revision
      const waiting = loadOlder(tab)
      if (mode === 'changed') sock().event('session.patch', { session: 'h', revision: rev + 1 })
      if (mode === 'left') { store.newDraft(); store.activate(tab.id) }
      await reply(Methods.SessionHistory, { revision: rev, itemBase: mode === 'gap' ? 0 : 1, items: items('a') })
      expect(await waiting).toBe(false)
      expect(tab.snapshot!.items.map(i => i.id)).toEqual(['b'])
    }
  })

  it('discards stale tool reads, decodes through done, and only caches a matching immutable prefix', async () => {
    const { store, sock, reply, pending } = await setup()
    const { loadToolDetails, toolContent } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const base = { id: 'r', role: 'tool', toolName: 'read', hasResult: true }
    const stub = { ...base, toolSummary: true, toolHint: 'file.txt' }
    const full = { ...base, arguments: { path: 'file.txt' }, text: '很大', images: [{ mimeType: 'image/png', data: 'YWJj' }] }
    const bytes = new TextEncoder().encode(JSON.stringify(full))
    const split = bytes.findIndex(b => b > 127) + 1
    const chunk = (revision: number, start: number, next: number) => ({
      revision, next, done: next === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(start, next))),
    })
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, [stub]), itemBase: 33 })
    const first = tab.snapshot!.items[0]
    const stale = loadToolDetails(tab, first)
    await reply(Methods.SessionItemChunk, chunk(1, 0, split))
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 33, items: [stub] } })
    await reply(Methods.SessionItemChunk, chunk(1, split, bytes.length))
    expect(await stale).toBe('failed')
    const second = tab.snapshot!.items[0]
    expect(toolContent(second)).toEqual(stub)
    const fresh = loadToolDetails(tab, second)
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 2, index: 33, offset: 0 })
    await reply(Methods.SessionItemChunk, chunk(2, 0, split))
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 2, index: 33, offset: split })
    await reply(Methods.SessionItemChunk, chunk(2, split, bytes.length))
    expect(await fresh).toBe('loaded')
    sock().event('session.patch', { session: 'h', revision: 3, items: { start: 34, items: items('tail') } })
    expect(toolContent(tab.snapshot!.items[0])).toEqual(full)
    sock().event('session.patch', { session: 'h', revision: 4, windowReset: true })
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 4, [stub]), itemBase: 33 })
    expect(toolContent(tab.snapshot!.items[0])).toEqual(stub)
  })

  it('reads an older deferred item on demand in ordered byte chunks (split UTF-8)', async () => {
    const { store, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const item = { id: 'a', role: 'assistant', text: '很大' }
    const bytes = new TextEncoder().encode(JSON.stringify(item))
    const stub = { id: item.id, role: item.role, deferredBytes: bytes.length }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 5, [stub, ...items('tail')]), itemBase: 9 })
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    const split = bytes.findIndex(b => b > 127) + 1
    const loading = loadDeferred(tab, 9)
    let offset = 0
    for (const end of [split, bytes.length]) {
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', index: 9, revision: 5, offset })
      await reply(Methods.SessionItemChunk, { revision: 5, next: end, done: end === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(offset, end))) })
      offset = end
    }
    expect(await loading).toBe(true)
    expect(tab.snapshot!.items).toEqual([item, ...items('tail')])
  })

  it.each(['automatic tail', 'manual older'])('restarts %s after a quiet revision, never mixing chunk bytes', async mode => {
    const { store, sock, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const item = { id: 'large', role: 'assistant', text: 'new'.repeat(35000) }
    const bytes = new TextEncoder().encode(JSON.stringify(item))
    const stub = { id: item.id, role: item.role, deferredBytes: bytes.length }
    const tail = mode === 'manual older' ? items('tail') : []
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 5, [stub, ...tail]), itemBase: 207 })
    if (tail.length) void loadDeferred(tab, 207)
    else {
      const { historyViewport } = await import('@/stores/sessionHistory')
      historyViewport(tab, [207], false)
      await vi.advanceTimersByTimeAsync(350)
    }
    expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 5, index: 207, offset: 0 })
    await reply(Methods.SessionItemChunk, { revision: 5, next: 32768, done: false, data: btoa('x'.repeat(32768)) })
    sock().event('session.patch', { session: 'h', revision: 6 })
    await reply(Methods.SessionItemChunk, { revision: 5, next: 65536, done: false, data: btoa('x'.repeat(32768)) })
    await vi.advanceTimersByTimeAsync(300)
    sock().event('session.patch', { session: 'h', revision: 7 })
    await vi.advanceTimersByTimeAsync(300)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(50)
    for (let offset = 0; offset < bytes.length; offset += 32768) {
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', revision: 7, index: 207, offset })
      const end = Math.min(offset + 32768, bytes.length)
      await reply(Methods.SessionItemChunk, { revision: 7, next: end, done: end === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(offset, end))) })
    }
    sock().event('session.patch', { session: 'h', revision: 8, items: { start: 208 + tail.length, items: items('next') } })
    expect(tab.snapshot!.items).toEqual([item, ...tail, ...items('next')])
  })

  it.each(['older', 'over limit', 'switch', 'close', 'disconnect', 'reset', 'replacement'])('does not auto-fetch a %s placeholder', async mode => {
    const { store, connection, sock, reply, pending } = await setup()
    const { historyViewport } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const stub = { id: 'big', role: 'assistant', deferredBytes: mode === 'over limit' ? 5 << 20 : 90000 }
    await reply(Methods.SessionSubscribe, snapshot('h', 1, mode === 'older' ? [stub, ...items('tail')] : [stub]))
    if (mode !== 'older' && mode !== 'over limit') historyViewport(tab, [0], false)
    if (mode === 'switch') store.newDraft()
    if (mode === 'disconnect') connection.disconnect()
    if (mode === 'close') store.closeSession(tab.id)
    if (mode === 'reset') sock().event('session.patch', { session: 'h', revision: 2, windowReset: true })
    if (mode === 'replacement') sock().event('session.patch', { session: 'h', revision: 2, items: { start: 0, items: items('other') } })
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    if (mode === 'over limit') {
      historyViewport(tab, [0], false)
      await vi.advanceTimersByTimeAsync(350)
      expect(pending(Methods.SessionItemChunk)).toBeTruthy()
      connection.disconnect()
    }
  })

  it('caps interrupted downloads but lets the reader explicitly try again', async () => {
    const { store, sock, reply, pending, connection } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [{ id: 'big', role: 'user', deferredBytes: 100000 }]))
    const { historyViewport, historyFailed } = await import('@/stores/sessionHistory')
    historyViewport(tab, [0], false)
    for (let revision = 1; revision <= 4; revision++) {
      await vi.advanceTimersByTimeAsync(350)
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', index: 0, revision, offset: 0 })
      sock().event('session.patch', { session: 'h', revision: revision + 1 })
      await reply(Methods.SessionItemChunk, { revision, data: 'YQ==', next: 1, done: false })
    }
    await vi.advanceTimersByTimeAsync(1000)
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    expect(historyFailed(tab, 0)).toBe(true)
    void loadDeferred(tab, 0)
    expect(pending(Methods.SessionItemChunk)).toBeTruthy()
    connection.disconnect()
  })

  it('stops an item download on disconnect or a wrong chunk offset, preserving the placeholder', async () => {
    const { store, connection, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const stub = { id: 'a', role: 'user', deferredBytes: 8 }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [stub]))
    const broken = loadDeferred(tab, 0)
    await reply(Methods.SessionItemChunk, { revision: 1, data: 'YQ==', next: 2, done: false })
    expect(await broken).toBe(false)
    const waiting = loadDeferred(tab, 0)
    expect(pending(Methods.SessionItemChunk)).toBeTruthy()
    connection.disconnect()
    expect(await waiting).toBe(false)
    expect(tab.snapshot!.items).toEqual([stub])
  })

  it('buffers patches that arrive while subscribing and applies the newer ones', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h2' })!
    expect(tab.phase).toBe('subscribing')
    sock().event('session.patch', { session: 'h2', revision: 5, deltas: [] }) // older: dropped
    sock().event('session.patch', { session: 'h2', revision: 6, items: { start: 1, items: items('b2') } })
    expect(store._bufferedPatches(tab.id).length).toBe(2)
    await reply(Methods.SessionSubscribe, snapshot('h2', 5, items('a', 'b')))
    const t = store.getTab(tab.id)!
    expect(t.phase).toBe('ready')
    expect(t.snapshot!.revision).toBe(6)
    expect(t.snapshot!.items.map((i) => i.id)).toEqual(['a', 'b2'])
  })

  it('applies patches in order and resubscribes on a gap', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h3' })!
    await reply(Methods.SessionSubscribe, snapshot('h3', 1, items('a')))
    sock().event('session.patch', { session: 'h3', revision: 2, deltas: [{ index: 0, id: 'a', text: '+' }] })
    expect(store.getTab(tab.id)!.snapshot!.items[0].text).toBe('a+')
    const before = sock().methods().filter((m) => m === Methods.SessionSubscribe).length
    sock().event('session.patch', { session: 'h3', revision: 4 })
    await flush()
    expect(sock().methods().filter((m) => m === Methods.SessionSubscribe).length).toBe(before + 1)
    expect(store.getTab(tab.id)!.snapshot!.revision).toBe(2) // unchanged until the new snapshot
  })

  it('shares an in-flight receipt lookup across reconnect, subscription and manual review', async () => {
    const { store, sock, reply, fail, tab, submitId, connection } = await routeSetup()
    const sent = store.send(tab.id, 'once')
    const operationId = submitId()
    const first = sock()
    first.drop()
    expect(await sent).toBe(false)
    connection.retryNow()
    const next = sock()
    next.open()
    next.reply(next.request(Methods.DaemonInfo)!.id!, info())
    await flush(10)
    const reads = () => next.sent.filter(f => f.method === Methods.OperationsGet).map(f => f.params)
    expect(reads()).toEqual([{ operationId }]) // usable before a subscription
    await reply(Methods.SessionOpen, { session: { session: 'h4', logicalId: 'L' } })
    await reply(Methods.SessionSubscribe, snapshot('h4', 2, [], routedMeta))
    expect(reads()).toEqual([{ operationId }])
    const manual = store.queryReceipt(tab, operationId)
    expect(reads()).toEqual([{ operationId }])
    await fail(Methods.OperationsGet, 'unavailable')
    await manual
    store.setDraft(tab.id, 'edited')
    const retry = store.queryReceipt(tab, operationId)
    expect(reads()).toEqual([{ operationId }, { operationId }])
    await reply(Methods.OperationsGet, { operationId, logicalId: 'L', notDelivered: true, state: 'failed' })
    await retry
    expect(tab.draft).toBe('once')
    expect(first.methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    expect(next.methods()).not.toContain(Methods.SessionSubmit)
  })

  it('keeps a newer receipt lookup in flight when an older connection finishes', async () => {
    const { store, tab, connection, reply, sock } = await routeSetup()
    const op = { operationId: 'check', logicalId: 'L' }
    const old = store.queryReceipt(tab, op.operationId)
    connection.connection.generation++
    const current = store.queryReceipt(tab, op.operationId)
    const reads = () => sock().methods().filter(m => m === Methods.OperationsGet)
    expect(reads()).toHaveLength(2)
    await reply(Methods.OperationsGet, { ...op, state: 'completed' })
    await old
    const again = store.queryReceipt(tab, op.operationId)
    expect(reads()).toHaveLength(2)
    await reply(Methods.OperationsGet, { ...op, state: 'accepted' })
    await Promise.all([current, again])
    expect(tab.operations?.get(op.operationId)?.state).toBe('accepted')
  })

  it('restores on disconnect and again on a definitive refusal without resending', async () => {
    const { store, sock, reply, sockets, tab, submitId, ui } = await routeSetup()
    const sent = store.send(tab.id, 'do it')
    await flush()
    const operationId = submitId()
    expect(sock().request(Methods.SessionSubmit)?.params).toMatchObject({ operationId, text: 'do it' })
    sock().drop()
    await flush(10)
    const t = store.getTab(tab.id)!
    expect(await sent).toBe(false)
    expect(t.draft).toBe('do it')
    expect(ui.ui.toasts.filter(n => /Delivery unknown|送达情况未知/.test(n.text))).toHaveLength(1)
    store.setDraft(t.id, 'edited while offline')
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([operationId])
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
    await reply(Methods.OperationsGet, { operationId, logicalId: 'L', notDelivered: true, state: 'interrupted_unsent' })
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
      session: 'h', operationId: submitId(), text: 'go',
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
    expect(store.displayEchoes(tab)).toMatchObject([{ text: 'my text' }])
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 2, items: [
      { id: 'u', role: 'user', text: 'someone else' },
      { id: 'stub', role: 'user', deferredBytes: 100, text: 'my text' },
    ] } })
    const { submissionIds } = await import('@/stores/submissions')
    const operationId = tab.receipt!.operationId
    expect(submissionIds('L')).toEqual([operationId])
    expect(tab.draft).toBe('new edits')
    sock().event('session.operationChanged', { operationId, logicalId: 'L', notDelivered: true, state: 'interrupted_unsent' })
    sock().drop()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('my text')
    expect(sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it.each([true, false])('settles a chunked attachment by receipt, not caption or content (match: %s)', async match => {
    const { store, tab, sock, reply, submitId } = await routeSetup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const { submissionIds } = await import('@/stores/submissions')
    const { editorImages } = await import('@/stores/attachments')
    const image = { mimeType: 'image/png', data: 'AAAA'.repeat(18000) }
    const sent = store.send(tab.id, 'look', { images: [image] })
    expect(editorImages[tab.id]).toEqual([])
    store.setDraft(tab.id, 'new edits')
    const json = JSON.stringify({ id: 'u', role: 'user', text: 'look [image1]', images: [match ? image : { ...image, data: 'BBBB' + image.data }] })
    sock().event('session.patch', { session: 'h', revision: 2, items: { start: 0, items: [
      { id: 'u', role: 'user', deferredBytes: json.length },
    ] } })
    const read = loadDeferred(tab, 0)
    await reply(Methods.SessionItemChunk, { revision: 2, data: btoa(json.slice(0, 32768)), next: 32768, done: false })
    const operationId = submitId()
    expect(submissionIds('L')).toEqual([operationId])
    expect(tab.draft).toBe('new edits')
    await reply(Methods.SessionItemChunk, { revision: 2, data: btoa(json.slice(32768)), next: json.length, done: true })
    expect(await read).toBe(true)
    expect(tab.snapshot!.items[0].images).toEqual(JSON.parse(json).images)
    expect(submissionIds('L')).toEqual([operationId])
    sock().event('session.operationChanged', { operationId, logicalId: 'L', notDelivered: !match, state: match ? 'completed' : 'interrupted_unsent' })
    expect(submissionIds('L')).toEqual([])
    sock().drop()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe(match ? 'new edits' : 'look')
    expect(editorImages[tab.id]).toMatchObject(match ? [] : [image])
    expect(sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('keeps Pi image markers and identical captions separate from the submitted operation', async () => {
    const { store, tab, sock, submitId } = await routeSetup()
    const { submissionIds } = await import('@/stores/submissions')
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
    expect(submissionIds('L')).toEqual([operationId])
    expect(sock().request(Methods.SessionSubmit)?.params).toMatchObject({ text: '  look  ', images: [img] })
    post(1, img.data)
    expect(submissionIds('L')).toEqual([operationId])
    sock().event('session.operationChanged', { operationId, logicalId: 'L', state: 'completed' })
    expect(submissionIds('L')).toEqual([])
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
    expect(store.displayEchoes(store.getTab(tab.id)!)).toMatchObject([{ text: 'new' }])
    sock().event('session.patch', { session: 'h11', revision: 2, items: { start: 1, items: [{ id: 'u1', role: 'user', operationId: tab.receipt!.operationId, text: 'new' }] } })
    await flush()
    const t = store.getTab(tab.id)!
    expect(t.echoes.size).toBe(0)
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
    sock().event('session.patch', { session: 'h12', revision: 2, items: { start: 0, items: [{ id: 'u1', role: 'user', operationId: tab.receipt!.operationId, text: 'once' }] } })
    sock().event('session.operationChanged', { operationId: tab.receipt!.operationId, logicalId: 'L', state: 'accepted' })
    await flush()
    expect((await import('@/stores/submissions')).submissionIds('L')).toEqual([])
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
