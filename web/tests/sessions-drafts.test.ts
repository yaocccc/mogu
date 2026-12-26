import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { SessionMeta } from '@/protocol/types'
import { storageKey } from '@/lib/storage'
import type { Tab } from '@/stores/sessions'
import { bootTestPage, flush, items, snapshot } from './helpers'
import { URL, declareModels, mountRouteStatus, setup, view } from './sessions-helpers'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

it('starts on Home without creating a tab', async () => {
  const { sessions } = await bootTestPage()
  expect(sessions.activeTab.value).toBeNull()
  expect(sessions.sessions.tabs).toEqual([])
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
  expect(draft.creationId).toBeUndefined()
  expect(draft.receipt).toBeUndefined()
  expect(draft).toMatchObject({ draft: 'plan', cwd: '/tree' })
  expect(sessions.setDraftWorktree(draft, '/p')).toBe(true)
  expect(draft).not.toHaveProperty('projectCwd')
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

it('counts only non-empty composer text or images as a workspace draft', async () => {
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

it('restores navigation to New session or Home while keeping New draft memory-only', async () => {
  const { sessions, sock } = await bootTestPage()
  sessions.startDraft()
  sessions.activeTab.value!.draft = 'not sent'
  expect(sock().methods()).not.toContain(Methods.SessionNew)
  await vi.advanceTimersByTimeAsync(300)
  const reload = await bootTestPage({}, { keepStorage: true })
  expect(reload.sessions.isDraft(reload.sessions.activeTab.value)).toBe(true)
  expect(reload.sessions.activeTab.value?.draft).toBe('')
  reload.sessions.showHome()
  await vi.advanceTimersByTimeAsync(300)
  const home = await bootTestPage({}, { keepStorage: true })
  expect(home.sessions.activeTab.value).toBeNull()
  expect(home.sessions.hasWorkspaceDraft.value).toBe(false)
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
    expect(drafted.creationId).toBeUndefined()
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
    expect(draftStatus.text()).not.toContain('Start a separate blank session')
    expect(draftStatus.text()).not.toContain('Open handoff draft')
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

  it('drops empty released creations from storage and cleans up emptied released creations on switch', async () => {
    const first = await setup()
    const key = storageKey('daemon', URL, 'views:v3')
    localStorage.setItem(key, JSON.stringify({
      v: 3,
      drafts: {},
      creations: [
        { cwd: '/project', id: 'draft-empty', released: true, data: { draft: '', staged: { routeId: target.routeId }, at: 1 } },
        { cwd: '/project', id: 'real-creation-1', released: true, data: { draft: 'still has text', staged: { routeId: source.routeId }, at: 2 } },
      ],
    }))
    first.connection.disconnect()

    const reloaded = await setup({}, true)
    expect(reloaded.store.sessions.tabs.filter(t => t.creationId).map(t => t.creationId)).toEqual(['real-creation-1'])
    const fresh = reloaded.store.newDraft('/project')
    const status = await mountRouteStatus(fresh)
    expect(status.text()).toContain('real-creation-1')
    expect(status.text()).not.toContain('draft-empty')

    const real = reloaded.store.sessions.tabs.find(t => t.creationId === 'real-creation-1')!
    reloaded.store.activate(real.id)
    const realStatus = await mountRouteStatus(real)
    expect(realStatus.text()).toContain('Start a separate blank session')
    reloaded.store.setDraft(real.id, '')
    await flush()
    expect(realStatus.text()).not.toContain('Start a separate blank session')
    realStatus.unmount()
    reloaded.store.activate(fresh.id)
    expect(reloaded.store.sessions.tabs.some(t => t.creationId === 'real-creation-1')).toBe(false)
    await flush()
    expect(status.text()).not.toContain('Review earlier creation')
    status.unmount()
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
      targetBackend: target.backendId,
    })

    // 1. A missing target must leave the New draft intact with no creationId.
    await declareModels(drafted, [source])
    const blocked = first.store.send(drafted.id, handoffText)
    expect(first.pending(Methods.SessionNew)).toBeUndefined()
    expect(await blocked).toBe(false)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.receipt).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)

    // 1b. A pre-write session.new refusal returns to New draft without creationId while preserving handoff metadata.
    await declareModels(drafted, [source, target])
    const refusedCreate = first.store.send(drafted.id, handoffText)
    // Clearing composer input while session.new is in flight must not wipe handoffBackend.
    first.store.setDraft(drafted.id, '')
    await first.fail(Methods.SessionNew, 'unavailable', 'reconciliation_required')
    expect(await refusedCreate).toBe(false)
    expect(drafted.creationId).toBeUndefined()
    expect(drafted.handoffBackend).toBe(target.backendId)
    expect(drafted.handoff).toBe(true)
    expect(drafted.draft).toBe(handoffText)

    // 1c. Reloading while session.new is in flight and later getting not_written preserves handoffBackend (no silent fallback to source).
    const inflightCreate = first.store.send(drafted.id, handoffText)
    const inflightId = (first.pending(Methods.SessionNew)!.params as { creationId: string }).creationId
    first.connection.disconnect()
    expect(await inflightCreate).toBe(false)

    const midReload = await setup({}, true)
    const restored = midReload.store.sessions.tabs.find(t => t.creationId === inflightId)!
    expect(restored.handoffBackend).toBe(target.backendId)
    expect(restored.handoff).toBe(true)
    await midReload.reply(Methods.OperationsGet, { operationId: inflightId, logicalId: '', state: 'not_written' })
    expect(restored.receipt).toBeUndefined()
    expect(restored.creationReleased).toBe(true)
    expect(restored.handoffBackend).toBe(target.backendId)
    expect(restored.handoff).toBe(true)
    expect(restored.draft).toBe(handoffText)
    await declareModels(restored, [source])
    expect(await midReload.store.send(restored.id, handoffText)).toBe(false)
    expect(midReload.pending(Methods.SessionNew)).toBeUndefined()

    // 2. session.new succeeds, then session.subscribe fails before first submit:
    // logical session draft must persist handoff=true across reload.
    await declareModels(restored, [source, target])
    midReload.store.activate(restored.id)
    const subscribeFails = midReload.store.send(restored.id, handoffText)
    await midReload.reply(Methods.SessionNew, { session: { session: 'H2', logicalId: 'B', cwd: '/project' } })
    await midReload.fail(Methods.SessionSubscribe, 'unavailable')
    expect(await subscribeFails).toBe(false)
    expect(restored.logicalId).toBe('B')
    expect(restored.draft).toBe(handoffText)
    expect(restored.handoff).toBe(true)
    expect(restored.handoffBackend).toBeUndefined()
    midReload.connection.disconnect()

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


describe('saved views and drafts', () => {
  it('a reload starts on the New session with an empty Active list and restores only session drafts', async () => {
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
    expect(store.activeTab.value).toBeNull()
    expect(store.newDraft().draft).toBe('')
    expect(store.openSession({ logicalId: 'old' })!.draft).toBe('old draft')
    expect(localStorage.getItem(storageKey('daemon', URL, 'tabs'))).toBe(obsolete)
    expect(JSON.stringify(store.sessions.tabs)).not.toContain('unsaved: dropped')
  })
})
