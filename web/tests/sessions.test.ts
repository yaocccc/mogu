import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta } from '@/protocol/types'
import { type FakeSocket, bootTestPage, connectTestDaemon, flush, info, installTestPage, items, snapshot, startTestDaemon, trackRequests } from './helpers'
import { storageKey } from '@/lib/storage'
import type { Tab } from '@/stores/sessions'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('starts on Home without creating a tab', async () => {
  const { sessions } = await bootTestPage()
  expect(sessions.activeTab.value).toBeNull()
  expect(sessions.sessions.tabs).toEqual([])
})

it('leaves v2 views intact while saving and reopening a new draft', async () => {
  const oldKey = storageKey('daemon', URL, 'views')
  const old = JSON.stringify({
    v: 2, drafts: { L: { draft: 'session text', at: 1 } },
    fresh: { '/p': { draft: 'old New', worktree: '/tree', at: 2 } },
  })
  localStorage.clear()
  sessionStorage.clear()
  localStorage.setItem(oldKey, old)
  const first = await bootTestPage({}, { keepStorage: true })
  expect(first.sessions.newDraft().draft).toBe('')
  first.sessions.newDraft().draft = 'new text'
  first.connection.disconnect()
  expect(localStorage.getItem(oldKey)).toBe(old)
  const next = await bootTestPage({}, { keepStorage: true })
  expect(next.sessions.newDraft().draft).toBe('new text')
  expect(localStorage.getItem(oldKey)).toBe(old)
})

it('shares one edited draft across projects and restores only its selected checkout', async () => {
  const projects = [{ name: 'Original', cwd: '/p' }, { name: 'Also a project', cwd: '/tree' }]
  const { sessions, workspace } = await bootTestPage({}, { projects })
  const draft = sessions.newDraft()
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  draft.draft = 'plan'
  expect(sessions.hasWorkspaceDraft.value).toBe(true)
  draft.staged = { routeId: 'r', thinking: 'high' }
  expect(sessions.setDraftWorktree(draft, '/tree')).toBe(true)
  expect(draft.cwd).toBe('/tree')
  expect(sessions.draftProject(draft)).toBe('/p')
  expect(workspace.workspace).toMatchObject({ cwd: '/p', project: projects[0] })
  expect(sessions.newDraft()).toBe(draft)
  workspace.selectProject(projects[1])
  await flush()
  expect(sessions.activeTab.value).toBe(draft)
  expect(draft).toMatchObject({ cwd: '/tree', draft: 'plan', staged: { routeId: 'r', thinking: 'high' } })
  expect(draft).not.toHaveProperty('projectCwd')
  expect(sessions.hasWorkspaceDraft.value).toBe(true)
  workspace.selectProject(projects[0])
  await flush()
  expect(sessions.newDraft()).toBe(draft)
  expect(draft.cwd).toBe('/p')
  expect(sessions.setDraftWorktree(draft, '/tree')).toBe(true)
  await vi.advanceTimersByTimeAsync(300)

  // No list or existence check on reload should silently redirect to main.
  const page = await bootTestPage({}, { keepStorage: true, projects: projects.slice(0, 1) })
  const restored = page.sessions.activeTab.value!
  expect(restored).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: 'plan', staged: draft.staged })
  expect(page.sessions.newDraft()).toBe(restored)
  const { loadPreview } = await import('@/stores/modelPreviews')
  const loading = loadPreview(restored)
  expect(page.pending(Methods.ModelsPreview)?.params).toEqual({ cwd: '/tree' })
  await page.fail(Methods.ModelsPreview, 'not_found')
  await loading
  const sent = page.sessions.send(restored.id, restored.draft)
  expect(page.pending(Methods.ModelsPreview)).toBeUndefined()
  expect(await sent).toBe(false)
  expect(page.pending(Methods.SessionNew)).toBeUndefined()
  expect(page.pending(Methods.SessionSubmit)).toBeUndefined()
  expect(restored.creationId).toBeUndefined()
  expect(restored.receipt).toBeUndefined()
  expect(restored).toMatchObject({ draft: 'plan', cwd: '/tree' })
  expect(page.sessions.setDraftWorktree(restored, '/p')).toBe(true)
  expect(restored).not.toHaveProperty('projectCwd')
  await vi.advanceTimersByTimeAsync(300)
  const reset = await bootTestPage({}, { keepStorage: true, projects })
  expect(reset.sessions.newDraft()).toMatchObject({ draft: 'plan', cwd: '/p' })
})

it('does not retarget pending or identified worktree drafts', async () => {
  const { sessions } = await bootTestPage()
  const locked: Partial<Tab>[] = [
    { pending: 'pending' }, { sending: true }, { creationId: 'creating' },
    { receipt: { operationId: 'o', logicalId: '', state: 'creating' } },
    { session: 'handle' }, { file: '/file' }, { logicalId: 'L' },
  ]
  for (const [i, fields] of locked.entries()) {
    const tab = sessions.newDraft('/project' + i)
    expect(sessions.setDraftWorktree(tab, '/tree')).toBe(true)
    Object.assign(tab, fields)
    expect(sessions.setDraftWorktree(tab, '/other')).toBe(false)
    expect(tab.cwd).toBe('/tree')
  }
})

it('does not mark a fresh visit or a project switch as an edit', async () => {
  const { sessions, workspace } = await bootTestPage()
  const draft = sessions.newDraft()
  workspace.setCwd('/p')
  await flush()
  expect(sessions.activeTab.value).toBe(draft)
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  await vi.advanceTimersByTimeAsync(300)
  const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
  expect(saved.fresh).toBeUndefined()
  expect(saved.draftViewed).toBe(true) // navigation is independent of draft content
  expect(sessions.setDraftWorktree(draft, '/tree')).toBe(true)
  expect(sessions.hasWorkspaceDraft.value).toBe(true)
  expect(sessions.setDraftWorktree(draft, '/p')).toBe(true)
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  draft.staged.routeId = 'r'
  expect(sessions.hasWorkspaceDraft.value).toBe(true)
})

it('never retargets in-flight creation or overwrites the next project’s edits on a late rejection', async () => {
  const { sessions, workspace, pending, fail, sock } = await bootTestPage()
  workspace.setCwd('/p')
  await flush()
  const first = sessions.newDraft()
  sessions.setDraftWorktree(first, '/tree')
  first.draft = 'first'
  await declareModels(first, [route], 'r')
  const sent = sessions.send(first.id, first.draft)
  workspace.setCwd('/next')
  await flush()
  const next = sessions.newDraft()
  expect(next).not.toBe(first)
  next.draft = 'newer'
  expect(sock().methods()).not.toContain(Methods.ModelsPreview)
  expect(sock().methods()).not.toContain(Methods.WorktreesList)
  expect(pending(Methods.SessionNew)?.params).toMatchObject({ projectCwd: '/p', cwd: '/tree' })
  await fail(Methods.SessionNew, 'bad_request')
  expect(await sent).toBe(false)
  expect(first).toMatchObject({ cwd: '/tree', draft: 'first', sending: false })
  expect(sessions.newDraft()).toBe(next)
  expect(next).toMatchObject({ cwd: '/next', draft: 'newer' })
  const status = await mountRouteStatus(next)
  expect(status.text()).toContain('Review earlier creation')
  await status.get('button').trigger('click')
  expect(sessions.activeTab.value).toBe(first)
  await status.setProps({ tab: first })
  await status.get('button').trigger('click')
  expect(sessions.activeTab.value).toBe(next)
  expect(next).toMatchObject({ cwd: '/next', draft: 'newer' })
  expect(sock().methods()).not.toContain(Methods.SessionSubmit)
  status.unmount()
})

it('restores the shared draft or Home independently of the unsent text', async () => {
  const { sessions, sock } = await bootTestPage()
  sessions.startDraft()
  sessions.activeTab.value!.draft = 'not sent'
  expect(sock().methods()).not.toContain(Methods.SessionNew)
  await vi.advanceTimersByTimeAsync(300)
  const reload = await bootTestPage({}, { keepStorage: true })
  expect(reload.sessions.activeTab.value?.draft).toBe('not sent')
  reload.sessions.showHome()
  await vi.advanceTimersByTimeAsync(300)
  const home = await bootTestPage({}, { keepStorage: true })
  expect(home.sessions.activeTab.value).toBeNull()
  expect(home.sessions.hasWorkspaceDraft.value).toBe(true)
  expect(home.sessions.newDraft().draft).toBe('not sent')
})

// Fresh store modules per test: the stores are page singletons.
async function setup(over: Record<string, unknown> = {}, keepStorage = false, live: unknown[] = []) {
  const { connection, sessions: store, sockets, sock, pending, reply, fail: failRequest } = await bootTestPage(over, { live, keepStorage })
  if (!keepStorage && !store.activeTab.value) store.newDraft()
  const ui = await import('@/stores/ui')
  const fail = (method: string, code: string, reason = '', message = code) => failRequest(method, code, reason, message)
  return { connection, store, ui, sockets, sock, reply, fail, pending }
}

const route = { routeId: 'r', backendId: 'cx', backendName: 'Codex', provider: 'codex', model: 'm', name: 'M', available: true, images: true, thinking: ['low', 'high'], speeds: ['normal', 'fast'] }
const preview = { current: { id: route.model, provider: route.provider }, models: [], thinking: '', routes: [route], defaultRoute: 'r' }
const routedMeta = { logicalId: 'L', activeRoute: 'r' }

// These store tests submit against a catalog already loaded by the composer.
async function declareModels(tab: Tab, routes: ModelRoute[] = [route], defaultRoute?: string) {
  const { previews, previewKey } = await import('@/stores/modelPreviews')
  const current = { id: routes[0]?.model ?? '', provider: routes[0]?.provider }
  previews.value[previewKey(tab)] = { current, models: [], thinking: '', routes, defaultRoute }
}

async function routeSetup(meta: Partial<SessionMeta> = {}, { keepStorage = false, cached = true } = {}) {
  const env = await setup({},keepStorage)
  const tab = env.store.openSession({session:'h',logicalId:'L',cwd:'/p'})!
  await env.reply(Methods.SessionSubscribe, snapshot('h',1,[],{logicalId:'L', activeRoute:'r', ...meta}))
  const submitId = () => (env.pending(Methods.SessionSubmit)?.params as {operationId:string}).operationId
  if (cached) await declareModels(tab)
  const count = () => env.sock().methods().filter(m=>m===Methods.SessionSubmit).length
  return {...env,tab,submitId,count}
}

async function mountRouteStatus(tab: Tab) {
  const {mount} = await import('@vue/test-utils')
  const {default:Status} = await import('@/features/composer/RouteStatus.vue')
  return mount(Status,{props:{tab}})
}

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
    ;(await import('@/features/fork')).install()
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

describe('native handoff', () => {
  const target = { routeId:'cx:m', backendId:'cx', backendName:'Codex', model:'m', provider:'test', name:'M', available:true, images:true, thinking:['low','high'] }
  const source = { ...target, routeId:'pi:m', backendId:'pi', backendName:'Pi' }
  const sourceSecond = { ...source, routeId: 'pi:m2', model: 'm2', name: 'M2' }

  async function ready(meta: Partial<SessionMeta> = {}) {
    const env = await setup()
    const tab = env.store.openSession({session:'a',logicalId:'A'})!
    await env.reply(Methods.SessionSubscribe,snapshot('a',1,items('old'),{
      logicalId:'A', source:'pi',
      activeRoute:source.routeId, file:'old.jsonl', ...meta,
    }))
    await declareModels(tab, [source, sourceSecond, target])
    const { chooseRoute } = await import('@/stores/routes')
    const submit = () => env.pending(Methods.SessionSubmit)?.params as {operationId:string}
    return {...env, tab, chooseRoute, submit}
  }

  it('shows failed writer guidance on the working line only for the current receipt and intents', async () => {
    const { tab } = await ready({ phase:'failed', error:'writer exited', switchState:'unknown', intents:['next'] })
    const { mount } = await import('@vue/test-utils')
    const { default: WorkingLine } = await import('@/features/transcript/WorkingLine.vue')
    const { narrow } = await import('@/lib/media')
    const { language } = await import('@/lib/i18n')
    const original = { narrow:narrow.value, language:language.value }
    const w = mount(WorkingLine, { props:{ tab } })
    try {
      language.value = 'zh'
      narrow.value = true
      await flush()
      const status = () => w.get('[data-testid="working"]').text()
      expect(status()).toBe('后端已退出 · 请先核对回执')
      expect(w.get('span[title]').attributes('title')).toContain('writer exited')
      narrow.value = false
      language.value = 'en'
      await flush()
      expect(status()).toBe('Backend exited: writer exited · check receipt first')
      const meta = tab.snapshot!.meta
      tab.snapshot = snapshot('a', 2, [], { ...meta, switchState:'blocked' })
      await flush()
      expect(status()).toBe('Backend exited: writer exited')
      tab.snapshot = snapshot('a', 3, [], { ...meta, switchState:'', intents:['steer'] })
      await flush()
      expect(status()).toBe('Backend exited: writer exited')
      tab.snapshot = snapshot('a', 4, [], { ...meta, switchState:'', intents:['next'] })
      await flush()
      expect(status()).toBe('Backend exited: writer exited · send a new message to continue')
    } finally {
      w.unmount()
      narrow.value = original.narrow
      language.value = original.language
    }
  })

  it('rejects foreign backend routes on an existing session while allowing same-instance model switching', async () => {
    const { store, tab, chooseRoute, sock, pending, reply, submit } = await ready({ busy: true, intents: ['steer', 'next'] })
    const { submit: send } = await import('@/features/composer/actions')
    const controls = await import('@/features/composer/state')
    controls.composer.previews[controls.previewKey(tab)] = { current: { id: 'm' }, models: [], thinking: '', routes: [source, sourceSecond, target] }
    const n = sock().sent.length

    // Cross-backend route selection on an existing session is refused.
    expect(chooseRoute(tab, target, 'low')).toBe(false)
    expect(tab.staged).toEqual({})
    expect(controls.nextRoute(tab).route?.routeId).toBe(source.routeId)

    // Same-instance model switching remains local to this tab and queues a next turn while busy.
    expect(chooseRoute(tab, sourceSecond, 'low')).toBe(true)
    expect(controls.nextRoute(tab).route?.routeId).toBe(sourceSecond.routeId)
    expect(sock().sent.length).toBe(n)
    expect(tab.snapshot?.meta.activeRoute).toBe('pi:m')

    const sent = send(tab, 'same instance switch')
    const q = { operationId: submit().operationId, logicalId: 'A', routeId: sourceSecond.routeId, state: 'queued', seq: 2 }
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
      session: 'a', routeId: sourceSecond.routeId, thinking: 'low', intent: 'next',
    })
    await reply(Methods.SessionSubmit, q)
    expect(await sent).toBe(true)
    expect(tab.logicalId).toBe('A')
    expect(store.pendingOperations(tab)).toEqual([q])

    // Switching back to the active route before sending continues on the original handle.
    expect(chooseRoute(tab, source)).toBe(true)
    expect(tab.staged).toEqual({ routeId: source.routeId, thinking: 'high' })
    expect(sock().methods()).not.toContain(Methods.SessionNew)
  })

  it('restores draft and explains /handoff when the daemon rejects cross-instance submit with handoff_required', async () => {
    const { store, tab, reply, submit, ui } = await ready()
    const sending = store.send(tab.id, 'cross attempt')
    const op = { operationId: submit().operationId, logicalId: 'A', state: 'failed', reason: 'handoff_required', seq: 4 }
    await reply(Methods.SessionSubmit, op)
    expect(await sending).toBe(false)
    expect(tab.draft).toBe('cross attempt')
    expect(tab.logicalId).toBe('A')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/\/handoff/)
  })

  it('fills the single New session draft in place without creationId, RouteStatus clutter, or touching the source', async () => {
    const { store, tab, sock } = await ready()
    const { composer, installComposerState, updateImages } = await import('@/features/composer/state')
    installComposerState()
    tab.draft = 'source unsent'
    const fresh = store.newDraft('/project')
    fresh.draft = 'old unsent'
    updateImages(fresh, [{ id: 'img-1', name: 'a.png', size: 3, data: 'AQID', mimeType: 'image/png' }])
    expect(store.hasDraftInput()).toBe(true)
    store.activate(tab.id)

    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\n'
    const drafted = store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      staged: { routeId: target.routeId, thinking: 'high' },
      targetBackend: target.backendId,
    })
    expect(drafted).toBe(fresh)
    expect(store.activeTab.value).toBe(fresh)
    expect(store.isDraft(drafted)).toBe(true)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.draft).toBe(handoffText)
    expect(composer.attachments[drafted.id] ?? []).toEqual([])
    expect(drafted.staged).toEqual({ routeId: target.routeId, thinking: 'high' })
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(tab.draft).toBe('source unsent')
    expect(tab.logicalId).toBe('A')
    expect(sock().methods()).not.toContain(Methods.SessionNew)
    expect(sock().methods()).not.toContain(Methods.SessionSubmit)

    // RouteStatus must show neither "Start a separate blank session" nor "Open handoff draft".
    const draftStatus = await mountRouteStatus(drafted)
    expect(draftStatus.text()).not.toContain('Start a separate blank session')
    expect(draftStatus.text()).not.toContain('Open handoff draft')
    draftStatus.unmount()

    store.activate(tab.id)
    const sourceStatus = await mountRouteStatus(tab)
    expect(sourceStatus.text()).not.toContain('Open handoff draft')
    sourceStatus.unmount()

    // Clearing the draft text resets handoff metadata, auto-staged route, and hasWorkspaceDraft.
    expect(store.hasWorkspaceDraft.value).toBe(true)
    store.setDraft(drafted.id, '')
    expect(drafted.handoff).toBeUndefined()
    expect(drafted.handoffBackend).toBeUndefined()
    expect(drafted.staged).toEqual({})
    expect(store.hasDraftInput()).toBe(false)
    expect(store.hasWorkspaceDraft.value).toBe(false)
  })

  it('drops legacy standalone handoff creations from storage and cleans up emptied released creations', async () => {
    const first = await setup()
    const key = storageKey('daemon', URL, 'views:v3')
    localStorage.setItem(key, JSON.stringify({
      v: 3,
      drafts: {},
      creations: [
        { cwd: '/project', id: 'draft-legacy-1', handoffBackend: target.backendId, released: true, data: { draft: '# Conversation Handoff\n\nold', handoff: true, staged: { routeId: target.routeId }, at: 1 } },
        { cwd: '/project', id: 'draft-legacy-2', released: true, data: { draft: '# Conversation Handoff\n\nrewritten', handoff: true, staged: { routeId: target.routeId }, at: 2 } },
        { cwd: '/project', id: 'draft-empty-3', released: true, data: { draft: '', staged: { routeId: target.routeId }, at: 3 } },
        { cwd: '/project', id: 'real-creation-1', released: true, data: { draft: 'still has text', staged: { routeId: source.routeId }, at: 4 } },
      ],
    }))
    first.connection.disconnect()

    const reloaded = await setup({}, true)
    expect(reloaded.store.sessions.tabs.filter(t => t.creationId).map(t => t.creationId)).toEqual(['real-creation-1'])
    const fresh = reloaded.store.newDraft('/project')
    const status = await mountRouteStatus(fresh)
    expect(status.text()).toContain('real-creation-1')
    expect(status.text()).not.toContain('draft-legacy-1')
    expect(status.text()).not.toContain('draft-legacy-2')
    expect(status.text()).not.toContain('draft-empty-3')

    // Clearing the remaining released creation and switching away removes its empty shell.
    const real = reloaded.store.sessions.tabs.find(t => t.creationId === 'real-creation-1')!
    reloaded.store.activate(real.id)
    reloaded.store.setDraft(real.id, '')
    expect(real.staged).toEqual({})
    reloaded.store.activate(fresh.id)
    expect(reloaded.store.sessions.tabs.some(t => t.creationId === 'real-creation-1')).toBe(false)
    await flush()
    expect(status.text()).not.toContain('Review earlier creation')
    status.unmount()
  })

  it('preserves handoff target across browser pages and blocks send instead of falling back to default backend', async () => {
    const first = await ready()
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\n'
    first.store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      staged: { routeId: target.routeId, thinking: 'high' },
      targetBackend: target.backendId,
    })
    first.connection.disconnect()

    // Simulate another browser tab/page with a fresh routeOwner.
    sessionStorage.clear()
    const other = await setup({}, true)
    const restored = other.store.newDraft('/project')
    expect(restored.draft).toBe(handoffText)
    expect(restored.staged.routeId).toBeUndefined()
    expect(restored.handoffBackend).toBe(target.backendId)
    expect(restored.handoff).toBe(true)

    // When target backend is unavailable in preview (defaultRoute points to source),
    // sending must be blocked without creating a session on source.
    other.store.activate(restored.id)
    await declareModels(restored, [source], source.routeId)
    const blocked = other.store.send(restored.id, handoffText + 'follow up')
    expect(await blocked).toBe(false)
    expect(other.sock().methods()).not.toContain(Methods.SessionNew)
    expect(restored.draft).toBe(handoffText + 'follow up')
    expect(other.ui.ui.toasts.at(-1)?.text).toMatch(/\/model/)

    // When target backend becomes available again (even while defaultRoute is still source),
    // sending explicitly creates the session on target backend.
    await declareModels(restored, [source, target], source.routeId)
    const sent = other.store.send(restored.id, handoffText + 'follow up')
    const createdReq = other.pending(Methods.SessionNew)
    expect(createdReq?.params).toMatchObject({ routeId: target.routeId })
    await other.reply(Methods.SessionNew, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await other.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H2', logicalId: 'B', source: target.backendId, phase: 'live', cwd: '/project', activeRoute: target.routeId }, items: [] })
    const firstSubmit = other.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(firstSubmit.handoff).toBe(true)
    await other.reply(Methods.SessionSubmit, { operationId: firstSubmit.operationId, logicalId: 'B', state: 'accepted', seq: 5 })
    expect(await sent).toBe(true)
    expect(restored.handoffBackend).toBeUndefined()

    // Second ordinary turn on the created session must not pass handoff=true.
    await declareModels(restored, [target])
    const follow = other.store.send(restored.id, 'normal follow-up')
    const secondSubmit = other.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(secondSubmit.handoff).toBeUndefined()
    await other.reply(Methods.SessionSubmit, { operationId: secondSubmit.operationId, logicalId: 'B', state: 'accepted', seq: 6 })
    expect(await follow).toBe(true)

    // Ordinary New drafts whose text starts with the same Markdown headings are NOT misclassified as handoffs.
    const ordinary = other.store.newDraft('/project')
    other.store.activate(ordinary.id)
    await declareModels(ordinary, [source], source.routeId)
    const ordinarySend = other.store.send(ordinary.id, handoffText + 'ordinary message')
    expect(other.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(other.pending(Methods.SessionNew)?.params).toMatchObject({ routeId: source.routeId })
    await other.reply(Methods.SessionNew, { session: { session: 'H3', logicalId: 'C', cwd: '/project' } })
    await other.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H3', logicalId: 'C', source: source.backendId, phase: 'live', cwd: '/project', activeRoute: source.routeId }, items: [] })
    const ordinarySubmit = other.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(ordinarySubmit.handoff).toBeUndefined()
    await other.reply(Methods.SessionSubmit, { operationId: ordinarySubmit.operationId, logicalId: 'C', state: 'accepted', seq: 7 })
    expect(await ordinarySend).toBe(true)
  })

  it('fills New session draft in background without stealing active tab or input focus', async () => {
    const { store, tab, ui } = await ready()
    store.activate(tab.id)
    const focusBefore = ui.ui.inputFocus
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\n'
    const drafted = store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      staged: { routeId: target.routeId },
      targetBackend: target.backendId,
      background: true,
    })
    expect(store.activeTab.value).toBe(tab)
    expect(ui.ui.inputFocus).toBe(focusBefore)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.draft).toBe(handoffText)
    expect(tab.logicalId).toBe('A')
  })

  it('preserves handoff target and metadata across a blocked send, session.new refusal, post-create failure, reload, and queuedInput recovery', async () => {
    const first = await setup({}, true)
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\ncontinue'
    const drafted = first.store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      staged: { routeId: target.routeId, thinking: 'high' },
      targetBackend: target.backendId,
    })

    // 1. A missing target must leave the New draft intact with no creationId.
    await declareModels(drafted, [source], source.routeId)
    const blocked = first.store.send(drafted.id, handoffText)
    expect(first.pending(Methods.SessionNew)).toBeUndefined()
    expect(await blocked).toBe(false)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.receipt).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)

    // 1b. A pre-write session.new refusal returns to New draft without creationId while preserving handoff metadata.
    await declareModels(drafted, [source, target], source.routeId)
    const refusedCreate = first.store.send(drafted.id, handoffText)
    await first.fail(Methods.SessionNew, 'unavailable', 'reconciliation_required')
    expect(await refusedCreate).toBe(false)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(drafted.draft).toBe(handoffText)
    first.connection.disconnect()

    const afterBlockedSend = await setup({}, true)
    const restoredDraft = afterBlockedSend.store.newDraft('/project')
    expect(restoredDraft.draft).toBe(handoffText)
    expect(restoredDraft.handoffBackend).toBe(target.backendId)
    expect(restoredDraft.handoff).toBe(true)

    // 2. session.new succeeds, then session.subscribe fails before first submit:
    // logical session draft must persist handoff=true across reload.
    afterBlockedSend.store.activate(restoredDraft.id)
    await declareModels(restoredDraft, [source, target], source.routeId)
    const subscribeFails = afterBlockedSend.store.send(restoredDraft.id, handoffText)
    await afterBlockedSend.reply(Methods.SessionNew, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await afterBlockedSend.fail(Methods.SessionSubscribe, 'unavailable')
    expect(await subscribeFails).toBe(false)
    expect(restoredDraft.logicalId).toBe('B')
    expect(restoredDraft.draft).toBe(handoffText)
    expect(restoredDraft.handoff).toBe(true)
    expect(restoredDraft.handoffBackend).toBeUndefined()
    afterBlockedSend.connection.disconnect()

    const afterReload = await setup({}, true)
    const reopened = afterReload.store.openSession({ logicalId: 'B', cwd: '/project' })!
    await afterReload.reply(Methods.SessionOpen, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await afterReload.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H2', logicalId: 'B', source: target.backendId, phase: 'live', cwd: '/project', activeRoute: target.routeId }, items: [] })
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)

    // 3a. First submit fails with unknown outcome -> held in queuedInput with handoff=true, composer handoff cleared;
    // receipt proving interrupted_unsent restores body + handoff=true via resolveQueued/restoreBody.
    await declareModels(reopened, [target])
    const lostSend = afterReload.store.send(reopened.id, handoffText)
    const submit1 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit1.handoff).toBe(true)
    expect(reopened.handoff).toBeUndefined()
    await afterReload.fail(Methods.SessionSubmit, 'unknown')
    expect(await lostSend).toBe(false)
    expect(reopened.draft).toBe('')
    expect(reopened.handoff).toBeUndefined()

    const checkUnsent = afterReload.store.queryReceipt(reopened, submit1.operationId)
    await afterReload.reply(Methods.OperationsGet, { operationId: submit1.operationId, logicalId: 'B', state: 'interrupted_unsent', seq: 2 })
    await checkUnsent
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)

    // 3b. Next submit loses receipt completely -> recoverMissingInput restores body + handoff=true;
    // explicit resend still carries handoff=true, and subsequent ordinary turn omits it.
    const missingSend = afterReload.store.send(reopened.id, handoffText)
    const submit2 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit2.handoff).toBe(true)
    await afterReload.fail(Methods.SessionSubmit, 'unknown')
    expect(await missingSend).toBe(false)

    const checkMissing = afterReload.store.queryReceipt(reopened, submit2.operationId)
    await afterReload.fail(Methods.OperationsGet, 'not_found')
    await checkMissing
    const { recoverMissingInput } = await import('@/stores/queuedInput')
    recoverMissingInput(reopened, submit2.operationId)
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)

    const finalSend = afterReload.store.send(reopened.id, handoffText)
    const submit3 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit3.handoff).toBe(true)
    await afterReload.reply(Methods.SessionSubmit, { operationId: submit3.operationId, logicalId: 'B', state: 'accepted', seq: 3 })
    expect(await finalSend).toBe(true)
    expect(reopened.handoff).toBeUndefined()

    const nextNormal = afterReload.store.send(reopened.id, 'normal follow-up')
    const submit4 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit4.handoff).toBeUndefined()
    await afterReload.reply(Methods.SessionSubmit, { operationId: submit4.operationId, logicalId: 'B', state: 'accepted', seq: 4 })
    expect(await nextNormal).toBe(true)
  })

  it('keeps draft text and handoff flag from the same winning copy in mergeDrafts', async () => {
    const { mergeSavedViews } = await import('@/stores/sessionViews')
    const base = { v: 3 as const, drafts: { 'id:L1': { draft: 'old handoff', handoff: true, at: 1 } } }
    // Stale clear from this page must not strip handoff from another page's newer handoff draft.
    const keptHandoff = mergeSavedViews(
      base,
      { v: 3, drafts: {} },
      { v: 3, drafts: { 'id:L1': { draft: 'newer handoff from B', handoff: true, at: 2 } } },
    )
    expect(keptHandoff.drafts['id:L1']).toMatchObject({ draft: 'newer handoff from B', handoff: true })

    // Stale handoff flag from this page must not leak onto another page's newer ordinary draft.
    const keptOrdinary = mergeSavedViews(
      { v: 3, drafts: { 'id:L1': { draft: 'old', at: 1 } } },
      { v: 3, drafts: { 'id:L1': { draft: 'old', handoff: true, at: 2 } } },
      { v: 3, drafts: { 'id:L1': { draft: 'ordinary from B', at: 3 } } },
    )
    expect(keptOrdinary.drafts['id:L1']?.draft).toBe('ordinary from B')
    expect(keptOrdinary.drafts['id:L1']?.handoff).toBeUndefined()
  })

  it('keeps a recovered handoff separate from an in-flight ordinary send', async () => {
    const env = await ready()
    const handoffText = '# Conversation Handoff\n\n## Current Request\n\nretry me'
    // Queue the earlier handoff before sending another input.
    env.tab.draft = handoffText
    env.tab.handoff = true
    const firstSend = env.store.send(env.tab.id, handoffText)
    const firstReq = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(firstReq.handoff).toBe(true)
    expect(env.tab.handoff).toBeUndefined()
    await env.reply(Methods.SessionSubmit, { operationId: firstReq.operationId, logicalId: 'A', state: 'queued', seq: 2 })
    expect(await firstSend).toBe(true)

    // The ordinary image submit is in flight when the earlier input is recovered.
    const ordinarySend = env.store.send(env.tab.id, 'ordinary with image', { images: [{ mimeType: 'image/png', data: 'AAAA' }] })
    expect(env.pending(Methods.SessionModels)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ images: [{ mimeType: 'image/png', data: 'AAAA' }] })

    // Cancelling the earlier operation restores its handoff while the image submit is pending.
    await env.reply(Methods.OperationsGet, { operationId: firstReq.operationId, logicalId: 'A', state: 'cancelled', seq: 3 })
    expect(env.tab.draft).toBe(handoffText)
    expect(env.tab.handoff).toBe(true)

    // Now let the ordinary send complete: it must omit handoff AND preserve tab.handoff for the newly restored draft.
    const ordinaryReq = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(ordinaryReq.handoff).toBeUndefined()
    expect(env.tab.handoff).toBe(true)
    await env.reply(Methods.SessionSubmit, { operationId: ordinaryReq.operationId, logicalId: 'A', state: 'accepted', seq: 4 })
    expect(await ordinarySend).toBe(true)
    expect(env.tab.draft).toBe(handoffText)
    expect(env.tab.handoff).toBe(true)

    // Explicitly resending the restored draft carries handoff=true.
    const resend = env.store.send(env.tab.id, env.tab.draft)
    const resendReq = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(resendReq.handoff).toBe(true)
    await env.reply(Methods.SessionSubmit, { operationId: resendReq.operationId, logicalId: 'A', state: 'accepted', seq: 5 })
    expect(await resend).toBe(true)
    expect(env.tab.handoff).toBeUndefined()
  })

  it('keeps another browser tab’s local model and receipt private even when localStorage is shared', async () => {
    const first = await ready()
    first.chooseRoute(first.tab, sourceSecond)
    const sending = first.store.send(first.tab.id, 'first browser only')
    const op = { operationId: first.submit().operationId, logicalId: 'A', state: 'queued', seq: 2 }
    await first.reply(Methods.SessionSubmit, op)
    await sending
    sessionStorage.clear()
    const other = await setup({}, true)
    const current = other.store.openSession({ logicalId: 'A' })!
    expect(current.staged.routeId).toBeUndefined()
    expect(other.pending(Methods.OperationsGet)).toBeUndefined()
    other.store.newDraft('/other').draft = 'unrelated'
    other.connection.disconnect()
    const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
    expect(saved.drafts['logical:A']).toMatchObject({ staged: { routeId: sourceSecond.routeId }, receipt: op })
    expect(saved.logicalTabs).toContainEqual(expect.objectContaining({ logicalId: 'A' }))
  })
})

describe('routed operation recovery', () => {
  it('drops a persisted acknowledged receipt and submits a fresh ID', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon',URL,'views:v3'),JSON.stringify({v:3,drafts:{
      'logical:L':{draft:'new',at:1,receipt:{operationId:'old',logicalId:'L',state:'acknowledged'}}
    }}))
    const {tab,store,reply,submitId} = await routeSetup({}, { keepStorage: true })
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('new')
    const sent = store.send(tab.id,tab.draft)
    const id = submitId()
    expect(id).not.toBe('old')
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'completed'})
    expect(await sent).toBe(true)
  })

  it.each([['r',true],['absent',false],[undefined,false]] as const)('uses only an available catalog default in a multi-backend draft (%s)',async (preferred,creates) => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [{ ...route, backendId: 'pi', backendName: 'Pi', routeId: 'a' }, route], preferred)
    const sent = env.store.send(tab.id,'first')
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    if (creates) {
      expect(env.pending(Methods.SessionNew)?.params).toMatchObject({routeId:'r',thinking:'high'})
      await env.fail(Methods.SessionNew,'bad_request')
    } else {
      expect(env.pending(Methods.SessionNew)).toBeUndefined()
      expect(tab.creationId).toBeUndefined()
      expect(tab.receipt).toBeUndefined()
    }
    expect(await sent).toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(tab.draft).toBe('first')
  })

  it('keeps the draft when only a non-default backend answered preview', async () => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [{ ...route, backendId: 'pi', backendName: 'Pi', routeId: 'a', provider: 'p' }])
    const { watch } = await import('vue')
    const changed = vi.fn()
    tab.draft = 'private draft'
    const stop = watch(() => [tab.sending, tab.pending, tab.firstEcho, tab.draft], changed, { flush: 'sync' })
    const sent = env.store.send(tab.id,'private draft')
    stop()
    expect(changed).not.toHaveBeenCalled()
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('private draft')
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toMatch(/Choose a model.*\/model|在 \/model 中选择模型/)
    expect(ui.toasts.at(-1)?.text).not.toContain('mogud doctor')
    expect(ui.toasts.at(-1)?.text).toBe((await import('@/stores/routes')).chooseModel())
  })

  it('keeps an unsent draft and gives diagnostics when no route is usable', async () => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [{ ...route, routeId: 'c', available: false }])
    const sent = env.store.send(tab.id, 'unsent')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('unsent')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toMatch(/mogud doctor.*(?:configured backends|后端配置)/)
  })

  it('restores a Codex native speed without text after reload, submits it once and clears it on auto', async () => {
    const first = await routeSetup()
    const { rememberSpeed, preferredSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    expect(preferredSpeed(route)).toBe('fast')
    await vi.advanceTimersByTimeAsync(300)
    first.connection.disconnect()
    const parked = await setup({}, true)
    expect(parked.store.tabByLogicalId('L')?.draft).toBe('')
    expect((await import('@/stores/routes')).preferredSpeed(route)).toBe('fast')
    // Restore through the sidebar rather than the previously viewed session.
    parked.store.newDraft()
    parked.connection.disconnect()
    const { tab, store, reply, submitId, pending, count } = await routeSetup({}, { keepStorage: true, cached: false })
    const { loadPreview, nativeSpeedRow } = await import('@/features/composer/state')
    const loading = loadPreview(tab)
    await reply(Methods.SessionModels, preview)
    await loading
    expect(tab.draft).toBe('')
    expect(nativeSpeedRow(tab)?.value).toBe('fast')
    const sent = store.send(tab.id, 'go')
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId: 'r', intent: 'next', speed: 'fast' })
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    expect(count()).toBe(1)
    nativeSpeedRow(tab)!.chooseNative!('auto')
    expect((await import('@/stores/routes')).preferredSpeed(route)).toBeUndefined()
  })

  it('keeps a saved speed on its own model and drops a level the catalog no longer offers', async () => {
    const { tab, store, submitId, pending, reply } = await routeSetup()
    const { rememberSpeed, preferredSpeed } = await import('@/stores/routes')
    const { composer, previewKey, nativeSpeedRow } = await import('@/features/composer/state')
    const other = { ...route, routeId: 'other', model: 'other' }
    rememberSpeed(other, 'fast')
    expect(preferredSpeed(other)).toBe('fast')
    const catalog = (model: typeof route) => {
      composer.previews[previewKey(tab)] = { current: { id: 'm' }, models: [], thinking: '', routes: [model, other] }
    }
    catalog(route)
    const sent = store.send(tab.id, 'go')
    expect((pending(Methods.SessionSubmit)?.params as { speed?: string }).speed).toBeUndefined()
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    catalog({ ...route, speeds: [...route.speeds, 'ultrafast'] })
    nativeSpeedRow(tab)!.chooseNative!('ultrafast')
    expect(nativeSpeedRow(tab)?.value).toBe('ultrafast')
    catalog(route)
    expect(preferredSpeed(route)).toBeUndefined()
    expect(nativeSpeedRow(tab)?.value).toBe('auto')
  })

  it('preserves draft age across unrelated saves and removes terminal-only records',async () => {
    const {tab,store,reply,submitId} = await routeSetup()
    const draft = store.newDraft('/draft')
    store.setDraft(draft.id,'keep me')
    await vi.advanceTimersByTimeAsync(300)
    const views = () => JSON.parse(localStorage.getItem(storageKey('daemon',URL,'views:v3'))!)
    const at = views().fresh.at
    const sent = store.send(tab.id,'other')
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'completed'})
    await sent
    expect(views().fresh.at).toBe(at)
    expect(views().drafts['logical:L']).toBeUndefined()
  })

  it('retains per-instance discovery across pages and localizes unavailable rows',async () => {
    const env = await setup()
    const {useSessionPages,availability} = await import('@/features/sidebar/list')
    const scope = (await import('vue')).effectScope()
    const list = scope.run(useSessionPages)!
    void list.start({cwd:'/p'})
    await env.reply(Methods.SessionsList,{sessions:[{availability:'missing'}],next:'next',total:2,discovery:[{instance:'pi',state:'scanning',scanning:true}]})
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    void list.more()
    await env.reply(Methods.SessionsList,{sessions:[{}],total:2,discovery:[{instance:'cx',state:'error',complete:false}]})
    const discovery = list.pages.value.flatMap(p=>p.discovery ?? [])
    expect(discovery.map(s=>s.instance)).toEqual(['pi','cx'])
    expect(discovery[1].complete).toBe(false)
    expect(availability(list.sessions.value[0].availability)).toMatch(/Native history missing|缺少原生历史/)
    scope.stop()
  })

  it.each([false,true])('refreshes a cold history picker in place and ignores stale pages (hidden=%s)',async hidden => {
    const {reply,sock,pending} = await setup() // no live sessions
    const {mount} = await import('@vue/test-utils')
    const {default:Dialog} = await import('@/features/sidebar/ResumeDialog.vue')
    const w = mount(Dialog,{props:{cwd:'/p'}})
    const row = {name:'\u001b[32mCold\u001b[0m\u202eCodex\u0085test',logicalId:'logical-\u202eopaque',file:'',cwd:'/p'}
    try {
      if (hidden) {
        await reply(Methods.SessionsList,{sessions:[]})
        await w.get('[data-testid=resume-archived]').trigger('click')
      }
      await reply(Methods.SessionsList,{sessions:[row]})
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      await w.get('[data-testid=resume-filter]').setValue('unrelated')
      await vi.advanceTimersByTimeAsync(180)
      expect(pending(Methods.SessionsList)?.params).toMatchObject({query:'unrelated'})
      await w.get('[data-testid=resume-filter]').setValue('cold')
      await vi.advanceTimersByTimeAsync(180)
      await reply(Methods.SessionsList,{sessions:[{...row,logicalId:'other',name:'unrelated'}]})
      expect(w.find('[role=option]').exists()).toBe(false)
      const params = {...(hidden ? { cwd: '' } : { projectCwd: '/p' }),limit:20,indexed:true,query:'cold',...(hidden?{hidden:true}:{})}
      expect(pending(Methods.SessionsList)?.params).toEqual(params)
      await reply(Methods.SessionsList,{sessions:[row]})
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      // Another client removes the row from this scope, then restores it.
      sock().event('sessions.changed',{})
      await vi.advanceTimersByTimeAsync(200)
      expect(pending(Methods.SessionsList)?.params).toEqual(params)
      await reply(Methods.SessionsList,{sessions:[]})
      expect(w.find('[role=option]').exists()).toBe(false)
      const before = sock().sent.length
      sock().event('sessions.changed',{})
      await flush()
      sock().event('sessions.changed',{})
      await vi.advanceTimersByTimeAsync(200)
      const reqs = sock().sent.slice(before).filter(f=>f.method===Methods.SessionsList)
      expect(reqs.map(f=>f.params)).toEqual([params])
      sock().reply(reqs[0].id!,{sessions:[row]})
      await flush(10)
      expect(w.findAll('[role=option]')).toHaveLength(1)
      expect(w.get('[role=option]').text()).toContain('Cold Codex test')
      await w.get('[role=option]').trigger('mousedown')
      expect(pending(hidden?Methods.SessionsRestore:Methods.SessionOpen)?.params).toEqual({logicalId:row.logicalId})
    } finally { w.unmount() }
  })

  it.each(['', 'high'])('avoids a spurious current level for Codex with reported effort %s', async thinking => {
    const { tab, reply } = await routeSetup({ busy: true, model: { id: 'gpt-6.3-astra' }, thinking, activeThinking: 'high' }, { cached: false })
    const { mount } = await import('@vue/test-utils')
    const { default: Controls } = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls, { props: { tab } })
    try {
      const route = { routeId: 'r', model: 'gpt-6.3-astra', provider: 'codex', backendName: 'Codex', available: true, thinking: ['low', 'high'] }
      await reply(Methods.SessionModels, { current: {}, routes: [route] })
      expect(w.get('[data-testid="model-thinking"]').text()).toBe('high')
      expect(w.get('[data-testid="model-button"]').attributes('title')).not.toMatch(/当前|Current:|档位未知|unknown level/)
    } finally { w.unmount() }
  })

  it.each([
    ['unsupported_images', [/accepts images|支持图片/]],
    ['handoff_required', [/\/handoff/]],
  ] as const)('explains the submit refusal %s without retrying', async (reason, messages) => {
    const { store, tab, ui, reply, submitId, count } = await routeSetup()
    const sent = store.send(tab.id, 'continue')
    await reply(Methods.SessionSubmit, { operationId: submitId(), logicalId: 'L', state: 'failed', reason })
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('continue')
    for (const message of messages) expect(ui.ui.toasts.at(-1)?.text).toMatch(message)
    expect(count()).toBe(1)
  })

  it('shows the next level on the button and both levels in its tooltip when they differ',async () => {
    const {tab,reply} = await routeSetup({busy:true,thinking:'low',activeThinking:'high'}, { cached: false })
    const {mount} = await import('@vue/test-utils')
    const {default:Controls} = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls,{props:{tab}})
    try {
      await reply(Methods.SessionModels,{current:{id:'m'},routes:[{routeId:'r',model:'m',backendName:'Pi',available:true,thinking:['low','high']}]})
      const button = w.get('[data-testid="model-button"]')
      expect(button.text()).not.toContain('low')
      expect(button.text()).toContain('high')
      expect(button.attributes('title')).toMatch(/high\n.*low/)
    } finally {w.unmount()}
  })

  it('does not seed hidden live rows into ordinary Active or Recents',async () => {
    const row = {session:'h',logicalId:'hidden-L',file:'',cwd:'/p',hidden:true}
    const {store} = await setup({},false,[row])
    expect(store.activeTabs.value).toEqual([])
    const {threadRows,unsavedLive} = await import('@/features/sidebar/history')
    const {daemon} = await import('@/stores/daemon')
    expect(unsavedLive(daemon.live,'/p')).toEqual([])
    expect(threadRows(daemon.live,daemon.live)).toEqual([])
    expect(threadRows(daemon.live,daemon.live,true)[0].summary.logicalId).toBe('hidden-L')
  })

  it.each([false, true])('announces a queued reply only when the tab was busy (busy=%s)', async (busy) => {
    const { tab, store, ui, reply, submitId, sock, pending } = await routeSetup({ busy })
    const sending = store.send(tab.id, 'hello')
    const op = { logicalId: 'L', operationId: submitId(), state: 'queued', seq: 2 }
    sock().event('session.operationChanged', op) // may clear the first echo before the reply
    await reply(Methods.SessionSubmit, op)
    expect(await sending).toBe(true)
    expect(tab.operations?.get(op.operationId)?.state).toBe('queued')
    expect(pending(Methods.OperationsGet)).toBeTruthy()
    expect(ui.ui.toasts.some(t => /Queued for the next turn|已排入下轮队列/.test(t.text))).toBe(busy)
  })

  it('shows queued Codex input in the transcript and retires each bubble by operation ID', async () => {
    const { tab, store, reply, submitId, sock, count } = await routeSetup({ busy: true, source: route.backendId })
    const { mount } = await import('@vue/test-utils')
    const { default: Transcript } = await import('@/features/transcript/TranscriptView.vue')
    const w = mount(Transcript, { props: { session: tab.session, items: [] } })
    const bubbles = () => w.findAll('[data-testid="queued-message"]').map(b => b.text())
    const queue = async (withImage: boolean) => {
      const images = withImage ? [{ mimeType: 'image/png', data: 'AAAA' }] : undefined
      const sending = store.send(tab.id, 'same text', { images })
      const op = { logicalId: 'L', operationId: submitId(), state: 'queued', seq: 2 }
      sock().event('session.operationChanged', op)
      await reply(Methods.SessionSubmit, op)
      expect(await sending).toBe(true)
      return op
    }
    try {
      const first = await queue(true)
      const second = await queue(false)
      expect(store.isEmptyTab(tab)).toBe(false)
      expect(bubbles()).toEqual(['same text', 'same text'])
      expect(w.find('[data-testid="image-thumb"]').exists()).toBe(true)
      sock().event('session.operationChanged', { ...first, state: 'accepted', seq: 5 })
      await reply(Methods.OperationsGet, first) // stale queued reply
      await w.setProps({ items: [{ role: 'user', id: 'u', text: 'same text' }] })
      expect(w.findAll('[data-role="user"]')).toHaveLength(1)
      expect(bubbles()).toEqual(['same text'])
      expect(w.find('[data-testid="image-thumb"]').exists()).toBe(false)
      sock().event('session.operationChanged', { ...second, state: 'cancelled', seq: 7 })
      await flush()
      expect(bubbles()).toEqual([])
      expect(tab.draft).toBe('same text')
      expect(count()).toBe(2)
    } finally { w.unmount() }
  })

  it('reads queued text after reload only for the matching session and pending IDs', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'queued-input'), JSON.stringify({
      mine: { logicalId: 'L', text: 'saved message' },
      other: { logicalId: 'other', text: 'wrong session' },
      old: { logicalId: 'L', text: 'stale message' },
    }))
    const pendingOperations = ['mine', 'other'].map(operationId => ({ logicalId: 'L', operationId, state: 'queued' }))
    const queuedPreviews = { mine: { text: 'short…' }, other: { text: 'from TUI', imageCount: 1 } }
    const { tab, reply } = await routeSetup({ pendingOperations, queuedPreviews, queuePaused: true }, { keepStorage: true })
    const { mount } = await import('@vue/test-utils')
    const { default: Queued } = await import('@/features/transcript/QueuedMessages.vue')
    const w = mount(Queued, { props: { tab } })
    try {
      expect(w.findAll('[data-testid="queued-message"]')).toHaveLength(2)
      expect(w.text()).toContain('saved message')
      expect(w.text()).toContain('from TUI')
      expect(w.text()).toMatch(/1 image|1 张图片/)
      expect(w.text()).not.toMatch(/wrong session|stale message|short…/)
      await w.findAll('[data-testid="queue-cancel"]')[1].trigger('click')
      expect((await reply(Methods.SessionCancelPending, {})).params).toEqual({session:'h',operationId:'other'})
      await w.get('[data-testid="queue-resume"]').trigger('click')
      expect((await reply(Methods.SessionResumePending, {})).params).toEqual({session:'h'})
    } finally { w.unmount() }
  })

  it('keeps routine receipts out of the composer without losing stop or cancel state',async () => {
    const ops = ['accepted','send_attempting','registered','queued'].map(state => ({logicalId:'L',operationId:'id-'+state,state}))
    const {tab,store} = await routeSetup({busy:true,switchState:'waiting',pendingOperations:ops})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).not.toMatch(/id-|Check receipt|查询回执|Pending|待结算/)
      expect(w.text()).toBe('')
      expect(store.pendingOperations(tab)).toHaveLength(4)
    } finally {w.unmount()}
  })

  it.each(['preparing','dispatching','blocked',undefined])('hides switch progress and queries the clicked pending ID (%s)',async switchState => {
    const a = {logicalId:'L',operationId:'A',state:'unknown'}
    const b = {...a,operationId:'B'}
    const {tab,pending,reply} = await routeSetup({switchState,pendingOperations:[a,b]})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).not.toMatch(/Route switch|路由切换/)
      const buttons = w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))
      await buttons[1].trigger('click')
      expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:'B'})
      await reply(Methods.OperationsGet,{...b,state:'completed'})
      expect(w.text()).not.toMatch(/ · B/)
      expect(w.text()).toMatch(/ · A/)
    } finally {w.unmount()}
  })

  it('explains unsupported image input and keeps the draft without retrying', async () => {
    const { tab, store, fail, count, ui } = await routeSetup()
    const sent = store.send(tab.id, 'look', { images: [{ mimeType: 'image/png', data: 'eA==' }] })
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_images')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/accepts images|支持图片/)
    expect(count()).toBe(1)
  })

  it('restores a pre-registration rejection and permits another explicit submit',async () => {
    const {tab,store,fail,reply,submitId,count,ui} = await routeSetup()
    const first = store.send(tab.id,'fresh')
    const old = submitId()
    await fail(Methods.SessionSubmit,'unavailable','reconciliation_required')
    expect(await first).toBe(false)
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('fresh')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/Write blocked|写入被阻止/)
    const retry = store.send(tab.id,tab.draft)
    expect(submitId()).not.toBe(old)
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'accepted'})
    expect(await retry).toBe(true)
    expect(count()).toBe(2)
  })

  it.each(['timeout','not_found','backend'])('sends a fresh input independently of an old receipt lookup (%s)', async outcome => {
    const {store,tab,reply,fail,submitId,pending,sock} = await routeSetup()
    const first = store.send(tab.id,'old body')
    const old = submitId()
    await fail(Methods.SessionSubmit,'unknown')
    await first
    const sent = store.send(tab.id,'new body')
    expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:old})
    expect(submitId()).not.toBe(old)
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'completed'})
    expect(await sent).toBe(true)
    if (outcome === 'timeout') await vi.advanceTimersByTimeAsync(46_000)
    else await fail(Methods.OperationsGet,outcome)
    expect(sock().sent.filter(f=>f.method===Methods.SessionSubmit).map(f=>(f.params as {text:string}).text)).toEqual(['old body','new body'])
    expect(tab.draft).toBe('')
  })

  it.each(['timeout','unknown'])('offers a read-only receipt check for an own submit with no reply or event (%s)', async outcome => {
    const {tab,store,reply,fail,submitId,pending,count,sock} = await routeSetup()
    const w = await mountRouteStatus(tab)
    const checks = () => w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))
    try {
      const sent = store.send(tab.id,'body')
      const id = submitId()
      await flush()
      expect(w.text()).toBe('') // an in-flight send keeps its working line only
      if (outcome === 'timeout') await vi.advanceTimersByTimeAsync(46_000)
      else await fail(Methods.SessionSubmit,'unknown')
      expect(await sent).toBe(false)
      await flush()
      expect(tab.sending).toBeFalsy()
      expect(store.pendingOperations(tab)).toEqual([]) // local receipt is not membership
      expect(tab.pendingIds?.has(id)).toBeFalsy()
      expect(pending(Methods.OperationsGet)).toBeUndefined() // no automatic poll
      expect(w.text()).toContain(id)
      expect(w.text()).not.toMatch(/Acknowledge|确认知悉|Retrieve input|取回输入/)
      expect(checks()).toHaveLength(1)
      // Another session's receipt is never shown here.
      const own = tab.receipt!
      tab.receipt = {...own,logicalId:'OTHER'}
      await flush()
      expect(checks()).toHaveLength(0)
      tab.receipt = own
      await flush()
      await checks()[0].trigger('click')
      expect(pending(Methods.OperationsGet)?.params).toEqual({operationId:id})
      await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'completed',seq:3})
      await flush()
      expect(w.text()).toBe('')
      expect(tab.receipt).toBeUndefined()
      expect(count()).toBe(1)
      expect(sock().methods()).not.toContain(Methods.OperationsAcknowledge)
    } finally { w.unmount() }
  })

  it('hands a missing local receipt to the existing recovery row and drops it on an authoritative snapshot', async () => {
    const {tab,store,reply,fail,submitId,count} = await routeSetup()
    const w = await mountRouteStatus(tab)
    try {
      const first = store.send(tab.id,'lost')
      const a = submitId()
      await fail(Methods.SessionSubmit,'unknown')
      await first
      await w.findAll('button').find(b=>/Check receipt|查询回执/.test(b.text()))!.trigger('click')
      await fail(Methods.OperationsGet,'not_found')
      await flush()
      expect(tab.missingReceipts?.has(a)).toBe(true)
      expect(w.findAll('button').filter(b=>/Check receipt|查询回执/.test(b.text()))).toHaveLength(1)
      expect(w.text()).toMatch(/Retrieve input|取回输入/)
      // A second unanswered submit; a resubscribe that omits it retires the local row.
      const second = store.send(tab.id,'again')
      await fail(Methods.SessionSubmit,'unknown')
      await second
      await flush()
      expect(w.text()).toMatch(/Outcome unconfirmed|结果未确认/)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await flush()
      expect(w.text()).not.toMatch(/Outcome unconfirmed|结果未确认/)
      expect(count()).toBe(2)
    } finally { w.unmount() }
  })

  it('replaces pending membership on resubscribe; a late lookup cannot resurrect a row', async () => {
    const remote = {operationId:'remote',logicalId:'L',state:'accepted',reason:'terminal_unknown',seq:5}
    const {tab,store,reply,submitId,sock} = await routeSetup({pendingOperations:[remote]})
    const w = await mountRouteStatus(tab)
    try {
      expect(w.text()).toMatch(/Check receipt|查询回执/)
      const check = store.queryReceipt(tab,remote.operationId)
      const sync = store.resubscribe(tab)
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L',activeRoute:'r'}))
      await sync
      await reply(Methods.OperationsGet,remote)
      await check
      sock().event('session.operationChanged',{...remote,state:'queued',seq:2})
      sock().event('session.operationChanged',remote)
      await flush()
      expect(w.text()).not.toMatch(/Check receipt|查询回执/)
      expect(store.pendingOperations(tab)).toEqual([])
      const sent = store.send(tab.id,'after sync')
      await reply(Methods.SessionSubmit,{...remote,reason:undefined,operationId:submitId()})
      expect(await sent).toBe(true)
    } finally { w.unmount() }
  })

  it.each(['gap','overflow'])('offers a read-only retry after %s sync times out',async outcome => {
    const {tab,store,reply,sock,count} = await routeSetup()
    const {mount} = await import('@vue/test-utils')
    const {default:Header} = await import('@/shell/MainHeader.vue')
    const w = mount(Header,{global:{stubs:{HeaderMenu:true}}})
    try {
      sock().event('session.patch',{session:'h',revision:8})
      expect(tab.phase).toBe('subscribing')
      await flush()
      expect(w.find('[data-testid="tab-state"]').exists()).toBe(false)
      if (outcome === 'overflow') {
        for (let i=0; i<200; i++) sock().event('session.patch',{session:'h',revision:9+i})
        expect(store._bufferedPatches(tab.id)).toHaveLength(0)
        expect(tab.phase).toBe('subscribing')
        await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L'}))
        await vi.advanceTimersByTimeAsync(1_000)
        expect(w.find('[data-testid="tab-state"]').exists()).toBe(false)
      }
      await vi.advanceTimersByTimeAsync(46_000)
      await flush()
      expect(store._bufferedPatches(tab.id)).toHaveLength(0)
      expect(tab.phase).toBe('sync-failed')
      // Account for the stale request in the fake server's reply queue.
      await reply(Methods.SessionSubscribe,snapshot('h',8,[],{logicalId:'L'}))
      await w.findAll('button').find(b=>/Retry sync|重新同步/.test(b.text()))!.trigger('click')
      await reply(Methods.SessionSubscribe,snapshot('h',210,[],{logicalId:'L'}))
      expect(tab.phase).toBe('ready')
      expect(count()).toBe(0)
    } finally { w.unmount() }
  })

  it('discards an overflowing replay and retries only after the outstanding subscription returns', async () => {
    const {tab, store, sock, reply, pending} = await routeSetup()
    const patch = (revision: number) => sock().event('session.patch', {session:'h', revision})
    patch(3)
    for (let i = 4; i <= 203; i++) patch(i)
    expect(store._bufferedPatches(tab.id)).toHaveLength(0)
    void store.resubscribe(tab)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    await reply(Methods.SessionSubscribe, snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(1)
    expect(tab.phase).toBe('subscribing')
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(1_000)
    patch(204)
    await reply(Methods.SessionSubscribe, snapshot('h',203,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(204)
    expect(tab.phase).toBe('ready')
  })

  it('backs off across replay gaps and window resets without resending unknown input', async () => {
    const {tab, store, sock, reply, fail, count, pending, submitId} = await routeSetup()
    const sent = store.send(tab.id, 'run once')
    const op = {operationId:submitId(), logicalId:'L', state:'unknown'}
    await fail(Methods.SessionSubmit,'unknown')
    expect(await sent).toBe(false)
    const snap = (rev: number) => snapshot('h',rev,[],{logicalId:'L', pendingOperations:[op]})
    sock().event('session.patch',{session:'h',revision:4})
    sock().event('session.patch',{session:'h',revision:6})
    await reply(Methods.SessionSubscribe,snap(4))
    expect(tab.phase).toBe('subscribing')
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    sock().event('session.patch',{session:'h',revision:7,windowReset:true})
    await reply(Methods.SessionSubscribe,snap(6))
    await vi.advanceTimersByTimeAsync(250)
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    await reply(Methods.SessionSubscribe,snap(7))
    expect(tab.phase).toBe('ready')
    expect(tab.snapshot?.revision).toBe(7)
    expect(store.pendingOperations(tab)).toEqual([op])
    expect(count()).toBe(1)
  })

  it('uses one subscription per window reset and replays the live suffix', async () => {
    const {tab, sock, reply} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:2,windowReset:true})
    for (let revision=3; revision<=120; revision++) sock().event('session.patch',{session:'h',revision})
    await reply(Methods.SessionSubscribe,snapshot('h',5,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(120)
    sock().event('session.patch',{session:'h',revision:2,windowReset:true})
    await vi.advanceTimersByTimeAsync(5_000)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    expect(tab.phase).toBe('ready')
  })

  it('coalesces a burst of live resets after a successful recovery', async () => {
    const {tab, sock, reply, pending} = await routeSetup()
    const reset = (revision: number) => sock().event('session.patch',{session:'h',revision,windowReset:true})
    reset(2)
    await reply(Methods.SessionSubscribe,snapshot('h',2,[],{logicalId:'L'}))
    for (let i = 3; i <= 200; i++) reset(i)
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(250)
    await reply(Methods.SessionSubscribe,snapshot('h',200,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(200)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(3)
  })

  it('waits for a superseded request before subscribing a replacement handle', async () => {
    const {tab, sock, reply} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    sock().event('session.closed',{session:'h'})
    await reply(Methods.SessionOpen,{session:{session:'new',logicalId:'L'}})
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(1)
    await reply(Methods.SessionSubscribe,snapshot('new',4,[],{logicalId:'L'}))
    expect(tab.snapshot?.revision).toBe(4)
  })

  it.each(['permission_denied','history_too_large','identity'])('reports %s instead of retrying a broken replay', async error => {
    const {tab, sock, reply, fail, ui} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    for (let revision=4; revision<=140; revision++) sock().event('session.patch',{session:'h',revision})
    if (error === 'identity') await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'other'}))
    else await fail(Methods.SessionSubscribe,error)
    expect(ui.ui.toasts.at(-1)?.text).toContain(error === 'identity' ? 'logical identity mismatch' : error)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(tab.phase).toBe('sync-failed')
    expect(tab.snapshot?.revision).toBe(1)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
  })

  it('stops automatic recovery when the daemon closes an oversized subscription', async () => {
    const {tab, sock, reply, ui} = await routeSetup()
    sock().event('session.patch',{session:'h',revision:3})
    sock().event('session.patch',{session:'h',revision:5})
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    sock().event('session.closed',{session:'h',reason:'history_too_large'})
    expect(ui.ui.toasts.some(t => t.text.includes('history_too_large'))).toBe(true)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(tab.phase).toBe('sync-failed')
    expect(tab.snapshot?.revision).toBe(1)
    expect(sock().methods()).not.toContain(Methods.SessionOpen)
    expect(sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(2)
  })

  it.each(['close','disconnect','lost'])('cancels a pending replay retry on %s', async action => {
    const {tab, store, sock, reply, connection} = await routeSetup()
    const socket = sock()
    socket.event('session.patch',{session:'h',revision:3})
    socket.event('session.patch',{session:'h',revision:5})
    await reply(Methods.SessionSubscribe,snapshot('h',3,[],{logicalId:'L'}))
    expect(tab.phase).toBe('subscribing')
    if (action === 'close') store.closeSession(tab.id)
    else if (action === 'disconnect') {
      const before = vi.getTimerCount()
      connection.disconnect(true)
      expect(vi.getTimerCount()).toBeLessThan(before)
    } else {
      socket.event('session.closed',{session:'h'})
      await reply(Methods.SessionOpen,{session:{session:'new',logicalId:'L'}})
      await reply(Methods.SessionSubscribe,snapshot('new',1,[],{logicalId:'L'}))
      expect(tab.session).toBe('new')
    }
    await vi.advanceTimersByTimeAsync(5_000)
    expect(socket.sent.filter(f => f.method === Methods.SessionSubscribe && (f.params as {session:string}).session === 'h')).toHaveLength(2)
  })

  it('acknowledges only the confirmed ID and does not submit or resume',async () => {
    const op = {operationId:'uncertain',logicalId:'L',state:'unknown'}
    const {store,tab,reply,count,connection,sock} = await routeSetup({pendingOperations:[op]})
    tab.receipt = op
    const ack = store.acknowledgeReceipt(tab,op.operationId,connection.connection.generation)
    expect((await reply(Methods.OperationsAcknowledge,{...op,state:'acknowledged'})).params).toEqual({operationId:'uncertain'})
    await ack
    expect(tab.receipt).toBeUndefined()
    expect(store.pendingOperations(tab)).toEqual([])
    expect(count()).toBe(0)
    expect(sock().methods()).not.toContain(Methods.SessionResumePending)
  })

  it('submits the displayed settings during refresh and restores a stale speed refusal without retry', async () => {
    const { store, tab, sock, pending, reply, fail, count } = await routeSetup({ activeThinking: 'high' })
    const { rememberSpeed } = await import('@/stores/routes')
    const { loadPreview } = await import('@/stores/modelPreviews')
    rememberSpeed(route, 'fast')
    const refresh = loadPreview(tab, true)
    const images = [{ mimeType: 'image/png', data: 'AQID' }]
    const sent = store.send(tab.id, 'look', { images })
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
      session: 'h', intent: 'next', text: 'look', routeId: 'r', thinking: 'high', speed: 'fast', images,
    })
    await reply(Methods.SessionModels, { ...preview, routes: [{ ...route, speeds: ['normal'] }] })
    await refresh
    await fail(Methods.SessionSubmit, 'unavailable', 'unsupported_speed')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('look')
    expect(tab.receipt).toBeUndefined()
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toEqual(images)
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(sock().methods().filter(m => m === Methods.SessionModels || m === Methods.ModelsPreview)).toEqual([Methods.SessionModels])
    expect(count()).toBe(1)
  })

  it.each(['binding_closing','settings_pending','unlocated_cwd','identity_pending','history_unavailable','binding_changed','model_catalog_timeout','history_checkpoint_unverified','not_primary_store','unverified_identity'])('returns body and RAM images on explicit admission refusal: %s',async reason => {
    const {tab,store,fail,count,pending} = await routeSetup()
    const images = [{mimeType:'image/png',data:'AAAA'}]
    const sent = store.send(tab.id,'my message',{images})
    await fail(Methods.SessionSubmit,'unavailable',reason)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('my message')
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toEqual(images)
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(count()).toBe(1)
  })

  it.each(['no such session','session closed'])('restores on a missing submit handle: %s',async message => {
    const {tab,store,fail,count,pending} = await routeSetup()
    const sent = store.send(tab.id,'not dispatched')
    await fail(Methods.SessionSubmit,'not_found','',message)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('not dispatched')
    expect(pending(Methods.OperationsGet)).toBeUndefined()
    expect(count()).toBe(1)
  })

  it('does not restore on an opaque submit not_found and lookup miss', async () => {
    const {tab,store,fail,count,submitId} = await routeSetup()
    const sent = store.send(tab.id,'ambiguous',{images:[{mimeType:'image/png',data:'AAAA'}]})
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    expect(await sent).toBe(false)
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.draft).toBe('')
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toBeUndefined()
    const queue = await import('@/stores/queuedInput')
    expect(queue.queuedIds('L')).toEqual([id])
    tab.draft = 'later'
    queue.recoverMissingInput(tab, id)
    queue.recoverMissingInput(tab, id)
    expect(tab.draft).toBe('ambiguous\nlater')
    expect(queue.returned[tab.id]).toEqual([{mimeType:'image/png',data:'AAAA'}])
    expect(queue.queuedIds('L')).toEqual([])
    expect(count()).toBe(1)
  })

  describe('first send before submit', () => {
    const image = { id: 'one', name: 'first.png', size: 3, mimeType: 'image/png', data: 'AQID' }
    const key = storageKey('daemon', URL, 'views:v3')
    function expectNoReplay(sock: FakeSocket) {
      for (const method of [Methods.ModelsPreview, Methods.OperationsGet, Methods.SessionNew, Methods.SessionSubmit]) {
        expect(sock.methods()).not.toContain(method)
      }
    }
    function expectCreationLookup(sock: FakeSocket, operationId: string) {
      expect(sock.methods().filter(m => m.startsWith('session.') || m === Methods.ModelsPreview || m === Methods.OperationsGet))
        .toEqual([Methods.OperationsGet])
      expect(sock.request(Methods.OperationsGet)?.params).toEqual({ operationId })
    }
    async function start(text = 'first') {
      const env = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const tab = env.store.newDraft('/p')
      state.updateImages(tab, [image])
      const { submit } = await import('@/features/composer/actions')
      await declareModels(tab, [route], 'r')
      const sent = submit(tab, text)
      expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
      expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/p', creationId: tab.creationId, routeId: 'r' })
      return { ...env, state, tab, sent, submit }
    }

    const projects = [{ name: 'Alpha', cwd: '/alpha' }, { name: 'Beta', cwd: '/beta' }]
    const checkout = { projectCwd: '/alpha', cwd: '/alpha-tree' }

    it('does not send restored New input at the daemon default while projects are loading', async () => {
      const first = await bootTestPage({}, { projects })
      first.workspace.selectProject(projects[1])
      first.sessions.newDraft().draft = 'for Beta'
      first.connection.disconnect()

      const page = await installTestPage(true)
      await connectTestDaemon(page.connection, page.sock, { defaultCwd: '/default' })
      const { reply, pending } = trackRequests(page.sock)
      await reply(Methods.SessionsLive, { sessions: [] })
      const draft = page.sessions.activeTab.value!
      expect(draft).toMatchObject({ cwd: '', draft: 'for Beta' })
      const sent = page.sessions.send(draft.id, draft.draft)
      await reply(Methods.ProjectsList, { projects })
      expect(pending(Methods.SessionNew)).toBeUndefined()
      expectNoReplay(page.sock())
      expect(await sent).toBe(false)
      expect(draft).toMatchObject({ cwd: '/beta', draft: 'for Beta', sending: false })

      await declareModels(draft, [route], 'r')
      const retry = page.sessions.send(draft.id, draft.draft)
      expect(pending(Methods.ModelsPreview)).toBeUndefined()
      expect(pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/beta' })
      page.connection.disconnect()
      await retry
    })

    it.each(['unknown', 'refusal'])('keeps the original checkout across project selection and reload on %s', async phase => {
      const first = await bootTestPage({}, { projects })
      const draft = first.sessions.newDraft()
      expect(first.sessions.setDraftWorktree(draft, checkout.cwd)).toBe(true)
      await declareModels(draft, [route], 'r')
      const sent = first.sessions.send(draft.id, 'for Alpha')
      expect(first.pending(Methods.ModelsPreview)).toBeUndefined()
      expect(first.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      first.workspace.selectProject(projects[1])
      await flush()
      if (phase === 'refusal') await first.fail(Methods.SessionNew, 'bad_request')
      const saved = JSON.parse(localStorage.getItem(key)!)
      expect(saved.fresh).toBeUndefined()
      expect(saved.creations).toMatchObject([{ ...checkout, data: { draft: 'for Alpha' } }])
      if (phase === 'refusal') expect(saved.creations[0].data.receipt).toBeUndefined()
      else expect(saved.creations[0].data.receipt).toMatchObject({ operationId: draft.creationId, state: 'creating' })
      first.connection.disconnect()
      expect(await sent).toBe(false)

      const page = await bootTestPage({}, { projects, keepStorage: true })
      const recovered = page.sessions.sessions.tabs.find(t => t.draft === 'for Alpha')!
      if (phase === 'unknown') {
        expect(page.pending(Methods.OperationsGet)?.params).toEqual({ operationId: draft.creationId })
        await page.reply(Methods.OperationsGet, { operationId: draft.creationId, logicalId: '', state: 'not_written' })
        expect(page.sock().methods().filter(m => m.startsWith('session.') || m === Methods.ModelsPreview)).toEqual([])
      } else expectNoReplay(page.sock())
      expect(recovered).toMatchObject({ ...checkout, sending: false, creationReleased: true })
      expect(recovered.receipt).toBeUndefined()
      expect(page.sessions.newDraft()).toMatchObject({ cwd: '/beta', draft: '' })
      await declareModels(recovered, [route], 'r')
      const retry = page.sessions.send(recovered.id, recovered.draft)
      expect(page.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      page.connection.disconnect()
      await retry
    })

    async function creationPage() {
      // Module resets share one window; only hide the page under test.
      const listeners = vi.spyOn(window, 'addEventListener')
      const first = await bootTestPage({}, { projects })
      const hides = listeners.mock.calls.filter(([name]) => name === 'pagehide')
      listeners.mockRestore()
      const hide = (persisted: boolean) => {
        const event = Object.assign(new Event('pagehide'), { persisted })
        for (const [, fn] of hides) if (typeof fn === 'function') fn.call(window, event)
      }
      const draft = first.sessions.newDraft()
      expect(first.sessions.setDraftWorktree(draft, checkout.cwd)).toBe(true)
      draft.staged.routeId = 'r'
      await declareModels(draft)
      const sent = first.sessions.send(draft.id, 'for Alpha')
      expect(first.pending(Methods.SessionNew)?.params).toMatchObject({ ...checkout, creationId: draft.creationId })
      draft.draft = 'follow-up'
      return { ...first, hide, draft, sent }
    }

    it.each([false, true])('recovers a refused creation for a new owner without replay (newer draft: %s)', async newer => {
      const first = await creationPage()
      if (newer) {
        first.workspace.selectProject(projects[1])
        first.sessions.newDraft().draft = 'newer Beta'
      } else {
        expect(first.sessions.newDraft()).toMatchObject({ cwd: '/alpha', draft: '' })
      }
      await first.fail(Methods.SessionNew, 'bad_request')
      expect(await first.sent).toBe(false)
      first.hide(false)
      sessionStorage.clear()
      const page = await bootTestPage({}, { projects, keepStorage: true })
      expect(page.sessions.newDraft()).toMatchObject(newer
        ? { cwd: '/beta', draft: 'newer Beta' }
        : { cwd: '/alpha', draft: '' })
      const recovered = page.sessions.sessions.tabs.find(t => t.draft === 'for Alpha\nfollow-up')!
      expect(recovered).toMatchObject({ ...checkout, sending: false, creationReleased: true })
      expect(recovered.receipt).toBeUndefined()
      expect(recovered.staged).toEqual({})
      expectNoReplay(page.sock())

      expect(first.draft.draft).toBe(recovered.draft)
      expect(first.sock().methods().filter(m => m === Methods.SessionNew || m === Methods.SessionSubmit)).toEqual([Methods.SessionNew])
      await declareModels(recovered, [route], 'r')
      const retry = page.sessions.send(recovered.id, recovered.draft)
      expect(page.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      page.connection.disconnect()
      await retry
    })

    it('does not release a cached or closed page creation with a receipt', async () => {
      const first = await creationPage()
      first.hide(true)
      sessionStorage.clear()
      const other = await bootTestPage({}, { projects, keepStorage: true })
      expect(other.sessions.sessions.tabs.some(t => t.draft.includes('for Alpha'))).toBe(false)
      expectNoReplay(other.sock())
      expect(first.pending(Methods.SessionNew)?.params).toMatchObject(checkout)
      first.hide(false)
      sessionStorage.clear()
      const page = await bootTestPage({}, { projects, keepStorage: true })
      expect(page.sessions.sessions.tabs.some(t => t.draft.includes('for Alpha'))).toBe(false)
      expectNoReplay(page.sock())
      expect(JSON.parse(localStorage.getItem(key)!).creations).toMatchObject([
        { ...checkout, data: { receipt: { operationId: first.draft.creationId, state: 'creating' } } },
      ])
      first.connection.disconnect()
      await first.sent
    })

    it('keeps creation follow-up text separate from a newer New edit on another page', async () => {
      const first = await bootTestPage({}, { projects })
      const draft = first.sessions.newDraft()
      expect(first.sessions.setDraftWorktree(draft, checkout.cwd)).toBe(true)
      await declareModels(draft, [route], 'r')
      const sent = first.sessions.send(draft.id, 'for Alpha')
      draft.draft = 'follow-up'
      await flush()
      sessionStorage.clear()
      const other = await bootTestPage({}, { projects, keepStorage: true })
      expect(other.sessions.sessions.tabs.some(t => t.draft === 'for Alpha')).toBe(false)
      other.workspace.selectProject(projects[1])
      other.sessions.newDraft().draft = 'newer Beta'
      other.connection.disconnect()
      const views = () => JSON.parse(localStorage.getItem(key)!)
      const newer = views().fresh
      expect(newer.draft).toBe('newer Beta')
      await vi.advanceTimersByTimeAsync(300)
      expect(views().fresh).toEqual(newer)
      expect(views().creations).toMatchObject([{ ...checkout, data: { draft: 'for Alpha\nfollow-up' } }])
      const attempt = views().creations[0]
      expect(attempt.data.receipt).toMatchObject({ operationId: attempt.id, state: 'creating' })
      expect(first.pending(Methods.SessionNew)?.params).toMatchObject({ ...checkout, creationId: attempt.id })
      expect(draft.creationId).toBe(attempt.id)
      expect(views().fresh).toEqual(newer)
      expect(views().creations).toMatchObject([{ ...checkout, data: { receipt: { operationId: draft.creationId } } }])
      await first.fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      expect(views().fresh).toEqual(newer)
      const page = await bootTestPage({}, { projects, keepStorage: true })
      expect(page.sessions.newDraft()).toMatchObject({ cwd: '/beta', draft: 'newer Beta' })
      expect(page.sessions.sessions.tabs.find(t => t.draft === 'for Alpha\nfollow-up')).toMatchObject(checkout)
      expectNoReplay(page.sock())
    })

    it('keeps exact linked input and newer edits on daemon bad_request', async () => {
      const { store, pending, sock, fail } = await setup({ defaultCwd: '/p' })
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const draft = store.newDraft('/p')
      store.setDraftWorktree(draft, '/tree')
      draft.draft = '  exact input\n'
      draft.staged.routeId = 'r'
      state.updateImages(draft, [image])
      await declareModels(draft)
      const sent = submit(draft, draft.draft)
      expect(sock().methods()).not.toContain(Methods.WorktreesList)
      expect(pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/tree', projectCwd: '/p' })
      draft.draft = 'later'
      await fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      expect(store.newDraft('/p')).toBe(draft)
      expect(draft).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: '  exact input\n\nlater', staged: { routeId: 'r' }, sending: false, pending: '' })
      expect(draft.creationId).toBeUndefined()
      expect(draft.receipt).toBeUndefined()
      expect(state.attachmentsOf(draft.id)).toEqual([image])
      const page = await setup({ defaultCwd: '/p' }, true)
      expect(page.store.newDraft()).toMatchObject({ cwd: '/tree', draft: draft.draft, staged: draft.staged })
      expectNoReplay(page.sock())
      expect(store.setDraftWorktree(draft, '/p')).toBe(true)
      expect(sock().methods().filter(m => m === Methods.SessionNew || m === Methods.SessionSubmit)).toEqual([Methods.SessionNew])
    })

    it('sends a worktree draft with its images, then starts clean at the project', async () => {
      const { store, pending, reply, sock } = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const draft = store.newDraft()
      const project = draft.cwd
      state.updateImages(draft, [image])
      const key = state.attachmentKey(draft)
      store.setDraftWorktree(draft, '/tree')
      expect(state.attachmentKey(draft)).toBe(key)
      expect(store.hasWorkspaceDraft.value).toBe(true)
      expect(store.newDraft()).toBe(draft)
      expect(state.attachmentsOf(draft.id)).toEqual([image])
      draft.staged = { routeId: 'r', thinking: 'low' }
      const { rememberSpeed } = await import('@/stores/routes')
      rememberSpeed(route, 'fast')
      await declareModels(draft)
      const sent = submit(draft, 'first')
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      expect(pending(Methods.ModelsPreview)).toBeUndefined()
      expect(await submit(draft, 'duplicate')).toBe(false)
      expect(sock().methods()).not.toContain(Methods.WorktreesList)
      expect(pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/tree', routeId: 'r', thinking: 'low' })
      // A later refresh or preference change must not retarget the first input.
      rememberSpeed(route, 'normal')
      await declareModels(draft, [{ ...route, routeId: 'other', images: false }], 'other')
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      await reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/tree' } })
      await reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/tree' }))
      expect(pending(Methods.SessionModels)).toBeUndefined()
      expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
        text: 'first', routeId: 'r', thinking: 'low', speed: 'fast', images: [{ mimeType: image.mimeType, data: image.data }],
      })
      await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await sent).toBe(true)
      const delivery = [Methods.SessionNew, Methods.SessionSubscribe, Methods.SessionSubmit]
      expect(sock().methods().filter(m => delivery.some(method => method === m))).toEqual(delivery)
      expect(draft.cwd).toBe('/tree')
      expect(draft).not.toHaveProperty('projectCwd')
      expect(store.setDraftWorktree(draft, project)).toBe(false)
      const next = store.newDraft()
      expect(next).toMatchObject({ cwd: project, draft: '', staged: {} })
      expect(next).not.toHaveProperty('projectCwd')
      expect(state.attachmentsOf(next.id)).toEqual([])
    })

    it('keeps edits from another page separate from an unresolved worktree creation', async () => {
      const first = await setup({ defaultCwd: '/p' })
      const tab = first.store.newDraft('/p')
      first.store.setDraftWorktree(tab, '/tree')
      tab.draft = 'original'
      await declareModels(tab, [route], 'r')
      await vi.advanceTimersByTimeAsync(300)
      const second = await setup({ defaultCwd: '/p' }, true)
      const copy = second.store.newDraft('/p')
      expect(copy.draft).toBe('original')
      const sent = first.store.send(tab.id, tab.draft)
      const operationId = tab.creationId
      copy.draft = 'other page'
      await vi.advanceTimersByTimeAsync(300)
      await first.fail(Methods.SessionNew, 'unknown')
      expect(await sent).toBe(false)
      const page = await setup({ defaultCwd: '/p' }, true)
      const fresh = page.store.newDraft('/p')
      expect(fresh).toMatchObject({ cwd: '/tree', draft: 'other page' })
      expect(fresh.receipt).toBeUndefined()
      expect(page.pending(Methods.OperationsGet)?.params).toEqual({ operationId })
      await page.reply(Methods.OperationsGet, { operationId, logicalId: '', state: 'not_written' })
      expect(page.store.sessions.tabs.find(t => t.draft === 'original')).toMatchObject({ cwd: '/tree', creationReleased: true })
      expect(page.store.newDraft('/p')).toBe(fresh)
      expect(page.sock().methods()).not.toContain(Methods.WorktreesList)
      expect(page.sock().methods()).not.toContain(Methods.SessionNew)
      expect(page.sock().methods()).not.toContain(Methods.SessionSubmit)
    })

    it('recovers a refused worktree creation without taking a replacement project draft', async () => {
      const { store, fail } = await setup()
      const first = store.newDraft('/p')
      store.setDraftWorktree(first, '/tree')
      await declareModels(first, [route], 'r')
      const sent = store.send(first.id, 'original')
      store.newDraft('/p').draft = 'replacement'
      await fail(Methods.SessionNew, 'bad_request')
      expect(await sent).toBe(false)
      expect(store.setDraftWorktree(first, '/other')).toBe(false)
      const page = await setup({}, true)
      const recovered = page.store.sessions.tabs.find(t => t.draft === 'original')!
      expect(recovered).toMatchObject({ projectCwd: '/p', cwd: '/tree', creationReleased: true })
      expect(page.store.newDraft('/p').draft).toBe('replacement')
      expect(page.store.newDraft('/tree')).toMatchObject({ cwd: '/tree', draft: 'replacement' })
      expectNoReplay(page.sock())
    })

    it('keeps input editable through a late catalog load and reload without inventing a receipt', async () => {
      const env = await setup()
      const state = await import('@/features/composer/state')
      state.installComposerState()
      const { submit } = await import('@/features/composer/actions')
      const tab = env.store.newDraft('/p')
      state.updateImages(tab, [image])
      tab.draft = 'first'
      const loading = state.loadPreview(tab)
      expect(await submit(tab, tab.draft)).toBe(false)
      expect(tab).toMatchObject({ draft: 'first', sending: false, pending: '' })
      expect(tab.creationId).toBeUndefined()
      expect(tab.receipt).toBeUndefined()
      expect(state.attachmentsOf(tab.id)).toEqual([image])
      await env.reply(Methods.ModelsPreview, preview)
      await loading
      expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
      expect(env.pending(Methods.SessionModels)).toBeUndefined()
      expect(tab.creationId).toBeUndefined()
      expect(tab.receipt).toBeUndefined()
      expect(env.pending(Methods.SessionNew)).toBeUndefined()
      expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
      env.store.setDraft(tab.id, tab.draft + '\nlater edit')
      await vi.advanceTimersByTimeAsync(300)
      expect(localStorage.getItem(key)).toContain('first')
      expect(localStorage.getItem(key)).not.toContain(image.data)
      env.connection.disconnect()
      const page = await setup({}, true)
      expect(page.store.newDraft('/p').draft).toBe('first\nlater edit')
      expectNoReplay(page.sock())
      const restored = page.store.newDraft('/p')
      await declareModels(restored, [route], 'r')
      const retry = page.store.send(restored.id, restored.draft)
      expect(page.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: '/p', routeId: 'r' })
      await page.fail(Methods.SessionNew, 'bad_request')
      expect(await retry).toBe(false)
    })

    it('keeps a separate blank and the original images on creation refusal', async () => {
      const env = await start()
      const blank = env.store.newDraft('/p')
      await flush()
      expect(env.state.attachmentsOf(blank.id)).toEqual([])
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      await env.fail(Methods.SessionNew, 'bad_request')
      expect(await env.sent).toBe(false)
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.store.newDraft('/p')).toBe(blank)
      const page = await setup({}, true)
      expect(page.store.newDraft('/p').draft).toBe('')
      const recovered = page.store.sessions.tabs.find(t => t.draft === 'first')!
      expect(recovered.receipt).toBeUndefined()
      expectNoReplay(page.sock())
      await declareModels(recovered, [route], 'r')
      const retry = page.store.send(recovered.id, recovered.draft)
      expect(page.pending(Methods.SessionNew)?.params).not.toMatchObject({ creationId: env.tab.creationId })
      await page.fail(Methods.SessionNew, 'bad_request')
      await retry
    })

    it.each(['bad_request', 'unknown'])('isolates a routed session.new draft on %s without replay', async code => {
      const env = await start()
      const second = env.store.newDraft('/p')
      expect(env.state.attachmentsOf(second.id)).toEqual([])
      second.draft = 'second'
      expect(localStorage.getItem(key)).toContain('first')
      const id = env.tab.creationId!
      await env.fail(Methods.SessionNew, code)
      expect(await env.sent).toBe(false)
      expect(env.tab.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.store.newDraft('/p')).toBe(second)
      expect(env.sock().methods().filter(m => m.startsWith('session.'))).toEqual([Methods.SessionNew])
      env.connection.disconnect()
      await connectTestDaemon(env.connection, env.sock)
      const first = env.store.sessions.tabs.find(t => t.draft === 'first')!
      expect(env.state.attachmentsOf(first.id)).toEqual([image])
      expect(env.store.newDraft('/p').draft).toBe('second')
      if (code === 'unknown') {
        // Reconnect may query the unresolved creation, but must not replay it.
        expectCreationLookup(env.sock(), id)
        await env.reply(Methods.OperationsGet, { operationId: id, logicalId: 'L', state: 'not_written' })
        expect(env.pending(Methods.SessionNew)).toBeUndefined()
        expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
      } else expectNoReplay(env.sock())
      await declareModels(first, [{ ...route, thinking: [] }], 'r')
      const retry = env.submit(first, first.draft)
      expect(env.pending(Methods.SessionNew)?.params).toEqual({ cwd: '/p', routeId: 'r', creationId: expect.any(String) })
      expect(first.creationId).not.toBe(id)
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, file: '/p/one', cwd: '/p' }))
      expect(first.creationId).toBeUndefined()
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'first', images: [{ data: image.data }] })
      await env.reply(Methods.SessionSubmit, { operationId: first.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await retry).toBe(true)
      expect(env.state.attachmentsOf(first.id)).toEqual([])
    })

    it('keeps the first submit and its images on their bound session after a project change', async () => {
      const env = await start()
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
      const operationId = env.tab.receipt!.operationId
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ operationId, session: 'h', text: 'first' })
      const { setCwd } = await import('@/stores/workspace')
      setCwd('/next')
      await flush()
      const next = env.store.newDraft()
      next.draft = 'newer'
      const nextImage = { ...image, id: 'next', data: 'AgIC' }
      env.state.updateImages(next, [nextImage])
      await env.reply(Methods.SessionSubmit, { operationId, logicalId: 'L', state: 'completed' })
      expect(await env.sent).toBe(true)
      expect(env.store.activeTab.value).toBe(next)
      expect(next).toMatchObject({ cwd: '/next', draft: 'newer' })
      expect(env.state.attachmentsOf(next.id)).toEqual([nextImage])
      expect(env.tab).toMatchObject({ logicalId: 'L', session: 'h', cwd: '/p' })
      expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    })

    it('isolates the first input when session.new releases the slot before a file exists', async () => {
      const env = await start()
      await env.reply(Methods.SessionNew, { session: { session: 'h', logicalId: 'L', cwd: '/p' } })
      const second = env.store.newDraft('/p')
      expect(env.state.attachmentsOf(second.id)).toEqual([])
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...routedMeta, cwd: '/p' }))
      expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'first', images: [{ data: image.data }] })
      await env.reply(Methods.SessionSubmit, { operationId: env.tab.receipt!.operationId, logicalId: 'L', state: 'completed' })
      expect(await env.sent).toBe(true)
    })

    it.each(['quota', 'private'])('keeps a split draft and images across daemons on storage failure: %s', async mode => {
      const text = mode === 'quota' ? 'first' : ''
      const env = await start(text)
      const storage = window.localStorage
      const stale = storage.getItem(key)
      const denied = vi.spyOn(window, 'localStorage', 'get')
      if (mode === 'private') denied.mockImplementation(() => { throw new Error('private mode') })
      else denied.mockReturnValue(Object.create(storage, {
        setItem: { value() { throw new DOMException('full', 'QuotaExceededError') } },
      }))
      try {
        const second = env.store.newDraft('/p')
        second.draft = 'old'
        await vi.advanceTimersByTimeAsync(300)
        second.draft = 'latest'
        await startTestDaemon(env.connection, env.sock, {}, 'ws://127.0.0.1:8766/ws')
        expect(await env.sent).toBe(false)
        expect(storage.getItem(key)).toBe(stale)
        expect(env.store.newDraft('/p').draft).toBe('')
        expect(env.store.sessions.tabs.some(t => t.creationId)).toBe(false)
        await connectTestDaemon(env.connection, env.sock)
        const other = env.store.newDraft('/p')
        expect(other.draft).toBe('latest')
        expect(env.state.attachmentsOf(other.id)).toEqual([])
        const first = env.store.sessions.tabs.find(t => t.creationId)!
        expect(first.draft).toBe(text)
        expect(env.state.attachmentsOf(first.id)).toEqual([image])
        expectCreationLookup(env.sock(), env.tab.creationId!)
      } finally { denied.mockRestore() }
      env.connection.disconnect()
      expect(localStorage.getItem(key)).toContain('latest')
      expect(localStorage.getItem(key)).not.toContain(image.data)
    })

    it('keeps image-only input separate through a same-page disconnect during creation', async () => {
      const env = await start('')
      env.store.newDraft('/p').draft = 'second'
      env.connection.disconnect()
      await env.sent
      expect(localStorage.getItem(key)).not.toContain(image.data)
      await connectTestDaemon(env.connection, env.sock)
      const other = env.store.newDraft('/p')
      await flush()
      expect(other.draft).toBe('second')
      expect(env.state.attachmentsOf(other.id)).toEqual([])
      const first = env.store.sessions.tabs.find(t => t.cwd === '/p' && t !== other)!
      expect(env.state.attachmentsOf(first.id)).toEqual([image])
      expectCreationLookup(env.sock(), env.tab.creationId!)
    })

    it('claims a starting live row once when the draft receives its stable ID', async () => {
      const env = await start()
      const key = storageKey('daemon', URL, 'active')
      const info = { session: 'h', cwd: '/p', status: 'idle', phase: 'starting' }
      env.sock().event('sessions.live', { sessions: [info] })
      await flush()
      expect(env.store.activeTabs.value).toHaveLength(1)
      expect(localStorage.getItem(key)).toBeNull()
      await env.reply(Methods.SessionNew, { session: { ...info, logicalId: 'L', modified: 80 } })
      expect(env.store.activeTabs.value.map(t => t.id)).toEqual([env.tab.id])
      expect(JSON.parse(localStorage.getItem(key)!)).toEqual([{ logicalId: 'L', at: 80 }])
      expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
      env.store.closeSession(env.tab.id)
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L' }))
      expect(await env.sent).toBe(false)
    })

    it('saves pending input on close during the first subscription and ignores its late reply', async () => {
      const env = await start()
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      await env.reply(Methods.SessionNew, { session: target })
      expect(env.pending(Methods.SessionSubscribe)).toBeDefined()
      env.store.closeSession(env.tab.id)
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L', activeRoute: 'r' }))
      expect(await env.sent).toBe(false)
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
      const reopened = env.store.openSession(target)!
      await flush()
      expect(reopened.draft).toBe('first')
      expect(env.state.attachmentsOf(reopened.id)).toEqual([image])
      env.connection.disconnect()
      expect(localStorage.getItem(key)).not.toContain(image.data)
      const page = await setup({}, true)
      expect(page.store.openSession(target)?.draft).toBe('first')
      expectNoReplay(page.sock())
    })

    it.each(['open', 'closed', 'alias'])('preserves both drafts on a delayed bound receipt (target %s)', async mode => {
      const env = await start()
      await env.fail(Methods.SessionNew, 'unknown')
      expect(await env.sent).toBe(false)
      const id = env.tab.creationId!
      const lookup = env.store.queryReceipt(env.tab)
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      const bound = { operationId: id, logicalId: 'L', state: 'bound' }
      const view = mode === 'alias' ? { session: 'h', file: '/p/file', cwd: '/p' } : target
      if (mode === 'alias') await env.reply(Methods.OperationsGet, bound)
      const other = env.store.openSession(view)!
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...view, logicalId: target.logicalId }))
      other.draft = 'later edit'
      const second = { ...image, id: 'two', name: 'second.png' }
      env.state.updateImages(other, [second])
      if (mode === 'closed') env.store.closeSession(other.id)
      if (mode !== 'alias') await env.reply(Methods.OperationsGet, bound)
      if (mode !== 'open') await env.reply(Methods.SessionOpen, { session: target })
      if (mode === 'closed') await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], target))
      await lookup
      const reopened = env.store.openSession(view)!
      expect(reopened.draft).toBe('later edit')
      expect(env.state.attachmentsOf(reopened.id)).toEqual([second])
      expect(env.store.getTab(env.tab.id)?.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
      env.connection.disconnect()
      const page = await setup({}, true)
      expect(page.store.openSession({ ...view, logicalId: target.logicalId })?.draft).toBe('later edit')
      expect(page.store.sessions.tabs.find(t => t.creationId === id)).toMatchObject({ draft: 'first', creationReleased: true })
      expectNoReplay(page.sock())
    })

    it.each(['rejected', 'not_written', 'discarded_empty'])('preserves the other page’s project draft on creation %s', async state => {
      const env = await start()
      const id = env.tab.creationId
      // Another page claims the project slot while the first creation is pending.
      sessionStorage.clear()
      const other = await setup({}, true)
      other.store.newDraft('/p').draft = 'newer project draft'
      await vi.advanceTimersByTimeAsync(300)
      if (state !== 'not_written') other.connection.disconnect()
      await env.fail(Methods.SessionNew, state === 'rejected' ? 'bad_request' : 'unknown')
      expect(await env.sent).toBe(false)
      if (state !== 'rejected') {
        const lookup = env.store.queryReceipt(env.tab)
        await env.reply(Methods.OperationsGet, {operationId:id, logicalId:'L', state, seq:8})
        await lookup
      }
      expect(env.tab.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      env.connection.disconnect()
      if (state === 'not_written') other.connection.disconnect()
      const page = await setup({}, true)
      expect(page.store.newDraft('/p').draft).toBe('newer project draft')
      expect(page.store.sessions.tabs.find(t => t.creationId === id)).toMatchObject({ draft: 'first', creationReleased: true })
      expectNoReplay(page.sock())
    })

    it('defers reusing the project slot if browser storage is unavailable during refusal', async () => {
      const env = await start()
      const id = env.tab.creationId
      const other = await setup({}, true)
      other.store.newDraft('/p').draft = 'saved elsewhere'
      other.connection.disconnect()
      const blocked = vi.spyOn(window, 'localStorage', 'get').mockImplementation(() => { throw new Error('blocked') })
      try {
        await env.fail(Methods.SessionNew, 'bad_request')
        expect(await env.sent).toBe(false)
      } finally { blocked.mockRestore() }
      env.connection.disconnect()
      const page = await setup({}, true)
      expect(page.store.newDraft('/p').draft).toBe('saved elsewhere')
      expect(page.store.sessions.tabs.find(t => t.creationId === id)?.draft).toBe('first')
      expectNoReplay(page.sock())
    })

    it('restores a delayed bound receipt into a free session without submitting', async () => {
      const env = await start()
      await env.fail(Methods.SessionNew, 'unknown')
      await env.sent
      const lookup = env.store.queryReceipt(env.tab)
      const target = { session: 'h', logicalId: 'L', cwd: '/p' }
      await env.reply(Methods.OperationsGet, { operationId: env.tab.creationId, logicalId: 'L', state: 'bound' })
      await env.reply(Methods.SessionOpen, { session: target })
      await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], target))
      await lookup
      expect(env.store.tabByLogicalId('L')).toBe(env.tab)
      expect(env.tab.draft).toBe('first')
      expect(env.state.attachmentsOf(env.tab.id)).toEqual([image])
      expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    })

    it('checks a persisted creation independently of New and does not release it on a lookup miss', async () => {
      localStorage.clear()
      const receipt = { operationId: 'old', state: 'create_unknown', logicalId: '' }
      localStorage.setItem(key, JSON.stringify({ v: 3, creations: [{ cwd: '/p', id: 'old', data: { draft: 'old text', receipt } }] }))
      const page = await setup({}, true)
      expect(page.pending(Methods.OperationsGet)?.params).toMatchObject({ operationId: 'old' })
      await page.fail(Methods.OperationsGet, 'not_found')
      const old = page.store.sessions.tabs.find(t => t.creationId === 'old')!
      expect(page.store.newDraft('/p').draft).toBe('')
      const saved = JSON.parse(localStorage.getItem(key)!)
      expect(saved.fresh).toBeUndefined()
      expect(saved.creations.map((c: {id: string}) => c.id)).toEqual(['old'])
      expect(await page.store.send(old.id, old.draft)).toBe(false)
      expect(page.sock().methods()).not.toContain(Methods.ModelsPreview)
      expect(page.sock().methods()).not.toContain(Methods.SessionNew)
      expect(page.sock().methods()).not.toContain(Methods.SessionSubmit)
    })
  })

  it.each(['not_written', 'discarded_empty'])('releases a draft after definitive creation result %s', async state => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    await declareModels(tab, [route], 'r')
    const sent = env.store.send(tab.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const lookup = env.store.queryReceipt(tab)
    await env.reply(Methods.OperationsGet,{operationId:tab.creationId, logicalId:'L', state, seq:8})
    await lookup
    expect(tab.creationId).toBeUndefined()
    expect(tab.receipt).toBeUndefined()
    expect(tab.draft).toBe('first')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('keeps both drafts across reload when a separate draft predates a no-write receipt', async () => {
    const env = await setup()
    const first = env.store.newDraft('/p')
    await declareModels(first, [route], 'r')
    const sent = env.store.send(first.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const id = first.creationId
    env.store.newDraft('/p').draft = 'second'
    const lookup = env.store.queryReceipt(first)
    await env.reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'not_written'})
    await lookup
    const page = await setup({},true)
    expect(page.store.newDraft('/p').draft).toBe('second')
    const recovered = page.store.sessions.tabs.find(t => t.draft === 'first')!
    await declareModels(recovered, [route], 'r')
    const retry = page.store.send(recovered.id,recovered.draft)
    expect(page.pending(Methods.SessionNew)?.params).not.toMatchObject({creationId:id})
    await page.fail(Methods.SessionNew,'bad_request')
    await retry
  })

  it('withdraws manual retrieval when delivery is confirmed after a lookup miss', async () => {
    const {tab,store,fail,reply,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'not_found')
    await sent
    await fail(Methods.OperationsGet,'not_found')
    expect(tab.missingReceipts?.has(id)).toBe(true)
    const lookup = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state:'accepted'})
    await lookup
    expect(tab.missingReceipts?.has(id)).toBe(false)
    const queue = await import('@/stores/queuedInput')
    queue.recoverMissingInput(tab,id)
    expect(tab.draft).toBe('')
    expect(queue.queuedIds('L')).toEqual([])
  })

  it.each([[false, 'low'], [true, 'low'], [false, undefined]] as const)('steers the accepted turn immediately without speed (cached: %s, effort: %s)', async (cached, activeThinking) => {
    const { store, tab, sock, reply, pending, submitId } = await routeSetup({
      busy: true, intents: ['steer', 'next'], activeThinking, thinking: 'high',
    }, { cached })
    const { rememberSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    const sent = store.send(tab.id, 'redirect', { behavior: 'steer' })
    expect(pending(Methods.SessionSubmit)?.params).toEqual({
      operationId: submitId(), session: 'h', intent: 'steer', text: 'redirect', routeId: 'r', ...(activeThinking ? { thinking: activeThinking } : {}),
    })
    expect(sock().methods()).not.toContain(Methods.SessionModels)
    expect(sock().methods()).not.toContain(Methods.ModelsPreview)
    await reply(Methods.SessionSubmit, { logicalId: 'L', operationId: submitId(), state: 'accepted' })
    expect(await sent).toBe(true)
  })

  it('explicit busy Steer remains strict when only next is offered',async () => {
    const {store,tab,count} = await routeSetup({busy:true,intents:['next']})
    tab.draft = 'steer'
    expect(await store.send(tab.id,'steer',{behavior:'steer'})).toBe(false)
    expect(count()).toBe(0)
    expect(tab.draft).toBe('steer')
  })

  it.each(['accepted','completed'])('settles lost reply by ID (%s), without editing a later identical draft',async state => {
    const {store,tab,reply,fail,count,submitId} = await routeSetup()
    const sent = store.send(tab.id,'original')
    const id = submitId()
    await fail(Methods.SessionSubmit,'unknown')
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('')
    store.setDraft(tab.id,'original')
    const check = store.queryReceipt(tab,id)
    await reply(Methods.OperationsGet,{operationId:id,logicalId:'L',state})
    await check
    expect(tab.draft).toBe('original')
    expect((await import('@/stores/queuedInput')).queuedIds('L')).toEqual([])
    expect(count()).toBe(1)
  })

  it('bounds settled receipts across repeated submits while preserving pending operations', async () => {
    const active = {logicalId:'L',operationId:'running',state:'accepted'}
    const {tab,store,submitId,reply,sock} = await routeSetup({pendingOperations:[active]})
    let last = ''
    for (let i=0; i<384; i++) {
      const sent = store.send(tab.id,'next')
      const op = {logicalId:'L',operationId:submitId(),state:'accepted'}
      await reply(Methods.SessionSubmit,op)
      expect(await sent).toBe(true)
      if (i%2) sock().event('session.operationChanged',{...op,state:'completed'})
      sock().event('session.patch',{session:'h',revision:i+2,meta:{...tab.snapshot!.meta,pendingOperations:[active]}})
      last = op.operationId
    }
    expect(tab.operations!.size).toBeLessThanOrEqual(129)
    expect(tab.operations?.get(last)?.state).toBe('completed')
    expect(store.pendingOperations(tab)).toEqual([active])
  })

  it('keeps unknown input and high-water marks for outstanding RPCs under receipt pressure', async () => {
    const {store,tab,reply,sock,submitId,count} = await routeSetup()
    const sent = store.send(tab.id,'recover me')
    const unknown = {operationId:submitId(),logicalId:'L',state:'unknown',seq:2}
    await reply(Methods.SessionSubmit,unknown)
    expect(await sent).toBe(false)
    sock().event('session.patch',{session:'h',revision:2,meta:{...tab.snapshot!.meta,pendingOperations:[]}})
    const late = store.queryReceipt(tab,'late')
    const next = store.send(tab.id,'next')
    const id = submitId()
    const event = (operationId: string) => sock().event('session.operationChanged',{operationId,logicalId:'L',state:'completed',seq:3})
    event('late')
    event(id)
    for (let i=0; i<400; i++) event(`done-${i}`)
    await reply(Methods.OperationsGet,{operationId:'late',logicalId:'L',state:'accepted',seq:1})
    await late
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'queued',seq:1})
    expect(await next).toBe(true)
    expect(tab.operations!.size).toBeLessThanOrEqual(131)
    expect(tab.operations?.get('late')?.state).toBe('completed')
    expect(tab.operations?.get(id)?.state).toBe('completed')
    sock().event('session.operationChanged',{...unknown,state:'queued',seq:1})
    expect(tab.operations?.get(unknown.operationId)).toEqual(unknown)
    expect(store.pendingOperations(tab)).toEqual([])
    const failed = {...unknown,state:'failed',seq:3,reason:'not_dispatched'}
    sock().event('session.operationChanged',failed)
    sock().event('session.operationChanged',failed)
    expect(tab.draft).toBe('recover me')
    expect(count()).toBe(2)
  })

  it('applies a late query for A without replacing B or restoring A as a draft',async () => {
    const {tab,store,submitId,reply} = await routeSetup()
    const first = store.send(tab.id,'one')
    const a = {operationId:submitId(),logicalId:'L',state:'accepted'}
    await reply(Methods.SessionSubmit,a)
    await first
    const checkA = store.queryReceipt(tab,a.operationId)
    const second = store.send(tab.id,'two')
    const b = {...a,operationId:submitId()}
    await reply(Methods.SessionSubmit,b)
    await second
    await reply(Methods.OperationsGet,{...a,state:'completed'})
    await checkA
    expect(tab.receipt?.operationId).toBe(b.operationId)
    expect(store.pendingOperations(tab).map(o=>o.operationId)).toEqual([b.operationId])
    expect(tab.draft).toBe('')
  })

  it('ignores an early lookup miss while the submit can still register',async () => {
    const {tab,store,submitId,reply,fail} = await routeSetup()
    const sent = store.send(tab.id,'in flight')
    const id = submitId()
    const check = store.queryReceipt(tab,id)
    await fail(Methods.OperationsGet,'not_found')
    await check
    await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'cancelled'})
    await sent
    expect(tab.draft).toBe('in flight')
    expect(tab.receipt).toBeUndefined()
  })

  it.each([true,false])('does not regress a terminal event with late query and submit replies (seq: %s)',async seq => {
    const {store,tab,reply,sock,submitId} = await routeSetup()
    const sent = store.send(tab.id,'one')
    const op = {operationId:submitId(),logicalId:'L'}
    const check = store.queryReceipt(tab,op.operationId)
    sock().event('session.operationChanged',{...op,state:'completed',seq:seq?3:undefined})
    await reply(Methods.OperationsGet,{...op,state:'accepted',seq:seq?2:undefined})
    await reply(Methods.SessionSubmit,{...op,state:'queued',seq:seq?1:undefined})
    await Promise.all([check,sent])
    expect(tab.receipt).toBeUndefined()
    expect(tab.operations?.get(op.operationId)?.state).toBe('completed')
    expect(tab.draft).toBe('')
  })

  it.each(['writer_closed','writer_unavailable'])('does not restore an unknown receipt with reason %s',async reason => {
    const {store,tab,reply,submitId,count} = await routeSetup()
    const sent = store.send(tab.id,'body',{images:[{mimeType:'image/png',data:'AAAA'}]})
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'unknown',reason})
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('')
    expect((await import('@/stores/queuedInput')).returned[tab.id]).toBeUndefined()
    expect(count()).toBe(1)
  })

  const unsentOutcomes = ['cancelled','interrupted_unsent','writer_unavailable','not_dispatched','dispatch_fenced','settings_unconfirmed','not_accepted',
    'writer_closed','handoff_required','route_unavailable','unsupported_images','unsupported_speed','active_route_mismatch','dispatch_paused']
  it.each([...unsentOutcomes,'turn_failed','interrupted','unrecognized'])('recovers only unsent RAM input when storage fails (%s)',async outcome => {
    const {store,tab,reply,submitId,sock,count} = await routeSetup()
    const disk = window.localStorage
    const spy = vi.spyOn(window,'localStorage','get').mockImplementation(()=>{throw new Error('private mode')})
    try {
      const images = [{mimeType:'image/png',data:'AAAA'}]
      const sent = store.send(tab.id,'body',{images})
      const op = {operationId:submitId(),logicalId:'L'}
      await reply(Methods.SessionSubmit,{...op,state:'queued'})
      await sent
      const cancelled = ['cancelled','interrupted_unsent'].includes(outcome)
      const unsent = unsentOutcomes.includes(outcome)
      sock().event('session.operationChanged',{...op,state:cancelled?outcome:'failed',reason:cancelled?'':outcome})
      await flush()
      const { returned } = await import('@/stores/queuedInput')
      expect(spy).toHaveBeenCalled()
      expect(disk.getItem(storageKey('daemon',URL,'queued-input'))).toBeNull()
      expect(returned[tab.id] ?? []).toEqual(unsent?images:[])
      expect(tab.draft).toBe(unsent?'body':'')
      expect(count()).toBe(1)
      expect(tab.receipt).toBeUndefined()
    } finally {spy.mockRestore()}
  })

  it('keeps one first user echo from the Dashboard through creation and delayed history', async () => {
    const {store, reply, pending, sock} = await setup()
    const tab = store.newDraft('/p')
    expect(store.isEmptyTab(tab)).toBe(true)
    await declareModels(tab, [route], 'r')
    const sent = store.send(tab.id, 'hello')
    const check = () => {
      expect(store.isEmptyTab(tab)).toBe(false)
      expect(tab.firstEcho?.text).toBe('hello')
    }
    check()
    expect(pending(Methods.SessionNew)).toBeDefined()
    await reply(Methods.SessionNew,{session:{session:'h',logicalId:'L'}})
    check()
    await reply(Methods.SessionSubscribe,snapshot('h',1,[],{logicalId:'L',activeRoute:'r'}))
    check()
    const operationId = (pending(Methods.SessionSubmit)!.params as {operationId:string}).operationId
    await reply(Methods.SessionSubmit,{operationId,logicalId:'L',state:'accepted',seq:5})
    await sent
    check()
    sock().event('session.patch',{session:'h',revision:2,items:{start:0,items:[{id:'u',role:'user',text:'hello'}]}})
    await flush()
    expect(tab.firstEcho).toBeUndefined()
    expect(tab.snapshot?.items).toHaveLength(1)
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  describe('later idle routed sends keep a user echo until the native item', () => {
    const history = [{id:'a',role:'assistant',text:'a'},{id:'u0',role:'user',text:'hello'},{id:'b',role:'assistant',text:'b'}]
    async function ready() {
      const env = await setup()
      const tab = env.store.openSession({session:'h',logicalId:'L',cwd:'/p'})!
      await env.reply(Methods.SessionSubscribe,{...snapshot('h',1,history,{logicalId:'L',activeRoute:'r'}),itemBase:10})
      await declareModels(tab)
      const user = (rev: number) => env.sock().event('session.patch',{session:'h',revision:rev,items:{start:13,items:[{id:'u1',role:'user',text:'hello',images:[{data:'x',mimeType:'image/png'}]}]}})
      return {...env, tab, user, submitId: () => (env.pending(Methods.SessionSubmit)?.params as {operationId:string}).operationId}
    }

    for (const nativeFirst of [false, true]) it(nativeFirst ? 'native item before ACK' : 'native item after ACK', async () => {
      const {store, tab, reply, sock, user, submitId} = await ready()
      const images = [{data:'x',mimeType:'image/png'}]
      const sent = store.send(tab.id, 'hello', {images})
      expect(tab.firstEcho).toMatchObject({text:'hello', images, from:13})
      await flush()
      const id = submitId()
      expect(tab.firstEcho?.operationId).toBe(id)
      // A real older page with the same text, then a later patch, does not settle it.
      const { loadOlder } = await import('@/stores/sessionHistory')
      const page = loadOlder(tab)
      await reply(Methods.SessionHistory,{revision:1,itemBase:8,items:[{id:'u-old',role:'user',text:'hello'},{id:'x',role:'assistant',text:'x'}]})
      expect(await page).toBe(true)
      expect(tab.snapshot?.itemBase).toBe(8)
      sock().event('session.patch',{session:'h',revision:2,deltas:[{index:12,id:'b',text:'!'}]})
      await flush()
      expect(tab.snapshot?.items.at(-1)?.text).toBe('b!')
      expect(tab.firstEcho?.text).toBe('hello')
      if (nativeFirst) {
        user(3)
        await flush()
        expect(tab.firstEcho).toBeUndefined()
      }
      await reply(Methods.SessionSubmit,{operationId:id,logicalId:'L',state:'accepted',seq:5})
      await sent
      if (!nativeFirst) {
        expect(tab.firstEcho?.text).toBe('hello')
        user(3)
        await flush()
      }
      expect(tab.firstEcho).toBeUndefined()
      expect(tab.snapshot?.items.filter(it => it.role === 'user' && it.text === 'hello')).toHaveLength(3)
    })

    it('replaces a waiting echo on the next send and drops it once its operation leaves pending', async () => {
      const {store, tab, reply, sock, submitId} = await ready()
      const meta = (ops: unknown[], revision: number) => sock().event('session.patch',{session:'h',revision,meta:{...tab.snapshot!.meta,pendingOperations:ops}})
      const sent = store.send(tab.id, 'hello')
      await flush()
      const first = {operationId:submitId(),logicalId:'L',state:'accepted',intent:'next',seq:5}
      await reply(Methods.SessionSubmit,first)
      await sent
      meta([first], 2)
      await flush()
      expect(tab.firstEcho).toMatchObject({operationId:first.operationId, text:'hello'})
      const again = store.send(tab.id, 'again')
      expect(tab.firstEcho).toMatchObject({text:'again', from:13})
      await flush()
      const second = {operationId:submitId(),logicalId:'L',state:'accepted',intent:'next',seq:5}
      // A meta frame published while the submit is in flight does not clear it.
      meta([first], 3)
      await flush()
      expect(tab.firstEcho?.text).toBe('again')
      await reply(Methods.SessionSubmit,second)
      await again
      meta([second], 4)
      await flush()
      expect(tab.firstEcho?.operationId).toBe(second.operationId)
      meta([], 5)
      await flush()
      expect(tab.firstEcho).toBeUndefined()
    })

    it('drops the echo when the input is not sent or only queued', async () => {
      const {store, tab, reply, fail, submitId} = await ready()
      const sent = store.send(tab.id, 'hello')
      await flush()
      await fail(Methods.SessionSubmit,'unavailable','reconciliation_required')
      await sent
      expect(tab.firstEcho).toBeUndefined()
      const queued = store.send(tab.id, 'again')
      await flush()
      expect(tab.firstEcho?.text).toBe('again')
      await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'queued',intent:'next',seq:1})
      await queued
      expect(tab.firstEcho).toBeUndefined()
    })

    it('shows no echo for a steer', async () => {
      const {store, tab} = await ready()
      tab.snapshot!.meta.busy = true
      tab.snapshot!.meta.intents = ['steer']
      void store.send(tab.id, 'hello', {behavior:'steer'})
      expect(tab.firstEcho).toBeUndefined()
    })
  })

  it.each(['idle', 'working'])('restores the viewed %s Pi session and live work, leaving idle drafts and options for later', async status => {
    const first = await routeSetup({ file: '/p/a.jsonl' })
    const idle = first.store.openSession({ session: 'i', logicalId: 'idle', cwd: '/p' })!
    first.store.setDraft(idle.id, 'unsent')
    idle.staged = { routeId: 'later' }
    first.store.activate(first.tab.id)
    await vi.advanceTimersByTimeAsync(300)
    const key = storageKey('daemon', URL, 'views:v3')
    const saved = JSON.parse(localStorage.getItem(key)!)
    expect(saved.viewed).toBe('L')
    expect(saved.logicalTabs).toEqual([{ logicalId: 'L', cwd: first.tab.cwd, file: '/p/a.jsonl' }])
    // Previous versions saved all rows. None of these should force a background reopen.
    saved.logicalTabs.push(...['idle','gone','live'].map(logicalId => ({ logicalId, cwd: '/p' })))
    localStorage.setItem(key, JSON.stringify(saved))
    const { store, reply, pending, sock } = await setup({}, true, [
      { logicalId: 'idle', session: 'i', status: 'idle' },
      { logicalId: 'L', session: 'h', status },
      { logicalId: 'live', session: 'b', status: 'waiting' },
    ])
    expect(store.activeTab.value?.logicalId).toBe('L')
    expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['L', 'live'])
    expect(store.tabByLogicalId('idle')).toBeUndefined()
    expect(pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'L' })
    await reply(Methods.SessionOpen, { session: { logicalId: 'L', session: 'h' } })
    expect(sock().sent.filter(f => f.method === Methods.SessionSubscribe).map(f => f.params)).toMatchObject([{session:'b'}, {session:'h'}])
    const restored = store.openSession({ logicalId: 'idle', session: 'i' })!
    expect(restored.draft).toBe('unsent')
    expect(restored.staged.routeId).toBe('later')
  })

  it('checks background receipts without reopening idle rows or replaying input', async () => {
    localStorage.clear()
    const receipt = { operationId: 'op', logicalId: 'pending', state: 'send_attempting' }
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:pending': { draft: 'later', at: 1, receipt } },
      logicalTabs: ['pending', 'gone'].map(logicalId => ({ logicalId, cwd: '/p' })),
    }))
    const { store, reply, pending } = await setup({}, true)
    expect(pending(Methods.OperationsGet)?.params).toEqual({operationId: 'op'})
    await reply(Methods.OperationsGet, {...receipt, state: 'completed'})
    expect(store.activeTabs.value).toEqual([])
    expect(store.tabByLogicalId('pending')?.draft).toBe('later')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
  })

  async function parkTitles(ids: string[]) {
    const env = await setup()
    for (const logicalId of ids) {
      env.store.openSession({ logicalId, session: logicalId, cwd: '/agent' })
      await env.reply(Methods.SessionSubscribe, snapshot(logicalId, 1, [], { logicalId, cwd: '/agent' }))
    }
    env.store.newDraft()
    await flush()
    env.store.sweep(Date.now() + env.store.IDLE_KEEP_MS + 1)
    expect(env.store.activeTabs.value.map(tab => tab.phase)).toEqual(ids.map(() => 'parked'))
    return env
  }

  it('prunes vanished parked rows but preserves their drafts, untitled rows and unresolved operations', async () => {
    const { store, reply } = await parkTitles(['gone','untitled','pending'])
    store.tabByLogicalId('gone')!.draft = 'unsent'
    store.tabByLogicalId('pending')!.receipt = { operationId: 'op', logicalId: 'pending', state: 'send_attempting' }
    await vi.advanceTimersByTimeAsync(160)
    await reply(Methods.SessionsList, { sessions: [{ logicalId: 'untitled' }] })
    expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['pending','untitled'])
    await vi.advanceTimersByTimeAsync(260)
    const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
    expect(saved.drafts['logical:gone'].draft).toBe('unsent')
    expect(saved.drafts['logical:pending'].receipt.operationId).toBe('op')
  })

  it('does not prune parked tabs from failed, unfiltered or paginated history lookups', async () => {
    const { store, reply, fail, sock } = await parkTitles(['a'])
    await vi.advanceTimersByTimeAsync(160)
    await fail(Methods.SessionsList, 'backend')
    for (const result of [{ sessions: [{ logicalId: 'other' }] }, { sessions: [], next: 'more' }]) {
      sock().event('sessions.changed', {})
      await vi.advanceTimersByTimeAsync(160)
      await reply(Methods.SessionsList, result)
      expect(store.activeTabs.value.map(tab => tab.logicalId)).toEqual(['a'])
    }
    sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    store.activate(store.activeTabs.value[0].id)
    await reply(Methods.SessionsList, { sessions: [] })
    expect(store.activeTab.value?.logicalId).toBe('a')
  })

  it('does not append lost session input to an unrelated worktree draft', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, fresh: { draft: 'feature', projectCwd: '/p', worktree: '/tree' },
      drafts: { 'logical:gone': { draft: 'main only' } },
      viewed: 'gone', logicalTabs: [{ logicalId: 'gone', cwd: '/p' }],
    }))
    const { store, fail } = await setup({ defaultCwd: '/p' }, true)
    await fail(Methods.SessionOpen, 'not_found')
    expect(store.newDraft('/p')).toMatchObject({ draft: 'feature', cwd: '/tree' })
    expect(store.sessions.tabs.find(t => t.draft === 'main only')).toMatchObject({ cwd: '/p', creationReleased: true })
  })

  it('retires a deleted logical session when reopening the viewed tab and recovers its text', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:gone': { draft: 'unsent', at: 1 } },
      viewed: 'gone', logicalTabs: [{ logicalId: 'gone', cwd: '/p' }],
    }))
    const { store, fail } = await setup({}, true)
    await fail(Methods.SessionOpen, 'not_found')
    expect(store.activeTabs.value).toEqual([])
    expect(store.isDraft(store.activeTab.value)).toBe(true)
    expect(store.activeTab.value?.draft).toBe('unsent')
  })

  it('stops loading when reopening is refused while connected, and Retry sync opens it again', async () => {
    localStorage.clear()
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:kept': { draft: 'unsent', at: 1 } },
      viewed: 'kept', logicalTabs: [{ logicalId: 'kept', cwd: '/p' }],
    }))
    const { store, fail, pending, reply } = await setup({}, true)
    await fail(Methods.SessionOpen, 'unavailable')
    const tab = store.activeTab.value!
    expect([tab.logicalId, tab.phase, tab.session, tab.draft]).toEqual(['kept', 'sync-failed', '', 'unsent'])
    // An online timeout is treated the same; no automatic retry.
    void store.resubscribe(tab)
    await flush()
    await fail(Methods.SessionOpen, 'unknown')
    expect(tab.phase).toBe('sync-failed')
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    void store.resubscribe(tab)
    await flush()
    expect((await reply(Methods.SessionOpen, { session: { session: 'h', logicalId: 'kept' } })).params).toEqual({ logicalId: 'kept' })
    expect(pending(Methods.SessionSubscribe)).toBeDefined()
  })

  it('looks up parked titles from another project without reopening or mixing sessions', async () => {
    const { store, pending, reply } = await parkTitles(['a','b'])
    await vi.advanceTimersByTimeAsync(160)
    expect(pending(Methods.SessionsList)?.params).toEqual({ logicalIds: ['b','a'], indexed: true })
    await reply(Methods.SessionsList, { sessions: [
      { logicalId: 'b', firstMessage: 'Second task' }, { logicalId: 'a', name: 'First task' },
      { logicalId: 'unrelated', name: 'Do not use this' },
    ] })
    expect(store.activeTabs.value.map(store.tabTitle)).toEqual(['Second task','First task'])
    expect(pending(Methods.SessionOpen)).toBeUndefined()
    expect(pending(Methods.SessionSubscribe)).toBeUndefined()
  })

  it('requires manual retry with the new binding’s catalog, even for an active route', async () => {
    const { store, tab, sock, pending, reply, count, submitId } = await routeSetup({ bindingEpoch: 1 })
    sock().event('session.patch', { session: 'h', revision: 2, meta: { ...tab.snapshot!.meta, bindingEpoch: 2 } })
    expect(tab.snapshot?.meta).toMatchObject({ bindingEpoch: 2, activeRoute: 'r' })
    expect(await store.send(tab.id, 'keep')).toBe(false)
    expect(tab).toMatchObject({ draft: 'keep', pending: '', sending: false })
    expect(tab.receipt).toBeUndefined()
    expect(sock().methods()).not.toContain(Methods.SessionModels)
    expect(sock().methods()).not.toContain(Methods.ModelsPreview)
    expect(sock().methods()).not.toContain(Methods.SessionNew)
    store.setDraft(tab.id, 'edited')
    await declareModels(tab)
    await flush()
    expect(count()).toBe(0)
    const sent = store.send(tab.id, tab.draft)
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ text: 'edited', routeId: 'r' })
    await reply(Methods.SessionSubmit, { logicalId: 'L', operationId: submitId(), state: 'accepted' })
    expect(await sent).toBe(true)
    expect(count()).toBe(1)
  })

  it('shows the imported model before preview and binds only its exact route on send', async () => {
    const { tab, store, pending, reply, submitId } = await routeSetup({
      source:'cx', phase:'cold', activeRoute:undefined, model:{ provider:'codex', id:'native' }, thinking:'high',
    }, { cached: false })
    const { mount } = await import('@vue/test-utils')
    const { default: Controls } = await import('@/features/composer/ModelControls.vue')
    const w = mount(Controls, { props:{tab} })
    try {
      expect(w.get('[data-testid="model-name"]').text()).toBe('native')
      // The backend is named only once the catalog lists several.
      expect(w.find('[data-testid="model-backend"]').exists()).toBe(false)
      const model = { ...route, backendName:'Original', model:'native', name:'native', thinking:['high'], routeId:'match' }
      const { rememberSpeed } = await import('@/stores/routes')
      rememberSpeed(model, 'fast')
      const routes = [{ ...model, backendId:'other', backendName:'Other', routeId:'wrong' }, model]
      await reply(Methods.SessionModels, { ...preview, current: { provider: 'codex', id: 'native' }, routes, defaultRoute: 'wrong' })
      expect(w.get('[data-testid="model-name"]').text()).toBe('native')
      expect(w.get('[data-testid="model-backend"]').text()).toBe('Original')
      expect(w.get('[data-testid="model-button"]').attributes('title')).toContain('Original · native')
      const images = [{ mimeType: 'image/png', data: 'AQID' }]
      const sending = store.send(tab.id, 'continue', { images })
      expect(pending(Methods.SessionModels)).toBeUndefined()
      expect(pending(Methods.ModelsPreview)).toBeUndefined()
      expect(pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId:'match', thinking:'high', speed:'fast', images })
      await reply(Methods.SessionSubmit, { operationId:submitId(),logicalId:'L',state:'accepted' })
      expect(await sending).toBe(true)
    } finally { w.unmount() }
  })

  it('never substitutes another instance for a missing historical route', async () => {
    const {tab,store,pending} = await routeSetup({
      source:'cx', phase:'cold', activeRoute:undefined, model:{ provider:'codex', id:'same' }, thinking:'high',
    }, { cached: false })
    await declareModels(tab, [{ ...route, backendId:'other', model:'same', thinking:['high'], routeId:'wrong' }])
    const sending = store.send(tab.id,'keep this')
    expect(pending(Methods.SessionModels)).toBeUndefined()
    expect(await sending).toBe(false)
    expect(tab.draft).toBe('keep this')
    expect(tab.receipt).toBeUndefined()
    expect(pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('uses the live title while a logical session is opening instead of exposing its ID', async () => {
    const {store} = await setup({},false,[{logicalId:'opaque',session:'h',status:'working',title:'A real title',file:'',cwd:'/p'}])
    const {summaryTitle} = await import('@/features/sidebar/history')
    const tab = store.activeTabs.value[0]
    expect(store.tabTitle(tab)).toBe('A real title')
    expect(summaryTitle({logicalId:'opaque',file:'',nativeId:'native',cwd:'/p',modified:0})).not.toMatch(/opaque|native/)
  })

  it('keeps a first-turn approval visible before any transcript item', async () => {
    const { tab, store } = await routeSetup({ dialogs: [{ id: 'approval', method: 'confirm', created: 1 }] })
    expect(tab.pending).toBe('')
    expect(tab.snapshot?.items).toEqual([])
    expect(store.isEmptyTab(tab)).toBe(false)
  })

  it.each([
    {intents:['steer','next']},
    {file:'/pi',intents:['next']},
    {intents:['next']},
    {intents:['steer'],file:'/pi'},
    {intents:['steer'],file:'/pi',bindingEpoch:2,thinking:'medium'},
    {intents:['steer'],file:'/pi',activeThinking:'high'},
    {intents:['steer','next'],file:'/pi',activeRoute:''},
    {intents:['next'],file:'/pi',pendingOperations:[{logicalId:'L',operationId:'q',state:'queued',intent:'next'}]},
  ] as const)('queues busy Enter regardless of the snapshot %j',async (fields) => {
    const {tab,reply,submitId,pending} = await routeSetup({busy:true,...JSON.parse(JSON.stringify(fields))})
    const {submit} = await import('@/features/composer/actions')
    if (!tab.snapshot?.meta.activeRoute) tab.staged = { routeId: 'r' }
    const sent = submit(tab,'input')
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({intent:'next'})
    await reply(Methods.SessionSubmit,{operationId:submitId(),logicalId:'L',state:'accepted'})
    await sent
  })

  it('keeps uncertain creation separate from a new blank session; reload does not replay either',async () => {
    const env = await setup()
    const first = env.store.newDraft('/p')
    await declareModels(first, [{ ...route, backendId: 'pi', backendName: 'Pi' }], 'r')
    const sent = env.store.send(first.id,'first')
    await env.fail(Methods.SessionNew,'unknown')
    await sent
    const blank = env.store.newDraft('/p')
    expect(blank.id).not.toBe(first.id)
    expect(blank.draft).toBe('')
    env.store.setDraft(blank.id,'separate')
    await flush()
    await vi.advanceTimersByTimeAsync(300)
    expect(JSON.parse(localStorage.getItem(storageKey('daemon',URL,'views:v3'))!).fresh.draft).toBe('separate')
    const reloaded = await setup({},true)
    expect(reloaded.store.newDraft('/p').draft).toBe('separate')
    expect(reloaded.store.sessions.tabs.find(t=>t.creationId===first.creationId)?.draft).toBe('first')
    expect(reloaded.sock().methods()).not.toContain(Methods.SessionNew)
    expect(reloaded.sock().methods()).not.toContain(Methods.SessionSubmit)
  })
})

describe('guarded session stop', () => {
  const running = { logicalId: 'L', operationId: 'run', state: 'accepted' }
  const queued = { ...running, operationId: 'later', state: 'queued' }
  it('sends the observed epoch and unique accepted operation only on routed abort', async () => {
    const {store, tab, pending, reply} = await routeSetup({bindingEpoch: 0, pendingOperations: [running, queued]})
    tab.receipt = running // duplicate evidence for the same run
    const abort = store.abort(tab.id)
    expect(pending(Methods.SessionAbort)?.params).toEqual({session: 'h', bindingEpoch: 0, operation: 'run'})
    await reply(Methods.SessionAbort, {}); await abort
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
  it.each(['stale_operation', 'stale_binding'])('handles an abort refused as %s without retry or draft/queue changes', async (reason) => {
    const {store, tab, sock, fail, ui} = await routeSetup({bindingEpoch: 2, pendingOperations: [running, queued]})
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
    expect(store.summaryWork.value).toMatchObject([{ logicalId: 'L', status: 'waiting' }])
    store.dismissSummary(store.summaryWork.value[0])
    await live('waiting')
    expect(store.summaryWork.value).toEqual([])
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
    await declareModels(tab, [route], 'r')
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

const URL = 'ws://127.0.0.1:8765/ws'
const unsubscribed = (sock: FakeSocket) => sock.sent.filter((f) => f.method === Methods.SessionUnsubscribe).map((f) => (f.params as { session: string }).session)

/** view loads a saved, idle session and views it. */
async function view(env: Awaited<ReturnType<typeof setup>>, handle: string, over: Record<string, unknown> = {}) {
  const logicalId = 'logical-' + handle
  const tab = env.store.openSession({ session: handle, logicalId })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, items('x'), { logicalId, file: '/s/' + handle + '.jsonl', ...over }))
  return env.store.getTab(tab.id)!
}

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
    await declareModels(draft, [route], 'r')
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
    await declareModels(draft, [route], 'r')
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

describe('saved views and drafts', () => {
  it('keeps another page’s new drafts when an untouched page disconnects', async () => {
    const a = await setup()
    sessionStorage.clear()
    const b = await setup({}, true)
    const session = await view(a, 'shared')
    session.draft = 'session draft'
    a.store.newDraft().draft = 'project draft'
    await vi.advanceTimersByTimeAsync(300)
    a.connection.disconnect()
    b.connection.disconnect()
    const reloaded = await setup({}, true)
    expect(reloaded.store.newDraft().draft).toBe('project draft')
    expect(reloaded.store.openSession({ logicalId: session.logicalId })!.draft).toBe('session draft')
  })

  it('saves new input with its worktree after another page clears the slot, but not the untouched copy', async () => {
    const first = await setup({ defaultCwd: '/p' })
    const original = first.store.newDraft('/p')
    first.store.setDraftWorktree(original, '/tree')
    original.draft = 'old'
    original.staged.routeId = 'r'
    await vi.advanceTimersByTimeAsync(300)
    const second = await setup({ defaultCwd: '/p' }, true)
    const copy = second.store.newDraft('/p')
    expect(copy).toMatchObject({ cwd: '/tree', draft: 'old' })
    first.store.setDraftWorktree(original, '/p')
    original.draft = ''
    original.staged = {}
    await vi.advanceTimersByTimeAsync(300)
    second.store.showHome()
    await vi.advanceTimersByTimeAsync(300)
    const key = storageKey('daemon', URL, 'views:v3')
    expect(JSON.parse(localStorage.getItem(key)!).fresh).toBeUndefined()
    copy.draft = 'new input'
    await vi.advanceTimersByTimeAsync(300)
    first.connection.disconnect()
    const page = await setup({ defaultCwd: '/p' }, true)
    expect(page.store.newDraft('/p')).toMatchObject({ cwd: '/tree', projectCwd: '/p', draft: 'new input', staged: { routeId: 'r' } })
  })


  it('preserves page-private selection across text-only edits to the shared draft', async () => {
    const first = await setup()
    const tab = first.store.newDraft()
    tab.draft = 'original'
    tab.staged = { routeId: 'only-first', thinking: 'high' }
    await vi.advanceTimersByTimeAsync(300)
    const owner = sessionStorage.getItem(storageKey('routeOwner'))!
    sessionStorage.clear()
    const second = await setup({}, true)
    const other = second.store.newDraft('/other')
    expect(other).toMatchObject({ draft: 'original', staged: {} })
    expect(other.staged.routeId).toBeUndefined()
    other.draft = 'edited'
    await vi.advanceTimersByTimeAsync(300)
    first.connection.disconnect()
    sessionStorage.setItem(storageKey('routeOwner'), owner)
    const page = await setup({}, true)
    expect(page.store.newDraft()).toMatchObject({ draft: 'edited', staged: tab.staged })
    expect(page.sock().methods()).not.toContain(Methods.SessionNew)
  })

  it('does not apply a stale worktree switch to another page’s newer text', async () => {
    const first = await setup()
    first.store.newDraft().draft = 'old'
    await vi.advanceTimersByTimeAsync(300)
    const stale = await setup({}, true)
    const draft = first.store.newDraft()
    draft.draft = 'newer'
    await vi.advanceTimersByTimeAsync(300)
    stale.store.setDraftWorktree(stale.store.newDraft(), '/tree')
    await vi.advanceTimersByTimeAsync(300)
    const page = await setup({}, true)
    expect(page.store.newDraft()).toMatchObject({ cwd: draft.cwd, draft: 'newer' })
  })

  it('merges independent edits without restoring a cleared draft or a stale copy', async () => {
    const a = await setup()
    const session = await view(a, 'shared')
    session.draft = 'old'
    a.store.newDraft('/revised').draft = 'original'
    await vi.advanceTimersByTimeAsync(300)
    sessionStorage.clear()
    const b = await setup({}, true)
    session.draft = 'revised'
    a.store.newDraft('/revised').draft = 'newer text'
    await vi.advanceTimersByTimeAsync(300)
    b.store.newDraft('/revised').draft = '' // A stale clear must not remove A's edit.
    await vi.advanceTimersByTimeAsync(300)
    b.connection.disconnect()
    const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
    expect(saved.fresh.draft).toBe('newer text')
    expect(saved.drafts[`logical:${session.logicalId}`].draft).toBe('revised')
    a.connection.disconnect()
    const page = await setup({}, true)
    expect(page.store.newDraft().draft).toBe('newer text')
    expect(page.store.openSession({ logicalId: session.logicalId })!.draft).toBe('revised')
  })

  it.each(['file', 'logical', 'quota'])('permanently deletes another page’s saved session draft by %s', async mode => {
    const a = await setup()
    sessionStorage.clear()
    const b = await setup({},true)
    const target = {session:'s', file:'/s/shared.jsonl', logicalId:'L'}
    if (mode === 'file') {
      a.store.openSession(target)
      await a.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    }
    const tab = b.store.openSession(target)!
    await b.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    tab.draft = 'delete only this'
    b.store.newDraft('/other').draft = 'keep another project'
    await vi.advanceTimersByTimeAsync(300)
    const key = storageKey('daemon', URL, 'views:v3')
    const storage = window.localStorage
    expect(storage.getItem(key)).toContain('delete only this')
    const deny = vi.spyOn(window, 'localStorage', 'get')
    if (mode === 'quota') deny.mockReturnValue(Object.create(storage, {
      setItem: {value() { throw new DOMException('full','QuotaExceededError') }},
    }))
    try {
      a.store.forgetSession(mode === 'file' ? { file: target.file } : { logicalId: target.logicalId })
      if (mode === 'quota') expect(storage.getItem(key)).toContain('delete only this')
      else expect(storage.getItem(key)).not.toContain('delete only this')
    } finally { deny.mockRestore() }
    a.connection.disconnect()
    b.connection.disconnect()
    expect(storage.getItem(key)).not.toContain('delete only this')
    expect(storage.getItem(key)).toContain('keep another project')
  })

  it('a reload starts on the New session with an empty Active list, and brings back drafts by session and daemon', async () => {
    const env = await setup()
    const { store } = env
    const a = await view(env, 'h30')
    store.setDraft(a.id, 'for h30')
    store.newDraft()
    store.setDraft(store.activeTab.value!.id, 'for the project')
    const b = await view(env, 'h31')
    store.setDraft(b.id, 'for h31')
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([b.id, a.id])
    store.newDraft()
    await vi.advanceTimersByTimeAsync(300)
    // Reload: a new page on the same daemon (same pid and start time).
    const env2 = await setup({}, true)
    await flush(10)
    expect(env2.store.activeTabs.value).toEqual([])
    const viewed = env2.store.activeTab.value!
    expect(env2.store.isDraft(viewed)).toBe(true)
    expect(viewed.draft).toBe('for the project')
    expect(env2.store.sessions.tabs).toHaveLength(1) // nothing else is loaded
    expect(env2.sock().methods()).not.toContain(Methods.SessionOpen)
    expect(env2.store.openSession({ logicalId: 'logical-h31' })!.draft).toBe('for h31')
    expect(env2.store.openSession({ logicalId: 'logical-h30' })!.draft).toBe('for h30')
  })

  it('loads valid v2 drafts alongside malformed records and ignores obsolete tabs', async () => {
    localStorage.clear()
    sessionStorage.clear()
    const obsolete = JSON.stringify({ tabs: [{ session: 'gone', file: '', draft: 'unsaved: dropped' }] })
    localStorage.setItem(storageKey('daemon', URL, 'tabs'), obsolete)
    localStorage.setItem(storageKey('daemon', URL, 'views:v3'), JSON.stringify({
      v: 3, daemon: { pid: 100, startedAt: 1000 },
      drafts: { 'logical:old': { draft: 'old draft', at: 1 }, junk: 'junk', malformed: { draft: 3 } },
      fresh: { draft: 'old new-session text', at: 1 },
      logicalTabs: ['junk', { logicalId: 7, cwd: null }],
    }))
    const env = await setup({}, true)
    await flush(10)
    const { store } = env
    expect(store.activeTab.value).toBeNull()
    expect(store.newDraft().draft).toBe('old new-session text')
    expect(store.openSession({ logicalId: 'old' })!.draft).toBe('old draft')
    expect(localStorage.getItem(storageKey('daemon', URL, 'tabs'))).toBe(obsolete)
    expect(JSON.stringify(store.sessions.tabs)).not.toContain('unsaved: dropped')
  })
})
