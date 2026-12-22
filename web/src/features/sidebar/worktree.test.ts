import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods, type FSGitWorktreesResult, type ModelRoute, type SessionSummary } from '@/protocol/types'
import { bootTestPage, flush, snapshot } from '../../../tests/helpers'

const PROJ = '/home/u/mogu'
const MANAGED = '/home/u/.config/mogu/worktrees/mogu-a1b2c3d4'
const WT_EXISTING = `${MANAGED}/feat-existing`
const WT_NEW = `${MANAGED}/feat-new`

const route: ModelRoute = {
  routeId: 'pi:anthropic:claude',
  backendId: 'pi',
  backendName: 'Pi',
  provider: 'anthropic',
  model: 'claude',
  name: 'Claude',
  available: true,
  images: true,
}

const gitInfo = (over: Partial<FSGitWorktreesResult> = {}): FSGitWorktreesResult => ({
  isGit: true,
  defaultBase: 'refs/heads/main',
  canCreate: true,
  worktrees: [
    { path: PROJ, cwd: PROJ, branch: 'main', head: '11111111', current: true },
    { path: WT_EXISTING, cwd: WT_EXISTING, branch: 'feat/existing', head: '22222222' },
    { path: `${MANAGED}/gone`, branch: 'feat/gone', unavailable: 'missing' },
  ],
  refs: [
    { ref: 'refs/heads/main', name: 'main', kind: 'local', current: true, checkedOutAt: PROJ },
    { ref: 'refs/heads/feat/existing', name: 'feat/existing', kind: 'local', checkedOutAt: WT_EXISTING },
    { ref: 'refs/heads/feat/free', name: 'feat/free', kind: 'local' },
    { ref: 'refs/remotes/origin/main', name: 'origin/main', kind: 'remote' },
  ],
  ...over,
})

async function bootRepo(projects = [{ name: 'mogu', cwd: PROJ, lastUsed: 1 }]) {
  const env = await bootTestPage({ home: '/home/u', defaultCwd: PROJ }, { projects })
  const { language } = await import('@/lib/i18n')
  language.value = 'en'
  return env
}

async function openPicker(env: Awaited<ReturnType<typeof bootRepo>>, tab: unknown, info = gitInfo()) {
  const WorktreePicker = (await import('./WorktreePicker.vue')).default
  const picker = mount(WorktreePicker, { props: { tab: tab as never, trigger: document.createElement('button') } })
  await nextTick()
  await env.reply(Methods.FSGitWorktrees, info)
  await flush()
  return picker
}

async function preview(env: Awaited<ReturnType<typeof bootRepo>>) {
  await flush()
  await env.reply(Methods.ModelsPreview, { routes: [route], defaultRoute: route.routeId, models: [] })
  await flush()
}

afterEach(() => {
  vi.useRealTimers()
})

describe('New session worktree picker & deferred creation', () => {
  it('shows the selector only in Git directories', async () => {
    const env = await bootRepo()
    const { newDraft } = await import('@/stores/sessions')
    const EmptySession = (await import('./EmptySession.vue')).default
    const tab = newDraft(PROJ)
    const w = mount(EmptySession, { props: { tab } })
    await nextTick()
    expect(env.pending(Methods.FSGit)?.params).toEqual({ cwd: PROJ })
    await env.reply(Methods.FSGit, {})
    await flush()
    expect(w.find('[data-testid="draft-worktree"]').exists()).toBe(false)
    w.unmount()

    const w2 = mount(EmptySession, { props: { tab } })
    await nextTick()
    await env.reply(Methods.FSGit, { git: { branch: 'main' } })
    await flush()
    expect(w2.get('[data-testid="draft-worktree"]').text()).toContain('Current directory · main')
    w2.unmount()
  })

  it('loads its own snapshot, disables unavailable worktrees and keeps the draft when switching', async () => {
    const env = await bootRepo()
    const { newDraft, setDraft } = await import('@/stores/sessions')
    const { attachmentKey, memoryImages } = await import('@/stores/attachments')
    const WorktreePicker = (await import('./WorktreePicker.vue')).default
    const tab = newDraft(PROJ)
    setDraft(tab.id, 'keep this prompt')
    const imgKey = attachmentKey(tab)
    memoryImages.set(imgKey, [{ id: 'i1', name: 'shot.png', mimeType: 'image/png', data: 'AA==', size: 1 }])

    const picker = mount(WorktreePicker, { props: { tab, trigger: document.createElement('button') } })
    await nextTick()
    expect(env.pending(Methods.FSGitWorktrees)?.params).toEqual({ cwd: PROJ })
    expect(picker.find('[data-testid="worktree-loading"]').exists()).toBe(true)
    await env.reply(Methods.FSGitWorktrees, gitInfo())
    await flush()

    expect(picker.get('[data-testid="worktree-default"]').text()).toContain('main')
    const rows = picker.findAll('[data-testid="worktree-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[1].attributes('disabled')).toBeDefined()
    expect(rows[1].text()).toContain('missing')
    await rows[1].trigger('click')
    expect(tab.worktree).toBeUndefined()
    await rows[0].trigger('click')
    expect(tab.cwd).toBe(WT_EXISTING)
    expect(tab.projectCwd).toBe(PROJ)
    expect(tab.worktree).toEqual({ mode: 'existing', path: WT_EXISTING })
    expect(tab.draft).toBe('keep this prompt')
    expect(memoryImages.get(attachmentKey(tab))).toHaveLength(1)
    picker.unmount()

    // A failed listing ends loading instead of spinning.
    const failing = mount(WorktreePicker, { props: { tab, trigger: document.createElement('button') } })
    await nextTick()
    await env.fail(Methods.FSGitWorktrees, 'internal')
    await flush()
    expect(failing.get('[data-testid="worktree-unavailable"]').text()).toContain('Could not load')
    failing.unmount()
  })

  it('uses one branch field: an existing free branch is checked out, a checked-out one is refused', async () => {
    const env = await bootRepo()
    const { newDraft } = await import('@/stores/sessions')
    const tab = newDraft(PROJ)
    const picker = await openPicker(env, tab)
    await picker.get('[data-testid="worktree-new"]').trigger('click')
    await nextTick()
    expect((picker.get('[data-testid="worktree-base"]').element as HTMLSelectElement).value).toBe('refs/heads/main')

    await picker.get('[data-testid="worktree-branch"]').setValue('feat/existing')
    await picker.get('[data-testid="worktree-confirm"]').trigger('click')
    expect(picker.get('[data-testid="worktree-error"]').text()).toContain('already checked out')

    await picker.get('[data-testid="worktree-branch"]').setValue('feat/free')
    expect(picker.find('[data-testid="worktree-base"]').exists()).toBe(false)
    expect(picker.get('[data-testid="worktree-hint"]').text()).toContain('check out')
    await picker.get('[data-testid="worktree-confirm"]').trigger('click')
    expect(tab.worktree).toEqual({ mode: 'create', branch: 'feat/free' })
    picker.unmount()
  })

  it('creates the worktree on first send and binds the session to the project', async () => {
    const env = await bootRepo()
    const { newDraft, send, setDraft } = await import('@/stores/sessions')
    const tab = newDraft(PROJ)
    const picker = await openPicker(env, tab)
    await picker.get('[data-testid="worktree-new"]').trigger('click')
    await nextTick()
    await picker.get('[data-testid="worktree-branch"]').setValue('feat/new')
    await picker.get('[data-testid="worktree-base"]').setValue('refs/remotes/origin/main')
    await picker.get('[data-testid="worktree-confirm"]').trigger('click')
    await flush()
    expect(env.pending(Methods.FSGitWorktreeAdd)).toBeUndefined()
    expect(tab.worktree).toEqual({ mode: 'create', branch: 'feat/new', base: 'refs/remotes/origin/main' })
    expect(tab.cwd).toBe(PROJ)
    picker.unmount()

    // Creation fails: nothing else is called and the draft stays.
    setDraft(tab.id, 'build feature')
    const first = send(tab.id, 'build feature')
    await preview(env)
    expect(env.pending(Methods.FSGitWorktreeAdd)?.params).toEqual({ cwd: PROJ, branch: 'feat/new', base: 'refs/remotes/origin/main' })
    await env.fail(Methods.FSGitWorktreeAdd, 'conflict', 'branch_checked_out')
    expect(await first).toBe(false)
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(tab.draft).toBe('build feature')
    expect(tab.worktree?.mode).toBe('create')

    // Created, then session.new is refused: the draft now targets the new worktree.
    const second = send(tab.id, 'build feature')
    await preview(env)
    await env.reply(Methods.FSGitWorktreeAdd, { worktree: { path: WT_NEW, cwd: WT_NEW, branch: 'feat/new' }, cwd: WT_NEW })
    await flush()
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: WT_NEW, project: PROJ })
    await env.fail(Methods.SessionNew, 'unavailable', 'route_unavailable')
    expect(await second).toBe(false)
    expect(tab.worktree).toEqual({ mode: 'existing', path: WT_NEW })

    // Retrying never creates another worktree.
    const third = send(tab.id, 'build feature')
    await flush()
    expect(env.pending(Methods.ModelsPreview)?.params).toEqual({ cwd: WT_NEW })
    await preview(env)
    expect(env.pending(Methods.FSGitWorktreeAdd)).toBeUndefined()
    await env.reply(Methods.SessionNew, {
      session: { session: 'h1', logicalId: 'L1', file: '/s/1.jsonl', cwd: WT_NEW, projectCwd: PROJ, phase: 'live', status: 'idle', selectedRoute: route.routeId, selectionVersion: 1 },
    })
    await flush()
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { logicalId: 'L1', cwd: WT_NEW, selectedRoute: route.routeId, selectionVersion: 1 }))
    await flush()
    await env.reply(Methods.SessionSubmit, {
      operationId: (env.pending(Methods.SessionSubmit)!.params as { operationId: string }).operationId,
      logicalId: 'L1',
      state: 'accepted',
    })
    expect(await third).toBe(true)
    expect(tab.worktree).toBeUndefined()
  })

  it('recovers a worktree_mismatch refusal without submitting', async () => {
    const env = await bootRepo()
    const { newDraft, send, setDraft, setDraftWorktree } = await import('@/stores/sessions')
    const { attachmentKey, memoryImages } = await import('@/stores/attachments')
    const tab = newDraft(PROJ)
    setDraftWorktree(tab, { mode: 'existing', path: WT_EXISTING })
    setDraft(tab.id, 'not for an unrelated repo')
    memoryImages.set(attachmentKey(tab), [{ id: 'i1', name: 'pic.png', mimeType: 'image/png', data: 'AA==', size: 1 }])
    const sending = send(tab.id, 'not for an unrelated repo')
    await preview(env)
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ cwd: WT_EXISTING, project: PROJ })
    await env.fail(Methods.SessionNew, 'conflict', 'worktree_mismatch')
    expect(await sending).toBe(false)
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(tab.draft).toBe('not for an unrelated repo')
    expect(memoryImages.get(attachmentKey(tab))).toHaveLength(1)
    expect(tab.creationId).toBeUndefined()
    expect(tab.receipt).toBeUndefined()
  })

  it('lists project sessions with daemon worktree badges and reassures on delete', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootRepo()
    const Sidebar = (await import('./Sidebar.vue')).default
    const { askDelete } = await import('./actions')
    const { daemon } = await import('@/stores/daemon')
    const { ui } = await import('@/stores/ui')
    daemon.live = [
      { session: 'live-wt', name: '', title: 'Unsaved worktree run', cwd: WT_NEW, projectCwd: PROJ, worktree: { label: 'feat-new' }, phase: 'live', status: 'working', nativeId: '', file: '', modified: 100 },
      { session: 'live-other', name: '', title: 'Other repo run', cwd: '/elsewhere', phase: 'live', status: 'working', nativeId: '', file: '', modified: 100 },
    ]
    const w = mount(Sidebar)
    await vi.advanceTimersByTimeAsync(200)
    await flush()
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: PROJ, indexed: true, limit: 20 })
    const rows: SessionSummary[] = [
      { file: '/s/main.jsonl', logicalId: 'L-main', nativeId: 'n1', cwd: PROJ, name: 'Main task', modified: 30 },
      { file: '/s/wt.jsonl', logicalId: 'L-wt', nativeId: 'n2', cwd: WT_EXISTING, projectCwd: PROJ, worktree: { label: 'feat-existing' }, name: 'Worktree task', modified: 20 },
      { file: '/s/rem.jsonl', logicalId: 'L-rem', nativeId: 'n3', cwd: `${MANAGED}/gone`, projectCwd: PROJ, worktree: { label: 'gone', removed: true }, name: 'Removed task', modified: 10 },
    ]
    await env.reply(Methods.SessionsList, { sessions: rows })
    await flush()

    const list = w.get('[data-testid="recent-list"]').text()
    expect(list).toContain('Unsaved worktree run')
    expect(list).not.toContain('Other repo run')
    const badges = w.findAll('[data-testid="history-worktree"]').map(b => [b.text(), b.classes().includes('line-through')])
    expect(badges).toEqual(expect.arrayContaining([['feat-existing', false], ['gone', true], ['feat-new', false]]))

    askDelete({ logicalId: 'L-wt', file: '/s/wt.jsonl', cwd: WT_EXISTING, title: 'Worktree task' })
    expect((ui.layers[0].props as { message: string }).message).toContain('Git worktree directory and files are kept')
    w.unmount()
  })

  it('shows worktree badges in the current-project resume list', async () => {
    const env = await bootRepo()
    const ResumeDialog = (await import('./ResumeDialog.vue')).default
    const w = mount(ResumeDialog, { props: { cwd: PROJ } })
    await flush()
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: PROJ, indexed: true, limit: 20 })
    await env.reply(Methods.SessionsList, {
      sessions: [
        { file: '/s/1.jsonl', logicalId: 'L1', nativeId: 'n1', cwd: PROJ, name: 'Main work', modified: 30 },
        { file: '/s/2.jsonl', logicalId: 'L2', nativeId: 'n2', cwd: WT_EXISTING, projectCwd: PROJ, worktree: { label: 'feat-existing' }, name: 'Branch work', modified: 20 },
      ],
    })
    await flush()
    const badges = w.findAll('[data-testid="resume-worktree-badge"]')
    expect(badges.map(b => b.text())).toEqual(['feat-existing'])
    w.unmount()
  })

  it('persists the draft worktree and keeps unconfirmed creations under their project', async () => {
    const { decodeViews, projectSavedDraft } = await import('@/stores/sessionViews')
    const saved = projectSavedDraft({ draft: '', pending: '', staged: undefined, worktree: { mode: 'create', branch: 'feat/persist', base: 'refs/heads/main' } }, undefined)
    expect(decodeViews({ v: 2, drafts: {}, fresh: { [PROJ]: saved } })?.fresh[PROJ]?.worktree).toEqual({ mode: 'create', branch: 'feat/persist', base: 'refs/heads/main' })

    const env = await bootRepo()
    const { newDraft, send, setDraft, setDraftWorktree } = await import('@/stores/sessions')
    const tab = newDraft(PROJ)
    setDraftWorktree(tab, { mode: 'existing', path: WT_EXISTING })
    setDraft(tab.id, 'unconfirmed message')
    const sending = send(tab.id, 'unconfirmed message')
    await preview(env)
    const creationId = (env.pending(Methods.SessionNew)!.params as { creationId: string }).creationId
    env.sock().drop()
    expect(await sending).toBe(false)

    const env2 = await bootTestPage({ home: '/home/u', defaultCwd: PROJ }, { projects: [{ name: 'mogu', cwd: PROJ, lastUsed: 1 }], keepStorage: true })
    const sessions2 = await import('@/stores/sessions')
    const RouteStatus = (await import('../composer/RouteStatus.vue')).default
    const restored = sessions2.sessions.tabs.find(x => x.creationId === creationId)
    expect(restored).toMatchObject({ cwd: WT_EXISTING, projectCwd: PROJ, worktree: { mode: 'existing', path: WT_EXISTING } })
    const status = mount(RouteStatus, { props: { tab: sessions2.newDraft(PROJ) } })
    await flush()
    expect(status.text()).toContain('Review earlier creation')
    const own = mount(RouteStatus, { props: { tab: restored! } })
    await flush()
    await own.findAll('button').find(b => b.text().includes('Check receipt'))!.trigger('click')
    await flush()
    expect(env2.pending(Methods.SessionNew)).toBeUndefined()
    expect(env2.pending(Methods.OperationsGet)?.params).toEqual({ operationId: creationId })
    status.unmount()
    own.unmount()
    env2.connection.disconnect()
  })

  it('keeps projectCwd on a separate draft when a delayed bound receipt hits a duplicate handle', async () => {
    const env = await bootRepo()
    const { newDraft, send, setDraft, setDraftWorktree, queryReceipt, openSession, sessions } = await import('@/stores/sessions')
    const tab = newDraft(PROJ)
    setDraftWorktree(tab, { mode: 'existing', path: WT_EXISTING })
    setDraft(tab.id, 'keep under project P')
    const sending = send(tab.id, 'keep under project P')
    await preview(env)
    const creationId = (env.pending(Methods.SessionNew)!.params as { creationId: string }).creationId
    await env.fail(Methods.SessionNew, 'unknown')
    expect(await sending).toBe(false)

    const lookup = queryReceipt(tab, creationId)
    await env.reply(Methods.OperationsGet, { operationId: creationId, logicalId: 'L-dup', state: 'bound' })
    expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'L-dup' })
    const alias = { session: 'h-dup', file: '/s/dup.jsonl', cwd: WT_EXISTING }
    openSession(alias)
    await env.reply(Methods.SessionSubscribe, snapshot('h-dup', 1, [], { ...alias, logicalId: 'L-dup' }))
    await env.reply(Methods.SessionOpen, { session: { session: 'h-dup', logicalId: 'L-dup', cwd: WT_EXISTING, file: '/s/dup.jsonl', phase: 'live', status: 'idle' } })
    await lookup
    expect(tab).toMatchObject({ creationId, projectCwd: PROJ, cwd: WT_EXISTING, worktree: { mode: 'existing', path: WT_EXISTING } })
    expect(sessions.tabs.some(t => t.id === tab.id)).toBe(true)
    env.connection.disconnect()
  })
})
