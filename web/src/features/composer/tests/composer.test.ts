import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { Frame, SessionMeta } from '@/protocol/types'
import { FakeSocket, flush, info, snapshot } from '../../../../tests/helpers'

// Fresh page singletons per test, as in tests/sessions.test.ts.
async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const store = await import('@/stores/sessions')
  const ext = await import('@/ext')
  const feature = await import('../index')
  const state = await import('../state')
  const actions = await import('../actions')
  const Composer = (await import('../Composer.vue')).default
  const ModelControls = (await import('../ModelControls.vue')).default
  const StatusBar = (await import('../StatusBar.vue')).default
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  store.installSessionStore()
  feature.install()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  const sock = () => sockets[sockets.length - 1]
  sock().open()
  sock().reply(sock().request(Methods.DaemonInfo)!.id!, info())
  await ready
  await flush()
  const answered = new Set<number>()
  const pending = (method: string): Frame | undefined => sock().sent.find((f) => f.method === method && !answered.has(f.id!))
  async function reply(method: string, result: unknown) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    answered.add(f.id!)
    sock().reply(f.id!, result)
    await flush(10)
    return f
  }
  async function fail(method: string, code: string) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method)
    answered.add(f.id!)
    sock().fail(f.id!, code)
    await flush(10)
    return f
  }
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  // Previews, usage and Fastmode are not needed unless a test asks.
  for (const m of [Methods.UsagePlans, Methods.FastGet]) if (pending(m)) await reply(m, m === Methods.FastGet ? { level: 'normal', levels: ['normal', 'fast', 'ultrafast'] } : { plans: [] })
  return { connection, daemonStore, store, ext, state, actions, Composer, ModelControls, StatusBar, sock, reply, fail, pending }
}

type Env = Awaited<ReturnType<typeof setup>>

async function liveTab(env: Env, handle: string, over: Partial<SessionMeta> = {}) {
  const tab = env.store.openSession({ session: handle })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, [], over))
  env.store.activate(tab.id)
  return env.store.getTab(tab.id)!
}

const wrappers: VueWrapper[] = []
function click(selector: string) {
  const el = document.querySelector(selector) as HTMLElement | null
  if (!el) throw new Error('missing ' + selector)
  el.click()
}
function mountComposer(env: Env, tab: unknown) {
  const w = mount(env.Composer, { props: { tab: tab as never }, attachTo: document.body })
  wrappers.push(w)
  return w
}
afterEach(() => {
  while (wrappers.length) wrappers.pop()!.unmount()
  vi.useRealTimers()
})

async function type(w: VueWrapper, text: string) {
  const ta = w.get('textarea')
  await ta.setValue(text)
  const el = ta.element as HTMLTextAreaElement
  el.setSelectionRange(text.length, text.length)
  await ta.trigger('keyup')
  await flush()
}

describe('composer keys', () => {
  it('sends on Enter, never while an input method composes, and adds lines with Shift+Enter and Ctrl+J', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    await type(w, 'hello')
    const ta = w.get('textarea')
    await ta.trigger('keydown', { key: 'Enter', isComposing: true })
    await ta.trigger('keydown', { key: 'Enter', keyCode: 229 })
    await ta.trigger('compositionstart')
    await ta.trigger('keydown', { key: 'Enter' })
    await ta.trigger('compositionend')
    await ta.trigger('keydown', { key: 'Enter', shiftKey: true })
    await flush()
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(env.store.getTab(tab.id)!.draft).toBe('hello')
    // Ctrl+J inserts a newline at the caret.
    ;(ta.element as HTMLTextAreaElement).setSelectionRange(2, 2)
    await ta.trigger('keydown', { key: 'j', ctrlKey: true })
    await flush()
    expect(env.store.getTab(tab.id)!.draft).toBe('he\nllo')
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionNew)).toBeDefined()
  })

  it('keeps a separate draft per session, and one New session per project', async () => {
    const env = await setup()
    const a = env.store.activeTab.value!
    const w = mountComposer(env, a)
    await type(w, 'draft A')
    expect(env.store.newDraft().id).toBe(a.id) // the project's one New session, text kept
    const b = await liveTab(env, 'h-b')
    await w.setProps({ tab: b })
    await type(w, 'draft B')
    expect(env.store.getTab(a.id)!.draft).toBe('draft A')
    expect(env.store.getTab(b.id)!.draft).toBe('draft B')
    await w.setProps({ tab: env.store.getTab(a.id) })
    expect((w.get('textarea').element as HTMLTextAreaElement).value).toBe('draft A')
  })
})

describe('first send and staged settings', () => {
  it('passes a model and level chosen on a draft to session.new', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    await env.actions.chooseModel(tab, { id: 'fixture-second', provider: 'test' })
    await env.actions.chooseThinking(tab, 'high')
    expect(env.sock().methods()).not.toContain(Methods.SessionSetModel)
    const sent = env.actions.submit(tab, 'go')
    await flush()
    const f = await env.reply(Methods.SessionNew, { session: { session: 'h1', cwd: '/home/u/proj' } })
    expect(f.params).toMatchObject({ provider: 'test', modelId: 'fixture-second', thinking: 'high' })
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, []))
    await env.reply(Methods.SessionPrompt, {})
    await expect(sent).resolves.toBe(true)
    expect(env.store.getTab(tab.id)!.staged).toEqual({})
  })

  it('applies a model staged on a saved session with session.setModel {id} before the prompt', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'c1', { phase: 'cold', file: '/s/c1.jsonl' })
    await env.actions.chooseModel(tab, { id: 'fixture-second', provider: 'test' })
    expect(env.sock().methods()).not.toContain(Methods.SessionSetModel)
    const sent = env.actions.submit(env.store.getTab(tab.id)!, 'go')
    await flush()
    const set = await env.reply(Methods.SessionSetModel, {})
    expect(set.params).toEqual({ session: 'c1', provider: 'test', id: 'fixture-second' })
    const prompt = await env.reply(Methods.SessionPrompt, {})
    expect(prompt.params).toMatchObject({ session: 'c1', text: 'go' })
    await expect(sent).resolves.toBe(true)
  })

  it('does not send when the staged model cannot be applied', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'c2', { phase: 'cold' })
    await env.actions.chooseModel(tab, { id: 'gone', provider: 'test' })
    const sent = env.actions.submit(env.store.getTab(tab.id)!, 'go')
    await flush()
    await env.fail(Methods.SessionSetModel, 'bad_request')
    await expect(sent).resolves.toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionPrompt)
  })
})

describe('running sessions', () => {
  it('always steers while busy: no mode switch, Alt+Enter sends nothing', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h2', { busy: true, status: 'working' })
    const w = mountComposer(env, tab)
    await type(w, 'turn left')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect((await env.reply(Methods.SessionPrompt, {})).params).toMatchObject({ text: 'turn left', behavior: 'steer' })
    expect(w.find('[data-testid="behavior"]').exists()).toBe(false)
    await type(w, 'later')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await flush()
    expect(env.pending(Methods.SessionPrompt)).toBeUndefined()
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect((await env.reply(Methods.SessionPrompt, {})).params).toMatchObject({ text: 'later', behavior: 'steer' })
    // Esc stops the run.
    await w.get('textarea').trigger('keydown', { key: 'Escape' })
    await flush()
    expect(env.pending(Methods.SessionAbort)!.params).toEqual({ session: 'h2' })
  })

  it('takes queued messages back into the draft with Alt+Up', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h3', { busy: true, steering: ['first'], followUp: ['second'] })
    const w = mountComposer(env, tab)
    await type(w, 'mine')
    // The queue is shown in the conversation only, not above the input.
    expect(w.find('[data-testid="queue"]').exists()).toBe(false)
    await w.get('textarea').trigger('keydown', { key: 'ArrowUp', altKey: true })
    await flush()
    await env.reply(Methods.SessionDequeue, { steering: ['first'], followUp: ['second'] })
    expect(env.store.getTab(tab.id)!.draft).toBe('first\n\nsecond\n\nmine')
  })

  it('registers /dequeue for the conversation\'s Take back, only while something is queued', async () => {
    const env = await setup()
    const empty = await liveTab(env, 'h5')
    expect(env.ext.runCommand('/dequeue', empty)).toBe(false)
    const tab = await liveTab(env, 'h6', { busy: true, steering: ['first'], followUp: ['second'] })
    env.store.setDraft(tab.id, 'mine')
    expect(env.ext.runCommand('/dequeue', env.store.getTab(tab.id)!)).toBe(true)
    await flush()
    const f = await env.reply(Methods.SessionDequeue, { steering: ['first'], followUp: ['second'] })
    expect(f.params).toEqual({ session: 'h6' })
    expect(env.store.getTab(tab.id)!.draft).toBe('first\n\nsecond\n\nmine')
    const ro = await liveTab(env, 'h7', { steering: ['x'], readOnly: true })
    expect(env.ext.runCommand('/dequeue', ro)).toBe(false)
  })

  it('sends attached images and keeps them when sending fails', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4')
    const img = { id: 'i1', name: 'a.png', size: 3, mimeType: 'image/png', data: 'AAAA' }
    env.state.composer.attachments[tab.id] = [img]
    const w = mountComposer(env, tab)
    await flush()
    expect(w.findAll('[data-testid="attachments"] img').length).toBe(1)
    let sent = env.actions.submit(tab, '')
    await flush()
    await env.fail(Methods.SessionPrompt, 'internal')
    await expect(sent).resolves.toBe(false)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(1)
    sent = env.actions.submit(env.store.getTab(tab.id)!, 'look')
    await flush()
    const f = await env.reply(Methods.SessionPrompt, {})
    expect(f.params).toMatchObject({ text: 'look', images: [{ data: 'AAAA', mimeType: 'image/png' }] })
    await expect(sent).resolves.toBe(true)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(0)
    // Removing before sending.
    env.state.composer.attachments[tab.id] = [img]
    await flush()
    await w.get('[data-testid="remove-image"]').trigger('click')
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(0)
  })

  it('disables input on a read-only session and names the owner', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h5', { readOnly: true, owner: 'pi (pid 42)' })
    const w = mountComposer(env, tab)
    const ta = w.get('textarea')
    expect(ta.attributes('disabled')).toBeDefined()
    expect(ta.attributes('placeholder')).toContain('pi (pid 42)')
  })
})

describe('completion', () => {
  it('lists client commands and the session’s Pi commands with their source', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h6')
    env.ext.registerCommand({ name: 'project', description: () => 'Projects', run: () => {} })
    const w = mountComposer(env, tab)
    await type(w, '/')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'skill:review', description: 'Review code', source: 'skill' }] })
    await flush()
    const labels = () => w.findAll('[data-testid="completion"] [role="option"]').map((o) => o.attributes('data-label'))
    expect(labels()).toEqual(expect.arrayContaining(['/new', '/model', '/thinking', '/compact', '/abort', '/project', '/skill:review']))
    expect(labels()).not.toContain('/close')
    expect(w.get('[data-label="/skill:review"]').text()).toContain('skill')
    await type(w, '/comp')
    expect(labels()[0]).toBe('/compact')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.store.getTab(tab.id)!.draft).toBe('/compact ')
    // An unregistered slash command goes to Pi as a prompt.
    await type(w, '/skill:review now')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionPrompt)!.params).toMatchObject({ text: '/skill:review now' })
  })

  it('runs a typed client command without arguments on Enter', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h-new')
    const w = mountComposer(env, tab)
    await type(w, '/new')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.store.isDraft(env.store.activeTab.value)).toBe(true) // the New session is viewed
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
  })

  it('runs a client command while a message is still being sent (e.g. waiting for a dialog)', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h1')
    const w = mountComposer(env, tab)
    await type(w, 'ask me')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionPrompt)).toBeDefined()
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
    // Another prompt waits for the first; /new does not.
    await type(w, 'again')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.sock().sent.filter((f) => f.method === Methods.SessionPrompt).length).toBe(1)
    await type(w, '/new')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    // A (reused) empty draft is in front; the waiting prompt is untouched.
    expect(env.store.activeTab.value!.id).not.toBe(tab.id)
    expect(env.store.activeTab.value!.session).toBe('')
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
  })

  it('asks fs.files for @ files by session, or by directory for a draft, and drops stale answers', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const env = await setup()
    const draft = env.store.activeTab.value!
    draft.cwd = '/home/u/proj'
    const w = mountComposer(env, draft)
    await type(w, 'see @src')
    vi.advanceTimersByTime(300)
    await flush()
    // A draft searches its directory without a session (never starts Pi).
    expect(env.pending(Methods.FSFiles)!.params).toEqual({ session: '', cwd: '/home/u/proj', query: 'src', limit: 50 })
    // An older daemon rejects it: quietly no completion.
    await env.fail(Methods.FSFiles, 'bad_request')
    expect(w.find('[data-testid="completion"]').exists()).toBe(false)

    const tab = await liveTab(env, 'h7')
    await w.setProps({ tab })
    await type(w, 'see @sr')
    vi.advanceTimersByTime(130)
    await flush()
    const first = env.pending(Methods.FSFiles)!
    expect(first.params).toEqual({ session: 'h7', query: 'sr', limit: 50 })
    await type(w, 'see @src/')
    vi.advanceTimersByTime(130)
    await flush()
    await env.reply(Methods.FSFiles, { files: ['stale.ts'] }) // answers the first query
    expect(w.find('[data-label="stale.ts"]').exists()).toBe(false)
    const second = await env.reply(Methods.FSFiles, { files: ['src/main.ts', 'src/lib/'] })
    expect(second.params).toMatchObject({ query: 'src/' })
    await flush()
    expect(w.findAll('[data-testid="completion"] [role="option"]').map((o) => o.attributes('data-label'))).toEqual(['src/main.ts', 'src/lib/'])
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.store.getTab(tab.id)!.draft).toBe('see @src/main.ts ')
    // The caret anywhere around "@" is safe.
    const ta = w.get('textarea').element as HTMLTextAreaElement
    for (let c = 0; c <= ta.value.length; c++) {
      ta.setSelectionRange(c, c)
      await w.get('textarea').trigger('keyup')
    }
    await flush()
  })
})

describe('session.editor and the model panel', () => {
  it('puts editor text into the draft of its tab', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h8')
    mountComposer(env, tab)
    env.sock().event('session.editor', { session: 'h8', text: 'from extension' })
    await flush(10)
    expect(env.store.getTab(tab.id)!.draft).toBe('from extension')
  })

  it('switches a running session’s model and thinking level from the panel', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h9', { model: { id: 'fixture-model', provider: 'test' }, thinking: 'medium' })
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    expect(w.get('[data-testid="model-name"]').text()).toBe('fixture-model')
    expect(w.get('[data-testid="thinking-button"]').text()).toBe('medium')
    await w.get('[data-testid="model-button"]').trigger('click')
    await flush()
    await env.reply(Methods.SessionModels, { models: [{ id: 'fixture-model', provider: 'test' }, { id: 'fixture-second', provider: 'test' }], current: { id: 'fixture-model', provider: 'test' } })
    await env.reply(Methods.SessionThinkingLevels, { levels: ['high', 'off', 'medium'], current: 'medium' })
    expect(env.sock().methods().filter((m) => m === Methods.SessionModels)).toHaveLength(1)
    expect([...document.querySelectorAll('[data-testid="thinking-levels"] button')].map((b) => b.textContent?.trim())).toEqual(['off', 'medium', 'high'])
    click('[data-level="high"]')
    await flush()
    expect((await env.reply(Methods.SessionSetThinking, {})).params).toEqual({ session: 'h9', level: 'high' })
    click('[data-model="fixture-second"]')
    await flush()
    expect((await env.reply(Methods.SessionSetModel, {})).params).toEqual({ session: 'h9', provider: 'test', id: 'fixture-second' })
    await flush(10)
    expect(env.state.composer.panelTab).toBe('')
  })

  it('stages choices for a draft from models.preview and hides Fastmode for other providers', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const preview = { current: { id: 'p1', provider: 'test' }, thinking: 'low', models: [{ id: 'p1', provider: 'test', levels: ['off', 'low'] }, { id: 'p2', provider: 'test' }] }
    await env.reply(Methods.ModelsPreview, preview)
    expect(w.get('[data-testid="model-name"]').text()).toBe('p1')
    expect(w.get('[data-testid="thinking-button"]').text()).toBe('low')
    env.state.openPanel(tab)
    await flush()
    await env.reply(Methods.ModelsPreview, preview)
    expect(document.querySelector('[data-testid="fastmode"]')).toBeNull()
    click('[data-model="p2"]')
    await flush()
    expect(env.store.getTab(tab.id)!.staged).toMatchObject({ provider: 'test', modelId: 'p2' })
    expect(env.sock().methods()).not.toContain(Methods.SessionSetModel)
    expect(w.get('[data-testid="model-name"]').text()).toBe('p2')
    expect(w.get('[data-testid="thinking-button"]').text()).toBe('low')
  })

  it('shows Fastmode for openai-codex and hides it on an older daemon', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h10', { model: { id: 'gpt-x', provider: 'openai-codex' }, thinking: 'high', fast: 'fast' })
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    expect(w.get('[data-testid="model-name"]').text()).toBe('gpt-x')
    expect(w.get('[data-testid="model-fast"]').text()).toBe('x2.5')
    expect(w.get('[data-testid="thinking-button"]').text()).toBe('high')
    env.state.openPanel(tab)
    await flush()
    await env.reply(Methods.SessionModels, { models: [{ id: 'gpt-x', provider: 'openai-codex' }], current: { id: 'gpt-x', provider: 'openai-codex' } })
    await env.reply(Methods.SessionThinkingLevels, { levels: ['high'], current: 'high' })
    const row = document.querySelector('[data-testid="fastmode"]')!
    ;(row.querySelectorAll('button')[2] as HTMLButtonElement).click()
    await flush()
    await env.fail(Methods.FastSet, 'unknown_method')
    expect(env.daemonStore.daemon.fastSupported).toBe(false)
    expect(document.querySelector('[data-testid="fastmode"]')).toBeNull()
  })
})

describe('controls inside the box, state under it', () => {
  it('keeps the environment out of the box and shows it in the status line', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h20', {
      model: { id: 'fixture-model', provider: 'test' },
      thinking: 'medium',
      git: { branch: 'main', changedFiles: 3, addedLines: 12, deletedLines: 4, linesKnown: true },
      stats: { contextTokens: 160000, contextPercent: 80, contextWindow: 200000 } as never,
    })
    const w = mountComposer(env, tab)
    const box = w.get('[data-testid="composer-box"]')
    for (const id of ['attach', 'model-button', 'thinking-button', 'send']) expect(box.find(`[data-testid="${id}"]`).exists()).toBe(true)
    for (const id of ['footer-ctx', 'footer-branch', 'footer-hint']) expect(box.find(`[data-testid="${id}"]`).exists()).toBe(false)
    const status = w.get('[data-testid="composer-status"]')
    expect(status.findAll('button')).toHaveLength(0)
    const ctx = status.get('[data-testid="footer-ctx"]')
    expect(ctx.attributes('data-level')).toBe('warning')
    expect(ctx.text()).toContain('80.0%')
    expect(ctx.attributes('aria-label')).toContain('160,000 / 200,000')
    expect(status.get('[data-testid="footer-branch"]').text()).toContain('main')
    expect(status.get('[data-testid="footer-git-changes"]').text().replace(/\s+/g, ' ')).toBe('+12 −4')
    expect(status.get('[data-testid="footer-hint"]').text()).toContain('Enter')
    // The thinking level opens the same model panel.
    await w.get('[data-testid="thinking-button"]').trigger('click')
    expect(env.state.composer.panelTab).toBe(tab.id)
  })

  it('hides unknown context use and changes the hints while a run works', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h21', { busy: true, status: 'working', git: { branch: 'dev' } })
    const w = mountComposer(env, tab)
    const status = w.get('[data-testid="composer-status"]')
    expect(status.find('[data-testid="footer-ctx"]').exists()).toBe(false)
    expect(status.find('[data-testid="footer-git-changes"]').exists()).toBe(false)
    expect(status.get('[data-testid="footer-hint"]').text()).toMatch(/Esc/)
  })
})

