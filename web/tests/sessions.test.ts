import { describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { SessionMeta } from '@/protocol/types'
import { type FakeSocket, bootTestPage, flush, items, snapshot } from './helpers'
import { storageKey } from '@/lib/storage'
import type { Tab } from '@/stores/sessions'
import { URL, setup, routedMeta, declareModels, mountRouteStatus } from './sessions-helpers'

it('starts on one shared local draft without requesting focus or a writer', async () => {
  const { sessions, sock } = await bootTestPage()
  const { ui } = await import('@/stores/ui')
  expect(ui.inputFocus).toBe(0)
  expect(sessions.sharedDraft.value).toMatchObject({ draft: '', phase: 'draft' })
  expect(sessions.sessions.tabs).toEqual([sessions.sharedDraft.value])
  expect(sock().methods()).not.toContain(Methods.SessionNew)
})

it('leaves v2 views intact and keeps the New session draft in memory only', async () => {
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
  expect(next.sessions.newDraft().draft).toBe('')
  expect(localStorage.getItem(oldKey)).toBe(old)
})

it('shares one in-memory draft across projects and resets checkout on project switch', async () => {
  const projects = [{ name: 'Original', cwd: '/p' }, { name: 'Also a project', cwd: '/tree' }]
  const { sessions, workspace, pending, fail } = await bootTestPage({}, { projects })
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

  const { loadPreview } = await import('@/stores/modelPreviews')
  const loading = loadPreview(draft)
  expect(pending(Methods.ModelsPreview)?.params).toEqual({ cwd: '/tree' })
  await fail(Methods.ModelsPreview, 'not_found')
  await loading
  const sent = sessions.send(draft.id, draft.draft)
  expect(pending(Methods.ModelsPreview)).toBeUndefined()
  expect(await sent).toBe(false)
  expect(pending(Methods.SessionNew)).toBeUndefined()
  expect(pending(Methods.SessionSubmit)).toBeUndefined()
  expect(draft.receipt).toBeUndefined()
  expect(draft).toMatchObject({ draft: 'plan', cwd: '/tree' })
  expect(sessions.setDraftWorktree(draft, '/p')).toBe(true)
  expect(draft).not.toHaveProperty('projectCwd')
})

it('does not retarget pending or identified worktree drafts', async () => {
  const { sessions } = await bootTestPage()
  const locked: Partial<Tab>[] = [
    { pending: 'pending' }, { sending: true }, { isolated: true },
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

it('counts only non-empty composer text or images as a workspace draft', async () => {
  const { sessions, workspace } = await bootTestPage()
  const draft = sessions.newDraft()
  workspace.setCwd('/p')
  await flush()
  expect(sessions.activeTab.value).toBe(draft)
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  await vi.advanceTimersByTimeAsync(300)
  const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
  expect(saved).toEqual({ v: 3, drafts: {}, logicalTabs: [] })
  expect(sessions.setDraftWorktree(draft, '/tree')).toBe(true)
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  draft.staged.routeId = 'r'
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  draft.draft = '   \n\t '
  expect(sessions.hasWorkspaceDraft.value).toBe(false)
  draft.draft = 'hello'
  expect(sessions.hasWorkspaceDraft.value).toBe(true)
})

it('never retargets in-flight creation or overwrites the next project’s edits on a late rejection', async () => {
  const { sessions, workspace, pending, fail, sock } = await bootTestPage()
  workspace.setCwd('/p')
  await flush()
  const first = sessions.newDraft()
  sessions.setDraftWorktree(first, '/tree')
  first.draft = 'first'
  await declareModels(first)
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
  expect(status.text()).toBe('')
  await status.setProps({ tab: first })
  expect(status.text()).toBe('')
  expect(sock().methods()).not.toContain(Methods.SessionSubmit)
  status.unmount()
})

it('defaults to New session on reload while keeping New draft memory-only', async () => {
  const { sessions, sock } = await bootTestPage()
  sessions.startDraft()
  sessions.activeTab.value!.draft = 'not sent'
  expect(sock().methods()).not.toContain(Methods.SessionNew)
  await vi.advanceTimersByTimeAsync(300)
  const reload = await bootTestPage({}, { keepStorage: true })
  expect(reload.sessions.isDraft(reload.sessions.activeTab.value)).toBe(true)
  expect(reload.sessions.activeTab.value?.draft).toBe('')
  expect(reload.sessions.hasWorkspaceDraft.value).toBe(false)
  expect(reload.sessions.sessions.tabs).toEqual([reload.sessions.sharedDraft.value])
})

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

  it('shows failed writer guidance on the working line only for the current switch state', async () => {
    const { tab } = await ready({ phase:'failed', error:'writer exited', switchState:'unknown' })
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
      expect(status()).toBe('后端已退出')
      expect(w.get('span[title]').attributes('title')).toContain('writer exited')
      narrow.value = false
      language.value = 'en'
      await flush()
      expect(status()).toBe('Backend exited: writer exited')
      const meta = tab.snapshot!.meta
      tab.snapshot = snapshot('a', 2, [], { ...meta, switchState:'blocked' })
      await flush()
      expect(status()).toBe('Backend exited: writer exited')
      tab.snapshot = snapshot('a', 3, [], { ...meta, switchState:'preparing' })
      await flush()
      expect(status()).toBe('Backend exited: writer exited')
      tab.snapshot = snapshot('a', 4, [], { ...meta, switchState:'' })
      await flush()
      expect(status()).toBe('Backend exited: writer exited · send a new message to continue')
    } finally {
      w.unmount()
      narrow.value = original.narrow
      language.value = original.language
    }
  })

  it('rejects foreign backend routes on an existing session while allowing same-instance model switching', async () => {
    const { store, tab, chooseRoute, sock, pending, reply, submit } = await ready()
    const { submit: send } = await import('@/features/composer/actions')
    const controls = await import('@/features/composer/state')
    controls.composer.previews[controls.previewKey(tab)] = { current: { id: 'm' }, models: [], thinking: '', routes: [source, sourceSecond, target] }
    const n = sock().sent.length

    // Cross-backend route selection on an existing session is refused.
    expect(chooseRoute(tab, target, 'low')).toBe(false)
    expect(tab.staged).toEqual({})
    expect(controls.nextRoute(tab).route?.routeId).toBe(source.routeId)

    // Same-instance model switching remains local to this tab and submits directly.
    expect(chooseRoute(tab, sourceSecond, 'low')).toBe(true)
    expect(controls.nextRoute(tab).route?.routeId).toBe(sourceSecond.routeId)
    expect(sock().sent.length).toBe(n)
    expect(tab.snapshot?.meta.activeRoute).toBe('pi:m')

    const sent = send(tab, 'same instance switch')
    const op = { operationId: submit().operationId, logicalId: 'A', routeId: sourceSecond.routeId, state: 'send_attempting', seq: 2 }
    expect(pending(Methods.SessionSubmit)?.params).toMatchObject({
      session: 'a', routeId: sourceSecond.routeId, thinking: 'low',
    })
    await reply(Methods.SessionSubmit, op)
    expect(await sent).toBe(true)
    expect(tab.logicalId).toBe('A')
    expect(store.pendingOperations(tab)).toEqual([op])

    // Switching back to the active route before sending continues on the original handle.
    expect(chooseRoute(tab, source)).toBe(true)
    expect(tab.staged).toEqual({ routeId: source.routeId, thinking: 'high' })
    expect(sock().methods()).not.toContain(Methods.SessionNew)
  })

  it('restores draft and explains /handoff when the daemon rejects cross-instance submit with handoff_required', async () => {
    const { store, tab, reply, submit, ui } = await ready()
    const sending = store.send(tab.id, 'cross attempt')
    const op = { operationId: submit().operationId, logicalId: 'A', notDelivered: true, state: 'failed', reason: 'handoff_required', seq: 4 }
    await reply(Methods.SessionSubmit, op)
    expect(await sending).toBe(false)
    expect(tab.draft).toBe('cross attempt')
    expect(tab.logicalId).toBe('A')
    expect(ui.ui.toasts.at(-1)?.text).toMatch(/\/handoff/)
  })

  it('fills the single New session draft in place without RouteStatus clutter or touching the source', async () => {
    const { store, tab, sock } = await ready()
    const { composer, installComposerState, updateImages } = await import('@/features/composer/state')
    installComposerState()
    tab.draft = 'source unsent'
    const fresh = store.newDraft('/project')
    fresh.draft = 'old unsent'
    updateImages(fresh, [{ id: 'img-1', name: 'a.png', size: 3, data: 'AQID', mimeType: 'image/png' }])
    expect(store.hasWorkspaceDraft.value).toBe(true)
    store.activate(tab.id)

    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\n'
    const drafted = store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      targetBackend: target.backendId,
    })
    expect(drafted).toBe(fresh)
    expect(store.activeTab.value).toBe(fresh)
    expect(store.isDraft(drafted)).toBe(true)
    expect(drafted.draft).toBe(handoffText)
    expect(composer.attachments[drafted.id] ?? []).toEqual([])
    expect(drafted.staged).toEqual({})
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(tab.draft).toBe('source unsent')
    expect(tab.logicalId).toBe('A')
    expect(sock().methods()).not.toContain(Methods.SessionNew)
    expect(sock().methods()).not.toContain(Methods.SessionSubmit)

    // RouteStatus must show neither "Start a separate blank session" nor "Open handoff draft".
    const draftStatus = await mountRouteStatus(drafted)
    expect(draftStatus.text()).toBe('')
    draftStatus.unmount()

    store.activate(tab.id)
    const sourceStatus = await mountRouteStatus(tab)
    expect(sourceStatus.text()).not.toContain('Open handoff draft')
    sourceStatus.unmount()

    // Clearing the draft text resets handoff metadata and hasWorkspaceDraft.
    expect(store.hasWorkspaceDraft.value).toBe(true)
    store.setDraft(drafted.id, '')
    expect(drafted.handoff).toBeUndefined()
    expect(drafted.handoffBackend).toBeUndefined()
    expect(store.hasWorkspaceDraft.value).toBe(false)
  })

  it('never falls back to the saved source model when the handoff target is unavailable', async () => {
    const env = await ready()
    expect(env.chooseRoute(env.tab, source)).toBe(true)
    const { loadPref } = await import('@/stores/prefs')
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\n'
    const drafted = env.store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      targetBackend: target.backendId,
    })
    expect(drafted.draft).toBe(handoffText)
    expect(drafted.staged.routeId).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)

    // A missing target must not create a session on the source.
    env.store.activate(drafted.id)
    await declareModels(drafted, [source])
    const blocked = env.store.send(drafted.id, handoffText + 'follow up')
    expect(await blocked).toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(drafted.draft).toBe(handoffText + 'follow up')
    expect(env.ui.ui.toasts.at(-1)?.text).toMatch(/\/model/)

    // The recovered target wins even though the source model is preferred.
    await declareModels(drafted, [source, target])
    const sent = env.store.send(drafted.id, handoffText + 'follow up')
    const createdReq = env.pending(Methods.SessionNew)
    expect(createdReq?.params).toMatchObject({ routeId: target.routeId })
    await env.reply(Methods.SessionNew, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await env.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H2', logicalId: 'B', source: target.backendId, phase: 'live', cwd: '/project', activeRoute: target.routeId }, items: [] })
    const firstSubmit = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(firstSubmit.handoff).toBe(true)
    await env.reply(Methods.SessionSubmit, { operationId: firstSubmit.operationId, logicalId: 'B', state: 'accepted', seq: 5 })
    expect(await sent).toBe(true)
    expect(drafted.handoffBackend).toBeUndefined()
    expect(loadPref('lastRoute', '', 'daemon')).toBe(source.routeId)

    // Second ordinary turn on the created session must not pass handoff=true.
    await declareModels(drafted, [target])
    const follow = env.store.send(drafted.id, 'normal follow-up')
    const secondSubmit = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(secondSubmit.handoff).toBeUndefined()
    await env.reply(Methods.SessionSubmit, { operationId: secondSubmit.operationId, logicalId: 'B', state: 'accepted', seq: 6 })
    expect(await follow).toBe(true)

    // Ordinary New drafts whose text starts with the same Markdown headings are NOT misclassified as handoffs.
    const ordinary = env.store.newDraft('/project')
    env.store.activate(ordinary.id)
    await declareModels(ordinary, [source])
    const ordinarySend = env.store.send(ordinary.id, handoffText + 'ordinary message')
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ routeId: source.routeId })
    await env.reply(Methods.SessionNew, { session: { session: 'H3', logicalId: 'C', cwd: '/project' } })
    await env.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H3', logicalId: 'C', source: source.backendId, phase: 'live', cwd: '/project', activeRoute: source.routeId }, items: [] })
    const ordinarySubmit = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(ordinarySubmit.handoff).toBeUndefined()
    await env.reply(Methods.SessionSubmit, { operationId: ordinarySubmit.operationId, logicalId: 'C', state: 'accepted', seq: 7 })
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
      targetBackend: target.backendId,
      background: true,
    })
    expect(store.activeTab.value).toBe(tab)
    expect(ui.ui.inputFocus).toBe(focusBefore)
    expect(drafted.draft).toBe(handoffText)
    expect(tab.logicalId).toBe('A')
  })

  it('preserves handoff target and metadata across a blocked send, session.new failure, post-create failure, reload, and receipt reconciliation', async () => {
    const first = await setup({}, true)
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nold\n\n## Current Request\n\ncontinue'
    const drafted = first.store.openHandoffDraft({
      cwd: '/project',
      draft: handoffText,
      targetBackend: target.backendId,
    })

    // 1. A missing target must leave the New draft intact.
    await declareModels(drafted, [source])
    const blocked = first.store.send(drafted.id, handoffText)
    expect(first.pending(Methods.SessionNew)).toBeUndefined()
    expect(await blocked).toBe(false)
    expect(drafted.receipt).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)

    // 1b. A session.new failure returns to New draft while preserving handoff metadata.
    await declareModels(drafted, [source, target])
    const refusedCreate = first.store.send(drafted.id, handoffText)
    // Clearing composer input while session.new is in flight must not wipe handoffBackend.
    first.store.setDraft(drafted.id, '')
    await first.fail(Methods.SessionNew, 'unavailable', 'reconciliation_required')
    expect(await refusedCreate).toBe(false)
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(drafted.draft).toBe(handoffText)

    // 1c. An unconfirmed/unknown session.new failure also restores draft and handoffBackend without locking.
    const failedCreate = first.store.send(drafted.id, handoffText)
    await first.fail(Methods.SessionNew, 'unavailable', 'creation_unconfirmed')
    expect(await failedCreate).toBe(false)
    expect(drafted.receipt).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(drafted.draft).toBe(handoffText)

    // 2. session.new succeeds, then session.subscribe fails before first submit:
    // logical session draft must persist handoff=true across reload.
    await declareModels(drafted, [source, target])
    first.store.activate(drafted.id)
    const subscribeFails = first.store.send(drafted.id, handoffText)
    await first.reply(Methods.SessionNew, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await first.fail(Methods.SessionSubscribe, 'unavailable')
    expect(await subscribeFails).toBe(false)
    expect(drafted.logicalId).toBe('B')
    expect(drafted.draft).toBe(handoffText)
    expect(drafted.handoff).toBe(true)
    expect(drafted.handoffBackend).toBeUndefined()
    first.connection.disconnect()

    const afterReload = await setup({}, true)
    const reopened = afterReload.store.openSession({ logicalId: 'B', cwd: '/project' })!
    await afterReload.reply(Methods.SessionOpen, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await afterReload.reply(Methods.SessionSubscribe, { revision: 1, meta: { session: 'H2', logicalId: 'B', source: target.backendId, phase: 'live', cwd: '/project', activeRoute: target.routeId }, items: [] })
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)

    // Unknown delivery restores the handoff without waiting for a refusal.
    await declareModels(reopened, [target])
    const lostSend = afterReload.store.send(reopened.id, handoffText)
    const submit1 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit1.handoff).toBe(true)
    expect(reopened.handoff).toBeUndefined()
    await afterReload.fail(Methods.SessionSubmit, 'unknown')
    expect(await lostSend).toBe(false)
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)
    afterReload.store.setDraft(reopened.id, '')

    const checkUnsent = afterReload.store.queryReceipt(reopened, submit1.operationId)
    await afterReload.reply(Methods.OperationsGet, { operationId: submit1.operationId, logicalId: 'B', notDelivered: true, state: 'interrupted_unsent', seq: 2 })
    await checkUnsent
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)

    // A lookup miss is not evidence of non-delivery.
    const missingSend = afterReload.store.send(reopened.id, handoffText)
    const submit2 = afterReload.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(submit2.handoff).toBe(true)
    await afterReload.fail(Methods.SessionSubmit, 'unknown')
    expect(await missingSend).toBe(false)
    expect(reopened.draft).toBe(handoffText)
    expect(reopened.handoff).toBe(true)
    afterReload.store.setDraft(reopened.id, '')

    const checkMissing = afterReload.store.queryReceipt(reopened, submit2.operationId)
    await afterReload.fail(Methods.OperationsGet, 'not_found')
    await checkMissing
    expect(reopened.draft).toBe('')
    expect(reopened.handoff).toBeUndefined()
    const checkAgain = afterReload.store.queryReceipt(reopened, submit2.operationId)
    await afterReload.reply(Methods.OperationsGet, { operationId: submit2.operationId, logicalId: 'B', notDelivered: true, state: 'failed', reason: 'not_accepted' })
    await checkAgain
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
    // Start the handoff before sending another input.
    env.tab.draft = handoffText
    env.tab.handoff = true
    const firstSend = env.store.send(env.tab.id, handoffText)
    const firstReq = env.pending(Methods.SessionSubmit)!.params as { operationId: string; handoff?: boolean }
    expect(firstReq.handoff).toBe(true)
    expect(env.tab.handoff).toBeUndefined()
    await env.reply(Methods.SessionSubmit, { operationId: firstReq.operationId, logicalId: 'A', state: 'send_attempting', seq: 2 })
    expect(await firstSend).toBe(true)

    // The ordinary image submit is in flight when the earlier input is recovered.
    const ordinarySend = env.store.send(env.tab.id, 'ordinary with image', { images: [{ mimeType: 'image/png', data: 'AAAA' }] })
    expect(env.pending(Methods.SessionModels)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ images: [{ mimeType: 'image/png', data: 'AAAA' }] })

    // Rejection restores the first body without affecting the in-flight RPC.
    env.sock().event('session.operationChanged', { operationId: firstReq.operationId, logicalId: 'A', notDelivered: true, state: 'failed', reason: 'not_accepted', seq: 3 })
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
    const op = { operationId: first.submit().operationId, logicalId: 'A', state: 'send_attempting', seq: 2 }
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

describe('session views', () => {
  it('reuses a single view per session and turns the draft into its own view on first send', async () => {
    const env = await setup()
    const { store, reply } = env
    const draft = store.activeTab.value!
    const views = () => store.sessions.tabs.filter(t => !store.isDraft(t))
    expect(views()).toEqual([])
    const a = await view(env, 'h40')
    const b = await view(env, 'h41')
    store.openSession({ session: 'h40' }) // viewed again: not moved, not repeated
    store.newDraft()
    expect(views().map(t => t.id).sort()).toEqual([a.id, b.id].sort())
    await declareModels(draft)
    const sent = store.send(draft.id, 'hello')
    await flush()
    await reply(Methods.SessionNew, { session: { session: 'h42', logicalId: 'L', cwd: '/home/u/proj' } })
    expect(views().map(t => t.id).sort()).toEqual([a.id, b.id, draft.id].sort())
    await reply(Methods.SessionSubscribe, snapshot('h42', 1, [], routedMeta))
    await reply(Methods.SessionSubmit, { operationId: draft.receipt!.operationId, logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    expect(views().map(t => t.session).sort()).toEqual(['h40', 'h41', 'h42'])
  })

  it('removing a view preserves drafts and returns to New session without jumping to a neighbor', async () => {
    const env = await setup()
    const { store, sock } = env
    const shared = store.sharedDraft.value!
    shared.draft = 'separate'
    const a = await view(env, 'h43')
    const b = await view(env, 'h44')
    const c = await view(env, 'h45')
    store.setDraft(b.id, 'keep me')
    store.activate(b.id)
    store.closeSession(b.id)
    expect(store.activeTab.value).toBe(shared)
    expect(store.getTab(b.id)).toBeUndefined()
    expect(unsubscribed(sock())).toEqual(['h44'])
    store.closeSession(a.id)
    expect(store.activeTab.value).toBe(shared)
    store.closeSession(c.id)
    expect(store.activeTab.value).toBe(shared)
    expect(store.sessions.tabs).toEqual([shared])
    expect(shared.draft).toBe('separate')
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

  it('removing a parked view does not issue another unsubscribe', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h48')
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS + 10_000)
    expect(unsubscribed(sock())).toEqual(['h48'])
    expect(store.getTab(tab.id)!.phase).toBe('parked')
    store.closeSession(tab.id)
    expect(store.getTab(tab.id)).toBeUndefined()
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
    await vi.advanceTimersByTimeAsync(300)
    a.connection.disconnect()
    b.connection.disconnect()
    const reloaded = await setup({}, true)
    expect(reloaded.store.openSession({ logicalId: session.logicalId })!.draft).toBe('session draft')
  })

  it('merges independent session draft edits without restoring a cleared draft or a stale copy', async () => {
    const a = await setup()
    const session = await view(a, 'shared')
    session.draft = 'old'
    await vi.advanceTimersByTimeAsync(300)
    sessionStorage.clear()
    const b = await setup({}, true)
    session.draft = 'revised'
    await vi.advanceTimersByTimeAsync(300)
    b.connection.disconnect()
    const saved = JSON.parse(localStorage.getItem(storageKey('daemon', URL, 'views:v3'))!)
    expect(saved.drafts[`logical:${session.logicalId}`].draft).toBe('revised')
    a.connection.disconnect()
    const page = await setup({}, true)
    expect(page.store.openSession({ logicalId: session.logicalId })!.draft).toBe('revised')
  })

  it.each(['file', 'logical', 'quota'])('permanently deletes another page’s saved session draft by %s', async mode => {
    const a = await setup()
    sessionStorage.clear()
    const b = await setup({},true)
    const target = {session:'s', file:'/s/shared.jsonl', logicalId:'L'}
    const kept = {session:'s2', file:'/s/other.jsonl', logicalId:'L2'}
    if (mode === 'file') {
      a.store.openSession(target)
      await a.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    }
    const tab = b.store.openSession(target)!
    await b.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    const other = b.store.openSession(kept)!
    await b.reply(Methods.SessionSubscribe, snapshot('s2', 1, [], kept))
    tab.draft = 'delete only this'
    other.draft = 'keep another session'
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
    expect(storage.getItem(key)).toContain('keep another session')
  })

  it('deletes only confirmed direct subagent drafts, including closed and unloaded views, in one save', async () => {
    const key = storageKey('daemon', URL, 'views:v3')
    const drafts = () => JSON.parse(localStorage.getItem(key)!).drafts
    const parent = { logicalId: 'p', file: '/parent', title: 'Parent' }
    const child = (logicalId: string) => ({ logicalId, delegatedBy: 'p' })
    const first = await setup()
    first.store.openSession(child('cold'))!.draft = 'cold'
    first.store.openSession({ logicalId: 'other', delegatedBy: 'q' })!.draft = 'other'
    first.store.openSession({ logicalId: 'fork' })!.draft = 'ordinary fork'
    first.store.openSession(parent)
    first.connection.disconnect()
    const elsewhere = storageKey('daemon', 'ws://other/ws', 'views:v3')
    const saved = localStorage.getItem(key)!
    localStorage.setItem(elsewhere, saved)

    const page = await setup({}, true)
    const { deleteSession } = await import('@/features/sidebar/actions')
    const storage = await import('@/lib/storage')
    expect(page.store.tabByLogicalId('cold')).toBeUndefined()
    const closed = page.store.openSession(child('closed'))!
    closed.draft = 'closed'
    page.store.closeSession(closed.id)
    const open = page.store.openSession(child('open'))!
    open.draft = 'open'
    await vi.advanceTimersByTimeAsync(300)
    const remove = () => deleteSession(parent, undefined, undefined, 'group')
    const failed = remove()
    await page.fail(Methods.SessionsDelete, 'unavailable', 'delete_unknown')
    await failed
    const done = remove()
    expect(page.pending(Methods.SessionsDelete)?.params).toEqual({ file: '/parent', deleteSubagents: 'group' })
    expect(Object.keys(drafts())).toContain('logical:cold')
    expect(drafts()['logical:closed'].draft).toBe('closed')
    expect(page.store.getTab(open.id)).toBeDefined()
    const before = page.sock().methods().length
    const writes = vi.spyOn(storage, 'tryWriteJSON')
    try {
      await page.reply(Methods.SessionsDelete, {})
      await done
      expect(Object.keys(drafts()).sort()).toEqual(['logical:fork', 'logical:other'])
      expect(page.store.getTab(open.id)).toBeUndefined()
      expect(page.sock().methods().slice(before)).not.toContain(Methods.SessionOpen)
      expect(page.sock().methods().slice(before)).not.toContain(Methods.SessionSubscribe)
      expect(writes.mock.calls.filter(([k]) => k === key)).toHaveLength(1)
    } finally { writes.mockRestore() }
    expect(localStorage.getItem(elsewhere)).toBe(saved)
    expect(page.store.openSession(child('cold'))!.draft).toBe('')
    expect(page.store.openSession(child('closed'))!.draft).toBe('')
  })

  it('checks other pages’ subagent drafts at grouped deletion and preserves unresolved receipts', async () => {
    const page = await setup()
    const { deleteSession } = await import('@/features/sidebar/actions')
    const parent = { logicalId: 'p', file: '/parent', title: 'Parent' }
    const ref = { logicalId: 'remote', delegatedBy: 'p' }
    const closed = page.store.openSession(ref)!
    closed.draft = 'keep'
    page.store.closeSession(closed.id)
    await vi.advanceTimersByTimeAsync(300)
    const pending = page.store.openSession({ logicalId: 'pending', delegatedBy: 'p' })!
    pending.receipt = { operationId: 'local', state: 'unknown', logicalId: 'pending' }
    sessionStorage.clear()
    const other = await setup({}, true)
    other.store.openSession({ logicalId: 'cold', delegatedBy: 'p' })!.draft = 'delete'
    const remote = other.store.openSession(ref)!
    expect(remote.draft).toBe('keep')
    remote.receipt = { operationId: 'remote', state: 'unknown', logicalId: 'remote' }
    other.connection.disconnect()
    const key = storageKey('daemon', URL, 'views:v3')
    expect(localStorage.getItem(key)).toContain('logical:cold')
    const done = deleteSession(parent, undefined, undefined, 'group')
    await page.reply(Methods.SessionsDelete, {})
    await done
    const views = JSON.parse(localStorage.getItem(key)!)
    expect(views.drafts['logical:cold']).toBeUndefined()
    expect(views.drafts['logical:remote']).toMatchObject({ draft: 'keep', receipt: { operationId: 'remote' } })
    expect(views.drafts['logical:pending'].receipt.operationId).toBe('local')
    expect(page.store.getTab(pending.id)?.receipt?.operationId).toBe('local')
    expect(views.logicalTabs.map((tab: Tab) => tab.logicalId).sort()).toEqual(['pending', 'remote'])
  })

  it('a reload on New session restores drafts on demand without looking up visited sessions', async () => {
    const env = await setup()
    const { store } = env
    const a = await view(env, 'h30')
    store.setDraft(a.id, 'for h30')
    store.newDraft()
    store.setDraft(store.activeTab.value!.id, 'for the project')
    const b = await view(env, 'h31')
    store.setDraft(b.id, 'for h31')
    expect(store.activeTab.value).toBe(b)
    store.newDraft()
    await vi.advanceTimersByTimeAsync(300)
    // Reload: a new page on the same daemon (same pid and start time).
    const env2 = await setup({}, true)
    await flush(10)
    expect(env2.sock().methods()).not.toContain(Methods.SessionsList)
    expect(localStorage.getItem(storageKey('daemon', URL, 'active'))).toBeNull()
    const viewed = env2.store.activeTab.value!
    expect(env2.store.isDraft(viewed)).toBe(true)
    expect(viewed.draft).toBe('')
    expect(env2.store.sessions.tabs).toHaveLength(1) // nothing else is loaded
    expect(env2.sock().methods()).not.toContain(Methods.SessionOpen)
    expect(env2.store.openSession({ logicalId: 'logical-h31' })!.draft).toBe('for h31')
    expect(env2.store.openSession({ logicalId: 'logical-h30' })!.draft).toBe('for h30')
  })

  it('loads valid session drafts alongside malformed records and ignores obsolete tabs or fresh drafts', async () => {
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
    expect(store.sharedDraft.value).toMatchObject({ draft: '' })
    expect(store.newDraft()).toBe(store.activeTab.value)
    expect(store.openSession({ logicalId: 'old' })!.draft).toBe('old draft')
    expect(localStorage.getItem(storageKey('daemon', URL, 'tabs'))).toBe(obsolete)
    expect(JSON.stringify(store.sessions.tabs)).not.toContain('unsaved: dropped')
  })
})
