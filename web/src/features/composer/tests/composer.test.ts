import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta, SubmitParams } from '@/protocol/types'
import { flush, info, loadPageStores, meta, scriptedSockets, snapshot, startTestDaemon, trackRequests } from '../../../../tests/helpers'

// Fresh page singletons per test, as in tests/sessions.test.ts.
async function setup(keepLocal = false, plugins?: string[]) {
  vi.resetModules()
  if (!keepLocal) localStorage.clear()
  sessionStorage.clear()
  const { connection, daemonStore, workspace, sessions: store } = await loadPageStores()
  const ext = await import('@/ext')
  const { installFeatures } = await import('@/features')
  const state = await import('../state')
  const actions = await import('../actions')
  const Composer = (await import('../Composer.vue')).default
  const ModelControls = (await import('../ModelControls.vue')).default
  const HeaderStatus = (await import('../HeaderStatus.vue')).default
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  store.installSessionStore()
  installFeatures()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await startTestDaemon(connection, sock, plugins && { pluginCommands: plugins })
  await flush()
  const { pending, reply, fail } = trackRequests(sock)
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  if (!keepLocal) store.newDraft()
  return { connection, daemonStore, store, ext, state, actions, Composer, ModelControls, HeaderStatus, sock, reply, fail, pending }
}

type Env = Awaited<ReturnType<typeof setup>>

const firstRoute: ModelRoute = {
  routeId: 'r1', backendId: 'pi', backendName: 'Pi', provider: 'test', model: 'fixture-model',
  name: 'One', available: true, images: true, thinking: ['high', 'off', 'medium'],
}
const secondRoute = { ...firstRoute, routeId: 'r2', model: 'fixture-second', name: 'Two' }
const catalog = { routes: [firstRoute, secondRoute] }
const routed = { logicalId: 'L', activeRoute: firstRoute.routeId }

async function acceptSubmit(env: Env) {
  const params = env.pending(Methods.SessionSubmit)!.params as SubmitParams
  expect(params.operationId).toBeTruthy()
  await env.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId: routed.logicalId, state: 'accepted' })
  return params
}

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
function slider() {
  return document.querySelector<HTMLInputElement>('[data-testid="thinking-levels"] input[type="range"]')!
}
function slide(index: number, commit = true) {
  const input = slider()
  input.focus()
  input.value = String(index)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  if (commit) input.dispatchEvent(new Event('change', { bubbles: true }))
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

describe('owner actions', () => {
  const target = { phase: 'live' as const, bindingEpoch: 7 }

  it.each([{}, { phase: 'cold' as const, actions: { commands: true } }, { readOnly: true, actions: { commands: true } }])('never probes commands from completion or help: %j', async over => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, ...over })
    const w = mountComposer(env, tab)
    await type(w, '/')
    const help = mount((await import('@/features/dashboard/HelpModal.vue')).default)
    wrappers.push(help)
    await flush()
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
    expect(w.find('[data-label="/compact"]').exists()).toBe(false)
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
  })

  it('expires discovered command drafts and late help results on owner revocation', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, ...target, actions: { commands: true } })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
    await type(w, '/')
    const commands = [{ name: 'owner-cmd', source: 'skill' }]
    expect((await env.reply(Methods.SessionCommands, { commands })).params).toEqual({ session: 'h', target })
    expect(w.find('[data-label="/owner-cmd"]').exists()).toBe(true)
    const help = mount((await import('@/features/dashboard/HelpModal.vue')).default)
    wrappers.push(help)
    await type(w, '/owner-cmd args')
    env.sock().event('session.patch', { session: 'h', base: 1, revision: 2, meta: meta('h', { ...routed, ...target }) })
    await flush()
    expect(tab.snapshot!.meta.actions).toBeUndefined()
    expect((await env.reply(Methods.SessionCommands, { commands })).params).toEqual({ session: 'h', target })
    expect(help.get('[data-testid="help"]').text()).not.toContain('/owner-cmd')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(tab.draft).toBe('/owner-cmd args')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    await type(w, '/')
    expect(w.find('[data-label="/owner-cmd"]').exists()).toBe(false)
  })

  it('invalidates pending discovery on a same-target revoke and never rediscovers passively, even on reconnect', async () => {
    const env = await setup()
    const owner = { ...routed, ...target, actions: { commands: true } }
    const tab = await liveTab(env, 'h', owner)
    const w = mountComposer(env, tab)
    await type(w, '/')
    env.sock().event('session.patch', { session: 'h', revision: 2, meta: meta('h', { ...owner, readOnly: true }) })
    env.sock().event('session.patch', { session: 'h', revision: 3, meta: meta('h', owner) })
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'stale', source: 'skill' }] })
    expect(w.find('[data-label="/stale"]').exists()).toBe(false)
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
    await type(w, '/new-owner')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'new-owner', source: 'skill' }] })
    expect(w.find('[data-label="/new-owner"]').exists()).toBe(true)
    env.sock().drop()
    await flush()
    expect(w.find('[data-label="/new-owner"]').exists()).toBe(false)
    env.connection.retryNow()
    env.sock().open()
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info())
    await flush()
    await env.reply(Methods.SessionOpen, { session: { session: 'h', logicalId: routed.logicalId } })
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
    await env.reply(Methods.SessionSubscribe, snapshot('h', 4, [], owner))
    await env.reply(Methods.SessionModels, catalog)
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
    expect(w.find('[data-label="/new-owner"]').exists()).toBe(false)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(tab.draft).toBe('/new-owner')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('does not submit a command discovered only in Help after revocation', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, actions: { commands: true } })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const help = mount((await import('@/features/dashboard/HelpModal.vue')).default)
    wrappers.push(help)
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'owner-only', source: 'skill' }] })
    expect(help.text()).toContain('/owner-only')
    env.sock().event('session.patch', { session: 'h', revision: 2, meta: meta('h', routed) })
    await flush()
    expect(help.text()).not.toContain('/owner-only')
    await type(w, '/owner-only payload')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(tab.draft).toBe('/owner-only payload')
    const direct = env.actions.submit(tab, tab.draft)
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(await direct).toBe(false)
    expect(tab.draft).toBe('/owner-only payload')
  })

  it('offers plain compact without advertising unsupported instructions', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, actions: { compact: true } })
    const w = mountComposer(env, tab)
    const help = mount((await import('@/features/dashboard/HelpModal.vue')).default)
    wrappers.push(help)
    await type(w, '/compact')
    expect(w.get('[data-label="/compact"]').text()).not.toContain('[instructions]')
    expect(help.get('[data-testid="help-commands"]').text()).toContain('/compact')
    expect(help.text()).not.toContain('[instructions]')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.SessionCompact, {})).params).toEqual({
      session: 'h', target: { phase: 'live', bindingEpoch: 0 },
    })
    expect(env.pending(Methods.SessionCommands)).toBeUndefined()
  })

  it('requires explicit compact and custom instructions grants and never submits unavailable builtins as text', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, ...target, actions: { compact: true } })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, '/compact keep this')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(tab.draft).toBe('/compact keep this')
    expect(env.pending(Methods.SessionCompact)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(env.ext.runCommand('/compact', tab)).toBe(true)
    expect((await env.reply(Methods.SessionCompact, {})).params).toEqual({ session: 'h', target })
    tab.snapshot = snapshot('h', 2, [], { ...routed, ...target, actions: { compact: true, compactInstructions: true } })
    expect(env.ext.runCommand('/compact keep this', tab)).toBe(true)
    expect((await env.reply(Methods.SessionCompact, {})).params).toEqual({ session: 'h', target, instructions: 'keep this' })
    tab.snapshot = snapshot('h', 3, [], { ...routed, ...target, actions: { compactInstructions: true } })
    expect(env.ext.runCommand('/compact', tab)).toBe(false)
    await env.actions.compact(tab, 'keep this')
    expect(env.pending(Methods.SessionCompact)).toBeUndefined()
  })

  it('rejects /handoff with arguments or multiline input and preserves editor on cancel', async () => {
    const env = await setup()
    const uiStore = await import('@/stores/ui')
    const tab = await liveTab(env, 'h', { ...routed, ...target, actions: { handoff: true } })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)

    for (const body of ['/handoff beta', '/handoff\nline 2\nline 3']) {
      await type(w, body)
      await w.get('textarea').trigger('keydown', { key: 'Enter' })
      expect(tab.draft).toBe(body)
      expect(uiStore.ui.layers).toHaveLength(0)
      expect(env.pending(Methods.SessionHandoff)).toBeUndefined()
      expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    }

    // Bare /handoff opens the picker without wiping the editor; canceling keeps /handoff.
    await type(w, '/handoff')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(uiStore.ui.layers).toHaveLength(1)
    uiStore.closeLayer()
    expect(tab.draft).toBe('/handoff')
  })

  it('submits compact directly when granted and reports daemon busy clearly', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, ...target, actions: { compact: true, compactInstructions: true } })
    expect(env.ext.runCommand('/compact first', tab)).toBe(true)
    await env.fail(Methods.SessionCompact, 'busy', '', 'writer busy')
    expect((await import('@/stores/ui')).ui.toasts.some(t => t.text.includes('busy') || t.text.includes('正忙'))).toBe(true)

    expect(env.ext.runCommand('/compact retry', tab)).toBe(true)
    expect((await env.reply(Methods.SessionCompact, {})).params).toEqual({ session: 'h', target, instructions: 'retry' })

    // Cold session without compact grant does not advertise or submit compact.
    tab.snapshot = snapshot('h', 2, [], { ...routed, ...target, phase: 'cold', actions: { fork: true } })
    expect(env.actions.canCompact(tab, '')).toBe(false)
    expect(env.ext.runCommand('/compact', tab)).toBe(false)
  })

  it('keeps compact RPC feedback independent of capability updates, omitted actions, and same-session resubscribe', async () => {
    const env = await setup()
    const { ui } = await import('@/stores/ui')
    const tab = await liveTab(env, 'h', { ...routed, ...target, actions: { compact: true, compactInstructions: true, commands: true } })
    let rev = 1
    const patch = (extra: Partial<SessionMeta>) => {
      const fullMeta = meta('h', { ...routed, ...target, ...extra })
      // Real Go wire shape: json:"actions,omitzero" omits the actions field when empty.
      if (!('actions' in extra)) delete fullMeta.actions
      env.sock().event('session.patch', { session: 'h', revision: ++rev, meta: fullMeta })
    }

    const cases: Array<{ patches: Partial<SessionMeta>[]; err: [string, string, string]; want: RegExp; expectOmittedActions?: boolean }> = [
      { patches: [{ compacting: true, busy: true }], err: ['busy', '', 'writer busy'], want: /busy|正忙/, expectOmittedActions: true },
      { patches: [{ compacting: false, busy: false }], err: ['busy', '', 'writer busy'], want: /busy|正忙/, expectOmittedActions: true },
      { patches: [{ compacting: true, busy: true }, { compacting: false, busy: false, actions: { compact: true, compactInstructions: true } }], err: ['backend', '', 'compact boom'], want: /compact boom/ },
      { patches: [{ bindingEpoch: target.bindingEpoch + 1, actions: { compact: true } }], err: ['unavailable', 'stale_binding', 'target changed'], want: /target changed/ },
    ]
    for (const tc of cases) {
      patch({ compacting: false, busy: false, actions: { compact: true, compactInstructions: true } })
      ui.toasts.length = 0
      const sentBefore = env.sock().sent.filter(f => f.method === Methods.SessionCompact).length
      expect(env.ext.runCommand('/compact keep', tab)).toBe(true)
      tc.patches.forEach(patch)
      if (tc.expectOmittedActions) {
        expect(tab.snapshot?.meta.actions).toBeUndefined()
        expect(env.actions.canCompact(tab, '')).toBe(false)
        expect(env.ext.runCommand('/compact blocked', tab)).toBe(false)
      }
      await env.fail(Methods.SessionCompact, ...tc.err)
      expect(ui.toasts.some(t => tc.want.test(t.text))).toBe(true)
      expect(env.sock().sent.filter(f => f.method === Methods.SessionCompact)).toHaveLength(sentBefore + 1)
    }

    // Same-session windowReset + resubscribe preserves feedback; session switch or reconnect suppresses it.
    patch({ compacting: false, busy: false, actions: { compact: true, compactInstructions: true } })
    expect(env.ext.runCommand('/compact', tab)).toBe(true)
    const resetMeta = meta('h', { ...routed, ...target, compacting: true, busy: true })
    delete resetMeta.actions
    env.sock().event('session.patch', { session: 'h', revision: ++rev, windowReset: true, meta: resetMeta, items: { start: 0, items: [{ id: 'sum', role: 'assistant', text: 'compacted' }] } })
    env.sock().event('session.patch', { session: 'h', revision: rev + 3 })
    await env.reply(Methods.SessionSubscribe, snapshot('h', rev + 4, [], { ...routed, ...target, actions: { compact: true, compactInstructions: true } }))
    ui.toasts.length = 0
    await env.fail(Methods.SessionCompact, 'backend', '', 'failed after resubscribe')
    expect(ui.toasts.some(t => t.text.includes('failed after resubscribe'))).toBe(true)

    for (const retire of [() => { tab.session = 'other' }, () => { env.connection.connection.generation++ }]) {
      tab.session = 'h'
      ui.toasts.length = 0
      expect(env.ext.runCommand('/compact', tab)).toBe(true)
      retire()
      await env.fail(Methods.SessionCompact, 'backend', '', 'stale error')
      expect(ui.toasts).toHaveLength(0)
    }
  })

  it('does not attach images on a text-only route; switching never discards existing images', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, { routes: [firstRoute, { ...secondRoute, images: false }] })
    expect(w.get('[data-testid="attach"]').attributes('disabled')).toBeUndefined()
    const image = { mimeType: 'image/png', data: 'AAAA', id: 'i', size: 3, name: 'existing.png' }
    env.state.updateImages(tab, [image])
    tab.staged = { routeId: secondRoute.routeId }
    await flush()
    expect(w.get('[data-testid="attach"]').attributes('disabled')).toBeDefined()
    expect(env.state.attachmentsOf(tab.id)).toEqual([image])
  })

  it('targets the accepted input on a busy send', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, busy: true, activeThinking: 'medium', thinking: 'off' })
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const sent = env.store.send(tab.id, 'continue')
    const request = await acceptSubmit(env)
    expect(request).toMatchObject({ routeId: firstRoute.routeId, thinking: 'medium' })
    expect(request).not.toHaveProperty('speed')
    expect(await sent).toBe(true)
  })

  it('sends immediately on the first turn without a lookup or resubmitting on its replacement', async () => {
    const env = await setup()
    const running = (operationId: string): Partial<SessionMeta> => ({
      ...routed, bindingEpoch: 3, busy: true, activeThinking: 'medium',
      pendingOperations: [{ operationId, logicalId: 'L', state: 'accepted' }],
    })
    const tab = await liveTab(env, 'h', running('first'))
    expect(tab.snapshot?.meta.pendingOperations?.[0]?.operationId).toBe('first')
    const sent = env.store.send(tab.id, 'for first')
    const request = env.pending(Methods.SessionSubmit)!.params
    expect(request).toMatchObject({ text: 'for first', routeId: firstRoute.routeId, thinking: 'medium' })
    expect(request).not.toHaveProperty('speed')
    env.sock().event('session.patch', { session: 'h', revision: 2, meta: meta('h', running('second')) })
    await flush()
    expect(tab.snapshot?.meta.pendingOperations?.[0]?.operationId).toBe('second')
    await acceptSubmit(env)
    expect(await sent).toBe(true)
    expect(env.sock().methods()).not.toContain(Methods.SessionModels)
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('keeps the draft until the catalog loads and sends only on manual retry', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, activeThinking: 'high' })
    const loading = env.state.loadPreview(tab)
    const sent = env.actions.submit(tab, 'draft')
    expect(tab.sending).toBe(false)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('draft')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    const retry = env.actions.submit(tab, tab.draft)
    expect(await acceptSubmit(env)).toMatchObject({ routeId: firstRoute.routeId, thinking: 'high', text: 'draft' })
    expect(await retry).toBe(true)
  })

  it.each([false, true])('sends active thinking unchanged (busy=%s) and restores the draft on refusal', async busy => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, busy, activeThinking: 'unsupported' })
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const sent = env.store.send(tab.id, 'draft')
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({
      text: 'draft', routeId: firstRoute.routeId, thinking: 'unsupported',
    })
    await env.fail(Methods.SessionSubmit, 'bad_request', 'unsupported_thinking', undefined, true)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('draft')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    expect(env.sock().methods().filter(m => m === Methods.SessionModels)).toHaveLength(1)
  })

  it('does not send a discovered command after its grant expires while waiting for the model', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, actions: { commands: true } })
    const w = mountComposer(env, tab)
    await type(w, '/')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'review', source: 'skill' }] })
    await type(w, '/review file')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    env.sock().event('session.patch', { session: 'h', revision: 2, meta: meta('h', routed) })
    await env.reply(Methods.SessionModels, catalog)
    expect(tab.draft).toBe('/review file')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it.each(['ordinary', 'staged', 'busy'] as const)('checks %s image capability before submitting and keeps the rejected draft', async mode => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, busy: mode === 'busy' })
    if (mode === 'staged') tab.staged = { routeId: 'r2' }
    const image = { mimeType: 'image/png', data: 'AAAA', name: 'example', size: 3, id: 'img' }
    env.state.updateImages(tab, [image])
    env.store.setDraft(tab.id, 'keep me')
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, { routes: catalog.routes.map(r => ({ ...r, images: r.routeId === (mode === 'staged' ? 'r1' : 'r2') })) })
    await loading
    const sent = env.actions.submit(tab, 'keep me')
    expect(await sent).toBe(false)
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(tab.draft).toBe('keep me')
    expect(env.state.attachmentsOf(tab.id)).toEqual([image])
  })
})

describe('composer keys', () => {
  it('sends on Enter, never while an input method composes, and adds lines with Shift+Enter and Ctrl+J', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    await env.reply(Methods.ModelsPreview, catalog)
    await type(w, 'hello')
    const ta = w.get('textarea')
    await ta.trigger('keydown', { key: 'Enter', isComposing: true })
    await ta.trigger('keydown', { key: 'Enter', keyCode: 229 })
    await ta.trigger('compositionstart')
    await ta.trigger('keydown', { key: 'Enter' })
    await ta.trigger('compositionend')
    await ta.trigger('keydown', { key: 'Enter', shiftKey: true })
    await flush()
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(env.store.getTab(tab.id)!.draft).toBe('hello')
    // Ctrl+J inserts a newline at the caret.
    ;(ta.element as HTMLTextAreaElement).setSelectionRange(2, 2)
    await ta.trigger('keydown', { key: 'j', ctrlKey: true })
    await flush()
    expect(env.store.getTab(tab.id)!.draft).toBe('he\nllo')
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ routeId: firstRoute.routeId })
  })

  it('keeps a separate draft per session, and one New session per daemon', async () => {
    const env = await setup()
    const a = env.store.activeTab.value!
    const w = mountComposer(env, a)
    await type(w, 'draft A')
    expect(env.store.newDraft('/other')).toBe(a)
    expect(a).toMatchObject({ cwd: '/other', draft: 'draft A' })
    const b = await liveTab(env, 'h-b')
    await w.setProps({ tab: b })
    await type(w, 'draft B')
    expect(env.store.getTab(a.id)!.draft).toBe('draft A')
    expect(env.store.getTab(b.id)!.draft).toBe('draft B')
    await w.setProps({ tab: env.store.getTab(a.id) })
    expect((w.get('textarea').element as HTMLTextAreaElement).value).toBe('draft A')
  })
})

describe('input history', () => {
  async function historyTab(env: Env, handle: string, texts: string[]) {
    const tab = env.store.openSession({ session: handle })!
    const items = texts.map((text, i) => ({ id: handle + i, role: i % 2 ? 'assistant' : 'user', text }))
    await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, items))
    env.store.activate(tab.id)
    return env.store.getTab(tab.id)!
  }
  // Returns whether the composer took the key (else the textarea moves the caret).
  async function press(w: VueWrapper, key: string, opts: KeyboardEventInit = {}) {
    const ev = new KeyboardEvent('keydown', { key, cancelable: true, bubbles: true, ...opts })
    w.get('textarea').element.dispatchEvent(ev)
    await flush()
    return ev.defaultPrevented
  }

  it('recalls sent messages newest first with ↑ in an empty box and returns with ↓, as in the TUI', async () => {
    const env = await setup()
    // user, assistant, user, assistant, user: the newest repeats the first.
    const tab = await historyTab(env, 'h-r', ['first', 'answer', ' /model\x1b[31m gpt ', 'answer', 'first'])
    const w = mountComposer(env, tab)
    const draft = () => env.store.getTab(tab.id)!.draft
    expect(await press(w, 'ArrowUp')).toBe(true)
    expect(draft()).toBe('first')
    expect(await press(w, 'ArrowUp')).toBe(true)
    expect(draft()).toBe('/model gpt') // cleaned, and no command list takes the arrows
    expect(w.find('[data-testid="completion"]').exists()).toBe(false)
    expect(await press(w, 'ArrowUp')).toBe(true) // the oldest: stays
    expect(draft()).toBe('/model gpt')
    expect(await press(w, 'ArrowDown')).toBe(true)
    expect(draft()).toBe('first')
    expect(await press(w, 'ArrowDown')).toBe(true)
    expect(draft()).toBe('')
    expect(await press(w, 'ArrowDown')).toBe(false)
    // Whitespace counts as empty and comes back.
    await type(w, '  ')
    expect(await press(w, 'ArrowUp')).toBe(true)
    expect(draft()).toBe('first')
    expect(await press(w, 'ArrowDown')).toBe(true)
    expect(draft()).toBe('  ')
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
  })

  it('leaves arrows to the textarea for typed or edited text, modifiers, IME and completion, per tab', async () => {
    const env = await setup()
    const a = await historyTab(env, 'h-a', ['from A'])
    const w = mountComposer(env, a)
    const draft = (id = a.id) => env.store.getTab(id)!.draft
    await type(w, 'mine')
    expect(await press(w, 'ArrowUp')).toBe(false)
    expect(draft()).toBe('mine')
    await type(w, '')
    expect(await press(w, 'ArrowUp', { shiftKey: true })).toBe(false)
    expect(await press(w, 'ArrowUp', { ctrlKey: true })).toBe(false)
    expect(await press(w, 'ArrowUp', { isComposing: true })).toBe(false)
    expect(await press(w, 'ArrowDown')).toBe(false)
    expect(draft()).toBe('')
    // Editing a recalled message ends browsing.
    expect(await press(w, 'ArrowUp')).toBe(true)
    await type(w, 'from A!')
    expect(await press(w, 'ArrowUp')).toBe(false)
    expect(await press(w, 'ArrowDown')).toBe(false)
    expect(draft()).toBe('from A!')
    // Typing the old text again must not resume a previous browsing position.
    await type(w, 'from A')
    expect(await press(w, 'ArrowDown')).toBe(false)
    expect(draft()).toBe('from A')
    // An open completion list keeps its arrows.
    await type(w, '/')
    expect(w.find('[data-testid="completion"]').exists()).toBe(true)
    expect(await press(w, 'ArrowUp')).toBe(true)
    expect(draft()).toBe('/')
    // Each tab has its own history; browsing A does not leak into B.
    await type(w, '')
    expect(await press(w, 'ArrowUp')).toBe(true)
    const b = await historyTab(env, 'h-b', ['from B'])
    await w.setProps({ tab: b })
    expect(await press(w, 'ArrowDown')).toBe(false)
    expect(await press(w, 'ArrowUp')).toBe(true)
    expect(draft(b.id)).toBe('from B')
    expect(draft()).toBe('from A')
  })
})

describe('first send and staged settings', () => {
  it.each([undefined, 'medium'])('pins the fallback model and displayed settings through a refresh (draft effort: %s)', async effort => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    tab.staged = { thinking: effort }
    const route = { ...firstRoute, speeds: ['normal', 'fast'] }
    const { rememberSpeed } = await import('@/stores/routes')
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.ModelsPreview, { ...catalog, routes: [route, secondRoute] })
    await loading
    rememberSpeed(route, 'fast')
    const thinking = effort ?? 'high'
    const controls = mount(env.ModelControls, { props: { tab } })
    wrappers.push(controls)
    expect(controls.get('[data-testid="model-thinking"]').text()).toBe(thinking)
    const sent = env.actions.submit(tab, 'pinned')
    rememberSpeed(route, 'normal')
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    const refresh = env.state.loadPreview(tab, true)
    await env.reply(Methods.ModelsPreview, { routes: [secondRoute, route] })
    await refresh
    const session = { session: 'new', logicalId: 'L' }
    const request = await env.reply(Methods.SessionNew, { session })
    expect(request.params).toMatchObject({ routeId: route.routeId, thinking })
    await env.reply(Methods.SessionSubscribe, snapshot('new', 1, [], { ...session, activeRoute: secondRoute.routeId }))
    expect(await acceptSubmit(env)).toMatchObject({ routeId: route.routeId, thinking, speed: 'fast' })
    expect(await sent).toBe(true)
  })

  it('passes the staged route and level through creation and the first submission', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const { chooseRoute } = await import('@/stores/routes')
    expect(chooseRoute(tab, secondRoute, 'medium')).toBe(true)
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.ModelsPreview, catalog)
    await loading
    const sent = env.actions.submit(tab, 'go')
    const session = { session: 'h1', logicalId: 'L', cwd: tab.cwd }
    const f = await env.reply(Methods.SessionNew, { session })
    expect(f.params).toEqual({ cwd: tab.cwd, routeId: 'r2', thinking: 'medium' })
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], session))
    expect(await acceptSubmit(env)).toMatchObject({ session: 'h1', routeId: 'r2', thinking: 'medium', text: 'go' })
    await expect(sent).resolves.toBe(true)
    expect(env.store.getTab(tab.id)!.staged).toEqual({ routeId: 'r2', thinking: 'medium' })
  })

  it('keeps the first draft when the subscribed session belongs to another backend', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.ModelsPreview, catalog)
    await loading
    const sent = env.actions.submit(tab, 'keep me')
    const session = { session: 'new', logicalId: 'L' }
    await env.reply(Methods.SessionNew, { session })
    await env.reply(Methods.SessionSubscribe, snapshot('new', 1, [], { ...session, source: 'other' }))
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('keep me')
  })

  it('submits a saved session’s staged route with its text, without changing the active input', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'c1', { ...routed, phase: 'cold', file: '/s/c1.jsonl' })
    const { chooseRoute } = await import('@/stores/routes')
    expect(chooseRoute(tab, secondRoute)).toBe(true)
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const sent = env.actions.submit(tab, 'go')
    expect(await acceptSubmit(env)).toMatchObject({
      session: 'c1', routeId: 'r2', text: 'go',
    })
    await expect(sent).resolves.toBe(true)
  })

  it('restores a saved session’s draft without retrying on another route after rejection', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'c2', { ...routed, phase: 'cold' })
    const { chooseRoute } = await import('@/stores/routes')
    expect(chooseRoute(tab, secondRoute)).toBe(true)
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const sent = env.actions.submit(tab, 'go')
    const f = await env.fail(Methods.SessionSubmit, 'unavailable', 'route_unavailable', undefined, true)
    expect(f.params).toMatchObject({ session: 'c2', routeId: 'r2', text: 'go' })
    await expect(sent).resolves.toBe(false)
    expect(tab.draft).toBe('go')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('does not create or submit when the staged route becomes unavailable', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const { chooseRoute } = await import('@/stores/routes')
    expect(chooseRoute(tab, secondRoute)).toBe(true)
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.ModelsPreview, { ...catalog, routes: [firstRoute, { ...secondRoute, available: false }] })
    await loading
    const sent = env.actions.submit(tab, 'go')
    await expect(sent).resolves.toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(tab.draft).toBe('go')
  })
})

describe('running sessions', () => {
  it('keeps the unsent draft on Alt+Enter without creating a session', async () => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    const w = mountComposer(env, tab)
    await type(w, 'not a new turn')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await flush()
    expect(tab.draft).toBe('not a new turn')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('sends directly on busy Enter and Send without a separate steer action', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h2', { ...routed, busy: true, status: 'working' })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, 'turn left')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    const first = await acceptSubmit(env)
    expect(first).toMatchObject({ text: 'turn left' })
    expect(first).not.toHaveProperty('intent')
    expect(w.find('[data-testid="steer"]').exists()).toBe(false)
    await type(w, 'later')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    const second = await acceptSubmit(env)
    expect(second).toMatchObject({ text: 'later' })
    expect(second).not.toHaveProperty('intent')
    // Esc stops the run.
    await w.get('textarea').trigger('keydown', { key: 'Escape' })
    await flush()
    expect(env.pending(Methods.SessionAbort)!.params).toEqual({ session: 'h2' })
  })

  it('targets a single daemon-confirmed send_attempting operation on abort', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h-req', {
      ...routed,
      bindingEpoch: 7,
      busy: true,
      status: 'working',
      pendingOperations: [
        { operationId: 'op-run', logicalId: 'L', state: 'send_attempting', seq: 2 },
      ],
    })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await w.get('textarea').trigger('keydown', { key: 'Escape' })
    await flush()
    expect(env.pending(Methods.SessionAbort)!.params).toEqual({
      session: 'h-req',
      bindingEpoch: 7,
      operation: 'op-run',
    })
  })

  async function routedBusy(over: Partial<SessionMeta>) {
    const env = await setup()
    const tab = await liveTab(env, 'h', { logicalId: 'L', activeRoute: 'r', busy: true, status: 'working', ...over })
    const w = mountComposer(env, tab)
    const route = { routeId: 'r', backendId: 'pi', provider: 'p', model: 'm', available: true, thinking: ['low', 'high'] }
    await env.reply(Methods.SessionModels, { routes: [route, { ...route, routeId: 'other' }] })
    return { env, tab, w }
  }
  const submitted = (env: Env) => env.pending(Methods.SessionSubmit)?.params as { operationId: string; text: string } | undefined

  it('keeps Send and its placeholder unchanged during a turn', async () => {
    const { env, w } = await routedBusy({})
    await type(w, 'tap')
    expect(w.get('[data-testid="send"]').attributes('title')).toBe('Send (Enter)')
    expect(w.get('textarea').attributes('placeholder')).toBe('Send a message')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'tap' })
  })

  it('prevents duplicate submissions only while the RPC is in flight', async () => {
    const { env, tab, w } = await routedBusy({})
    await type(w, 'later')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'later' })
    expect(tab.draft).toBe('')
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
    await type(w, 'dup')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    await acceptSubmit(env)
    await type(w, 'now')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'now' })
  })

  it('does not submit on Alt+Enter during a turn', async () => {
    const { env, w } = await routedBusy({})
    await type(w, 'hold')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await flush()
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(w.get('textarea').element.value).toBe('hold')
  })

  it('sends slash prompts directly while busy', async () => {
    const { env, w } = await routedBusy({ file: '/pi' })
    await type(w, '/review-this later')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: '/review-this later' })
  })

  it('keeps a staged route for the next start while sending to the current turn', async () => {
    const { env, tab, w } = await routedBusy({})
    tab.staged = { routeId: 'other' }
    await type(w, 'switch')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    expect(submitted(env)).toBeUndefined()
    expect(w.get('textarea').element.value).toBe('switch')
    expect(w.find('[data-testid="steer"]').exists()).toBe(false)
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'switch', routeId: 'r' })
    await acceptSubmit(env)
    tab.snapshot!.meta.busy = false
    await type(w, 'after')
    await w.get('[data-testid="send"]').trigger('click')
    expect(submitted(env)).toMatchObject({ text: 'after', routeId: 'other' })
  })

  it('uses active thinking without discarding a staged change', async () => {
    const { env, tab, w } = await routedBusy({ activeThinking: 'low' })
    tab.staged = { routeId: 'r', thinking: 'high' }
    await type(w, 'deeper')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    expect(submitted(env)).toBeUndefined()
    expect(w.get('textarea').element.value).toBe('deeper')
    expect(w.find('[data-testid="steer"]').exists()).toBe(false)
    expect(w.get('[data-testid="send"]').attributes('title')).toBe('Send (Enter)')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'deeper', thinking: 'low' })
    await acceptSubmit(env)
    tab.snapshot!.meta.busy = false
    await type(w, 'after')
    await w.get('[data-testid="send"]').trigger('click')
    expect(submitted(env)).toMatchObject({ text: 'after', thinking: 'high' })
  })

  it('keeps text and RAM images during a cold catalog load until manual retry', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', routed)
    const image = { id: 'i1', name: 'a.png', size: 3, mimeType: 'image/png', data: 'AAAA' }
    env.state.updateImages(tab, [image])
    const loading = env.state.loadPreview(tab)
    expect(await env.actions.submit(tab, 'look')).toBe(false)
    expect(tab.sending).toBe(false)
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toMatch(/^Load models in \/model and retry/)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    expect(tab.draft).toBe('look')
    expect(env.state.attachmentsOf(tab.id)).toEqual([image])
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    const retry = env.actions.submit(tab, tab.draft)
    expect(await acceptSubmit(env)).toMatchObject({ text: 'look', images: [{ data: 'AAAA', mimeType: 'image/png' }] })
    expect(await retry).toBe(true)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(0)
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('sends attached images and keeps them when sending fails', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    const img = { id: 'i1', name: 'a.png', size: 3, mimeType: 'image/png', data: 'AAAA' }
    env.state.composer.attachments[tab.id] = [img]
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    expect(w.findAll('[data-testid="attachments"] img').length).toBe(1)
    let sent = env.actions.submit(tab, '')
    await flush()
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ images: [{ data: 'AAAA', mimeType: 'image/png' }] })
    expect(env.state.attachmentsOf(tab.id)).toEqual([])
    await type(w, 'later text')
    env.state.updateImages(tab, [{ ...img, id: 'new', data: 'AQID' }])
    await env.fail(Methods.SessionSubmit, 'bad_request', undefined, undefined, true)
    await expect(sent).resolves.toBe(false)
    expect(w.get('textarea').element.value).toBe('')
    expect(env.state.attachmentsOf(tab.id)).toEqual([img])
    sent = env.actions.submit(env.store.getTab(tab.id)!, 'look')
    await flush()
    expect(await acceptSubmit(env)).toMatchObject({ text: 'look', images: [{ data: 'AAAA', mimeType: 'image/png' }] })
    await expect(sent).resolves.toBe(true)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(0)
    // Removing before sending.
    env.state.composer.attachments[tab.id] = [img]
    await flush()
    await w.get('[data-testid="remove-image"]').trigger('click')
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(0)
  })

  it.each([
    ['not_accepted', true], ['unknown', false], ['turn_failed', false], ['interrupted', false],
  ] as const)('reconciles async %s only in the sending editor', async (reason, restore) => {
    const env = await setup()
    const tab = await liveTab(env, 'original', { ...routed, busy: true })
    const original = { id: 'sent', name: 'a.png', size: 3, mimeType: 'image/png', data: 'AAAA' }
    const newer = { ...original, id: 'new', data: 'AQID' }
    const text = '  exact\ninput  '
    env.store.setDraft(tab.id, text)
    env.state.updateImages(tab, [original])
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const sent = env.actions.submit(tab, tab.draft)
    expect(tab.draft).toBe('')
    expect(env.state.attachmentsOf(tab.id)).toEqual([])
    const { operationId } = env.pending(Methods.SessionSubmit)!.params as { operationId: string }
    const op = { operationId, logicalId: tab.logicalId }
    await env.reply(Methods.SessionSubmit, { ...op, state: 'send_attempting', seq: 1 })
    expect(await sent).toBe(true)
    env.store.setDraft(tab.id, 'later')
    env.state.updateImages(tab, [newer])
    const other = env.store.newDraft('/other')
    env.store.setDraft(other.id, 'different session')
    const state = reason === 'unknown' ? 'unknown' : 'failed'
    env.sock().event('session.operationChanged', { ...op, state, reason, notDelivered: restore, seq: 2 })
    await flush()
    expect(tab.draft).toBe(restore ? text : 'later')
    expect(env.state.attachmentsOf(tab.id)).toEqual([restore ? original : newer])
    expect(other.draft).toBe('different session')
    expect(env.state.attachmentsOf(other.id)).toEqual([])
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('does not reattach an image already present in history when the submit reply is lost', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'image-only', routed)
    const image = { mimeType: 'image/png', data: 'AAAA' }
    const first = { ...image, id: 'first', name: 'a.png', size: 3 }
    const later = { ...first, id: 'later' }
    env.state.updateImages(tab, [first])
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, catalog)
    await loading
    const result = env.actions.submit(tab, '')
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ images: [image] })
    expect(env.state.attachmentsOf(tab.id)).toEqual([])
    env.store.setDraft(tab.id, 'new text')
    env.state.updateImages(tab, [later])
    env.sock().event('session.patch', { session: tab.session, revision: 2, items: {
      start: 0, items: [{ id: 'u', role: 'user', text: '[image1]', images: [image] }],
    } })
    await flush()
    expect(tab.snapshot?.items[0].images).toEqual([image])
    env.sock().drop()
    expect(await result).toBe(false)
    expect(env.state.attachmentsOf(tab.id)).toEqual([later])
    expect(tab.draft).toBe('new text')
  })

  function delayedPick(w: VueWrapper) {
    const bytes = new Uint8Array([0xff, 0xd8, 0xff])
    const file = new File([bytes], 'picked.jpg', { type: 'image/jpeg' })
    let finish!: () => void
    const loaded = new Promise<ArrayBuffer>(resolve => { finish = () => resolve(bytes.buffer) })
    const read = vi.spyOn(file, 'arrayBuffer').mockReturnValue(loaded)
    const input = w.get('[data-testid="file-input"]').element as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [file] })
    input.dispatchEvent(new Event('change'))
    return { read, finish }
  }

  it.each(['close', 'daemon', 'draft'])('drops pending and queued image reads after a %s change', async change => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', { ...routed, logicalId: 'original' })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const first = delayedPick(w)
    const second = delayedPick(w)
    await flush()
    expect(first.read).toHaveBeenCalledOnce()
    expect(second.read).not.toHaveBeenCalled()
    if (change === 'close') env.store.closeSession(tab.id)
    else if (change === 'daemon') await startTestDaemon(env.connection, env.sock, {}, 'ws://127.0.0.1:9876/ws')
    else tab.logicalId = 'replacement'
    await flush()
    first.finish()
    second.finish()
    await flush(16)
    const { memoryImages } = await import('@/stores/attachments')
    expect(memoryImages.has(env.state.attachmentKey(tab))).toBe(false)
    expect(env.state.attachmentsOf(tab.id)).toEqual([])
    expect(second.read).not.toHaveBeenCalled()
  })

  it('finishes a pending image only on its original open tab', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const pick = delayedPick(w)
    const other = env.store.newDraft('/other')
    await w.setProps({ tab: other })
    pick.finish()
    await flush()
    expect(env.state.attachmentsOf(other.id)).toEqual([])
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['picked.jpg'])
  })

  it('counts current attachments when a pending image finishes', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    const { ui } = await import('@/stores/ui')
    const image = { mimeType: 'image/png', data: 'AAAA' }
    env.state.updateImages(tab, [{ ...image, id: 'a', name: 'a.png', size: 8 * 1024 * 1024 - 3 }])
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const pick = delayedPick(w)
    await flush()
    expect(pick.read).toHaveBeenCalledOnce()
    env.state.updateImages(tab, [...env.state.attachmentsOf(tab.id), { ...image, id: 'b', name: 'image', size: 3 }])
    await flush()
    pick.finish()
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['a.png', 'image'])
    expect(ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total')
  })

  it('keeps over-limit images but blocks submission until space is freed', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4')
    const { ui } = await import('@/stores/ui')
    const image = { mimeType: 'image/png', data: 'AAAA' }
    env.state.updateImages(tab, [{ ...image, id: 'a', name: 'a.png', size: 8 * 1024 * 1024 }])
    env.state.updateImages(tab, [...env.state.attachmentsOf(tab.id), { ...image, id: 'b', name: 'image', size: 3 }])
    await flush()
    const sent = env.actions.submit(tab, 'look')
    await flush()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(await sent).toBe(false)
    expect(ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total')
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(2)
  })

  it('uses space freed while a pending image is being read', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    env.state.updateImages(tab, [{ id: 'a', name: 'a.png', size: 8 * 1024 * 1024, mimeType: 'image/png', data: 'AAAA' }])
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const pick = delayedPick(w)
    await flush()
    await w.get('[data-testid="remove-image"]').trigger('click')
    pick.finish()
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['picked.jpg'])
  })

  it('keeps images added at the same time within the total limit', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await flush()
    const bytes = new Uint8Array(5 * 1024 * 1024)
    bytes.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
    const input = w.get('[data-testid="file-input"]').element as HTMLInputElement
    const pick = (name: string) => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File([bytes], name, { type: 'image/png' })] })
      input.dispatchEvent(new Event('change'))
    }
    pick('a.png')
    pick('b.png')
    await vi.waitFor(async () => expect((await import('@/stores/ui')).ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total'))
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['a.png'])
  })

  it.each(['cold', 'live'] as const)('disables input without naming an owner on a read-only %s session', async phase => {
    const env = await setup()
    const tab = await liveTab(env, 'h5', { phase, readOnly: true })
    const ta = mountComposer(env, tab).get('textarea')
    expect(ta.attributes('disabled')).toBeDefined()
    expect(ta.attributes('placeholder')).toBe('Read-only')
  })
})

describe('daemon plugins', () => {
  it('completes short names by default, including Unicode, and accepts explicitly qualified names', async () => {
    const env = await setup(false, ['notes.待办', 'notes.Fix2', 'notes.fix2', 'notes.0-1_', 'notes.bad.name', 'notes.invalid name'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const ta = w.get('textarea')
    await type(w, '/')
    expect(w.get('[data-label="/待办"]').text()).toContain('notes')
    expect(w.find('[data-label="/notes.待办"]').exists()).toBe(false)
    expect(w.find('[data-label^="/plugin:"]').exists()).toBe(false)
    expect(w.find('[data-label="/0-1_"]').exists()).toBe(true)
    expect(w.find('[data-label="/bad"]').exists()).toBe(false)
    expect(w.find('[data-label="/invalid name"]').exists()).toBe(false)
    await type(w, '/待')
    await ta.trigger('keydown', { key: 'Tab' })
    expect(tab.draft).toBe('/待办 ')
    await type(w, '/待办 修复登录\n确认测试')
    await ta.trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, { editor: 'result' })).params).toEqual({ name: 'notes.待办', args: '修复登录\n确认测试' })
    expect(tab.draft).toBe('result')
    await type(w, '/notes.')
    expect(w.find('[data-label="/notes.待办"]').exists()).toBe(true)
    for (const name of ['notes.待办', 'Fix2', 'fix2']) {
      await type(w, '/' + name)
      await ta.trigger('keydown', { key: 'Enter' })
      expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ name: name.includes('.') ? name : 'notes.' + name, args: '' })
    }
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
  })

  it('prefers builtins over plugins and plugins over Pi, including Alt+Enter while busy', async () => {
    const env = await setup(false, ['tools.new', 'tools.review'])
    const tab = await liveTab(env, 'h-plugins', { actions: { commands: true }, busy: true })
    const w = mountComposer(env, tab)
    await type(w, '/')
    await env.reply(Methods.SessionCommands, { commands: [
      { name: 'new', source: 'extension' }, { name: 'review', source: 'extension' },
      { name: 'tools.review', source: 'extension' },
    ] })
    expect(w.findAll('[data-label="/review"]')).toHaveLength(1)
    expect(w.get('[data-label="/review"]').text()).toContain('tools')
    expect(w.find('[data-label="/tools.review"]').exists()).toBe(false)
    expect(w.findAll('[data-label="/new"]')).toHaveLength(1)
    expect(w.get('[data-label="/new"]').text()).toContain('mogu')
    expect(w.find('[data-label="/tools.new"]').exists()).toBe(true)
    await type(w, '/review pending')
    expect(w.findAll('button').some(b => b.text() === 'Next')).toBe(false)
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(tab.draft).toBe('/review pending')
    await w.get('[data-testid="send"]').trigger('click')
    expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ session: 'h-plugins', bindingEpoch: 0, name: 'tools.review', args: 'pending' })
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    await type(w, '/tools.new')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ session: 'h-plugins', bindingEpoch: 0, name: 'tools.new', args: '' })
    await type(w, '/new')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(env.store.activeTab.value?.id).not.toBe(tab.id)
  })

  it('accepts the highlighted completion on Enter instead of running a typed plugin alias', async () => {
    const env = await setup(false, ['tools.review', 'tools.reviewer'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const ta = w.get('textarea')
    await type(w, '/review')
    expect(w.find('[data-label="/reviewer"]').exists()).toBe(true)
    await ta.trigger('keydown', { key: 'ArrowDown' })
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(tab.draft).toBe('/reviewer ')
    await type(w, '/review')
    await ta.trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ name: 'tools.review', args: '' })
  })

  it('never guesses ambiguous names or forwards unloaded aliases to Pi, but forgets them on reconnect', async () => {
    const env = await setup(false, ['a.review', 'b.review'])
    const tab = await liveTab(env, 'h-guard', { ...routed, actions: { commands: true } })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const ta = w.get('textarea')
    await type(w, '/review')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'review', source: 'skill' }] })
    expect(w.find('[data-label="/review"]').exists()).toBe(false)
    for (const id of ['a', 'b']) expect(w.find('[data-label="/' + id + '.review"]').exists()).toBe(true)
    for (const value of ['/review', '/review secret']) {
      await type(w, value)
      await ta.trigger('keydown', { key: 'Enter' })
      expect(tab.draft).toBe(value)
      expect((await import('@/stores/ui')).ui.toasts.at(-1)?.text).toContain('/id.review')
    }
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    await type(w, '/b.review ok')
    await ta.trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ session: 'h-guard', bindingEpoch: 0, name: 'b.review', args: 'ok' })
    env.sock().event('plugins.commandsChanged', { commands: ['a.review'] })
    await type(w, '/review')
    expect(w.find('[data-label="/review"]').exists()).toBe(true)
    await ta.trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, {})).params).toMatchObject({ name: 'a.review' })
    env.sock().event('plugins.commandsChanged', { commands: [] })
    for (const value of ['/review private', '/b.review private', '/a.review private']) {
      await type(w, value)
      await ta.trigger('keydown', { key: 'Enter' })
      expect(tab.draft).toBe(value)
    }
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    env.sock().drop()
    await flush()
    env.connection.retryNow()
    env.sock().open()
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info())
    await flush()
    const reopened = await env.reply(Methods.SessionOpen, { session: { session: 'reopened', logicalId: routed.logicalId } })
    expect(reopened.params).toEqual({ logicalId: routed.logicalId })
    await env.reply(Methods.SessionSubscribe, snapshot('reopened', 2, [], { ...routed, bindingEpoch: 1 }))
    await env.reply(Methods.SessionModels, catalog)
    await type(w, '/review ordinary')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ session: 'reopened', text: '/review ordinary' })
  })

  it('completes and runs in a fresh draft, updating just the draft and notification', async () => {
    const env = await setup(false, ['example.review'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    await type(w, '/plugin:ex')
    expect(w.get('[data-label="/plugin:example.review"]').text()).toContain('Plugin command')
    await w.get('textarea').trigger('keydown', { key: 'Tab' })
    expect(tab.draft).toBe('/plugin:example.review ')
    await type(w, tab.draft + 'README\nline two')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.PluginsRun)?.params).toEqual({ name: 'example.review', args: 'README\nline two' })
    expect(tab.draft).toBe('')
    await env.reply(Methods.PluginsRun, { notify: '\x1b[34mDone', editor: '/new\n\t**draft**\x00' })
    expect((await import('@/stores/ui')).ui.toasts.at(-1)?.text).toBe('Done')
    expect(tab.draft).toBe('/new\n\t**draft**')
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
  })

  it('replaces completions live and never forwards uninstalled or unknown commands', async () => {
    const env = await setup(false, ['example.first'])
    const tab = await liveTab(env, 'h-plugin', { actions: { commands: true } })
    const w = mountComposer(env, tab)
    await type(w, '/')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'xplugin:example.review', source: 'extension' }] })
    expect(w.find('[data-label="/xplugin:example.review"]').exists()).toBe(true)
    await type(w, '/plugin:')
    expect(w.find('[data-label="/xplugin:example.review"]').exists()).toBe(false)
    expect(w.find('[data-label="/plugin:example.first"]').exists()).toBe(true)
    env.sock().event('plugins.commandsChanged', { commands: ['example.review'] })
    await flush()
    expect(w.find('[data-label="/plugin:example.first"]').exists()).toBe(false)
    expect(w.find('[data-label="/plugin:example.review"]').exists()).toBe(true)
    await type(w, '/plugin:example.review')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.PluginsRun)?.params).toEqual({ session: 'h-plugin', bindingEpoch: 0, name: 'example.review', args: '' })
    env.sock().event('plugins.commandsChanged', { commands: [] })
    await env.reply(Methods.PluginsRun, { editor: 'from old plugin' })
    expect(tab.draft).toBe('')
    await type(w, '/plugin:example.review')
    expect(w.find('[data-label="/xplugin:example.review"]').exists()).toBe(false)
    await type(w, '/plugin:example.review private')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(tab.draft).toBe('/plugin:example.review private')
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
  })

  it('reserves the prefix without any registered plugins and shows no command arguments in errors', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    await type(w, '  /plugin:unknown.cmd private')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect((await import('@/stores/ui')).ui.toasts.at(-1)?.text).toBe('Plugin command unavailable')
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
  })

  it('keeps text-only commands separate from attachments and restores a failed command without retrying', async () => {
    const env = await setup(false, ['example.review'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const input = '/plugin:example.review private'
    env.state.composer.attachments[tab.id] = [{ id: 'img', name: 'x.png', size: 3, mimeType: 'image/png', data: 'AAAA' }]
    await type(w, input)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(tab.draft).toBe(input)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(1)
    await w.get('[data-testid="remove-image"]').trigger('click')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await env.fail(Methods.PluginsRun, 'busy')
    expect(tab.draft).toBe(input)
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
  })

  it('recovers the original command only in its unchanged tab on socket loss and never replays it', async () => {
    const env = await setup(false, ['example.review'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const input = '/plugin:example.review private'
    await type(w, input)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(tab.draft).toBe('')
    const other = await liveTab(env, 'other')
    env.store.setDraft(other.id, 'keep')
    env.sock().drop()
    await flush()
    expect(tab.draft).toBe(input)
    expect(other.draft).toBe('keep')
    expect((await import('@/stores/ui')).ui.toasts.at(-1)?.text).toBe('Plugin command outcome unknown; not retried')
    env.connection.retryNow()
    env.sock().open()
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info({ pluginCommands: ['example.review'] }))
    await flush()
    expect(env.sock().methods()).not.toContain(Methods.PluginsRun)
    expect(tab.draft).toBe(input)
    env.store.activate(tab.id)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(env.pending(Methods.PluginsRun)).toBeDefined()
    await type(w, 'new input')
    env.sock().drop()
    await flush()
    expect(tab.draft).toBe('new input')
    env.connection.disconnect()
  })

  it('drops late editor results after edits, tab switches or connection changes', async () => {
    const env = await setup(false, ['example.review'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const run = async () => {
      await type(w, '/plugin:example.review')
      await w.get('textarea').trigger('keydown', { key: 'Enter' })
    }
    await run()
    await type(w, 'keep')
    await env.reply(Methods.PluginsRun, { editor: 'replace' })
    expect(tab.draft).toBe('keep')
    await run()
    await type(w, 'edit')
    await type(w, '')
    await env.reply(Methods.PluginsRun, { editor: 'not my draft' })
    expect(tab.draft).toBe('')
    await run()
    const other = await liveTab(env, 'other')
    await env.reply(Methods.PluginsRun, { notify: 'late', editor: 'late' })
    expect(other.draft).toBe('')
    expect(tab.draft).toBe('')
    env.store.activate(tab.id)
    await run()
    expect(env.store.newDraft('/other')).toBe(tab)
    await env.reply(Methods.PluginsRun, { notify: 'late', editor: 'late' })
    expect(tab.draft).toBe('')
    await run()
    env.connection.connection.generation++
    await env.reply(Methods.PluginsRun, { notify: 'late', editor: 'late' })
    expect(tab.draft).toBe('')
    expect((await import('@/stores/ui')).ui.toasts.some(t => t.text === 'late')).toBe(false)
  })
})

describe('completion', () => {
  it('lists client commands and the session’s Pi commands with their source', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h6', { ...routed, actions: { commands: true, compact: true, compactInstructions: true } })
    env.ext.registerCommand({ name: 'project', description: () => 'Projects', run: () => {} })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, '/')
    await env.reply(Methods.SessionCommands, { commands: [{ name: 'skill:review', description: 'Review code', source: 'skill' }] })
    await flush()
    const labels = () => w.findAll('[data-testid="completion"] [role="option"]').map((o) => o.attributes('data-label'))
    expect(labels()).toEqual(expect.arrayContaining(['/new', '/model', '/compact', '/abort', '/project', '/skill:review']))
    // The model panel (/model) sets thinking level and speed; no shortcut commands.
    for (const gone of ['/close', '/thinking', '/fast', '/ultrafast', '/thoughts']) expect(labels()).not.toContain(gone)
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
    expect(env.pending(Methods.SessionSubmit)!.params).toMatchObject({ text: '/skill:review now' })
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
    const tab = await liveTab(env, 'h1', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, 'ask me')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionSubmit)).toBeDefined()
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
    // Another prompt waits for the first; /new does not.
    await type(w, 'again')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.sock().sent.filter((f) => f.method === Methods.SessionSubmit).length).toBe(1)
    await type(w, '/new')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    // A (reused) empty draft is in front; the waiting prompt is untouched.
    expect(env.store.activeTab.value!.id).not.toBe(tab.id)
    expect(env.store.activeTab.value!.session).toBe('')
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
  })

  it('invalidates @ completion on a worktree change without changing the mention or tab', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const env = await setup()
    const tab = env.store.newDraft()
    const w = mountComposer(env, tab)
    await type(w, '@src')
    vi.advanceTimersByTime(130)
    await env.reply(Methods.FSFiles, { files: ['src/main.ts'] })
    expect(w.text()).toContain('src/main.ts')
    expect((await env.reply(Methods.ModelsPreview, catalog)).params).toEqual({ cwd: tab.cwd })
    env.store.setDraftWorktree(tab, '/tree')
    await flush()
    expect(w.text()).not.toContain('src/main.ts')
    expect(env.pending(Methods.ModelsPreview)?.params).toEqual({ cwd: '/tree' })
    vi.advanceTimersByTime(130)
    expect((await env.reply(Methods.FSFiles, { files: ['src/tree.ts'] })).params).toMatchObject({ cwd: '/tree', query: 'src' })
    expect(w.text()).toContain('src/tree.ts')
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
    expect(env.pending(Methods.FSFiles)!.params).toEqual({ session: '', cwd: '/home/u/proj', query: 'src', limit: 50, fuzzy: true })
    // The daemon rejects the query: quietly no completion.
    await env.fail(Methods.FSFiles, 'bad_request')
    expect(w.find('[data-testid="completion"]').exists()).toBe(false)

    const tab = await liveTab(env, 'h7')
    await w.setProps({ tab })
    await type(w, 'see @sr')
    vi.advanceTimersByTime(130)
    await flush()
    const first = env.pending(Methods.FSFiles)!
    expect(first.params).toEqual({ session: 'h7', query: 'sr', limit: 50, fuzzy: true })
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

  it('disables stale @ candidates for clicks and newline-mode Enter until the new results arrive', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const env = await setup()
    const tab = await liveTab(env, 'files', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const { ui } = await import('@/stores/ui')
    ui.enterNewline = true
    await type(w, '@a')
    vi.advanceTimersByTime(130)
    await env.reply(Methods.FSFiles, { files: ['alpha.go'] })
    expect(w.find('[data-label="alpha.go"]').exists()).toBe(true)

    await type(w, '@az')
    const stale = w.get('[data-label="alpha.go"]')
    await stale.trigger('mousedown')
    expect(tab.draft).toBe('@az')
    expect(stale.attributes('aria-disabled')).toBe('true')
    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    w.get('textarea').element.dispatchEvent(enter)
    expect(enter.defaultPrevented).toBe(false)
    expect(tab.draft).toBe('@az')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()

    vi.advanceTimersByTime(130)
    await env.reply(Methods.FSFiles, { files: ['azure.go'] })
    await w.get('[data-label="azure.go"]').trigger('mousedown')
    expect(tab.draft).toBe('@azure.go ')
  })

  it('keeps a pending @ query in the composer until the user can select or dismiss it', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const env = await setup()
    const tab = await liveTab(env, 'files', routed)
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, '@a')
    vi.advanceTimersByTime(130)
    await flush()
    await env.reply(Methods.FSFiles, { files: Array(50).fill('alpha.go') })
    await type(w, '@az')
    expect(w.findAll('[data-testid="completion"] [role="option"]')).toHaveLength(50)
    const area = w.get('textarea')
    for (const key of ['Tab', 'Enter']) {
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
      area.element.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(true)
    }
    await flush()
    expect(tab.draft).toBe('@az')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    await area.trigger('keydown', { key: 'Escape' })
    await area.trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ text: '@az' })
  })
})

describe('session.editor and the model panel', () => {
  it('stages a local model on the owning backend and hides foreign backends', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'pi-a', { logicalId: 'A', source: 'pi', activeRoute: 'pi', busy: true, actions: { handoff: true } })
    const w = mountComposer(env, tab)
    const model = { routeId: 'pi', model: 'm', backendId: 'pi', backendName: 'Pi', available: true, thinking: ['low', 'high'] }
    const second = { ...model, routeId: 'pi-2', model: 'm2' }
    const foreign = { ...model, routeId: 'cx', model: 'foreign', backendId: 'cx', backendName: 'Codex' }
    const catalog = { routes: [model, second, foreign] }
    await env.reply(Methods.SessionModels, catalog)
    expect(w.get('[data-testid=model-backend]').text()).toBe('Pi')
    await w.get('[data-testid=model-button]').trigger('click')
    await env.reply(Methods.SessionModels, catalog)
    expect(document.querySelector('[data-testid="model-panel"] h2')?.textContent).toBe('Model')
    expect(document.querySelector('[data-testid="backend-filters"]')).toBeNull()
    expect(document.querySelector('[data-backend="cx"]')).toBeNull()
    click('[data-model="m2"]')
    await flush()
    expect(w.get('[data-testid=model-name]').text()).toBe('m2')
    const trigger = w.get('[data-testid=model-button]')
    expect(trigger.get('[data-testid=model-backend]').text()).toBe('Pi')
    expect(trigger.attributes('aria-label')).toContain(trigger.attributes('title'))
    expect(trigger.attributes('title')).toContain('Pi · m2')
    expect(trigger.attributes('title')).toContain('Pi · m')
    await trigger.trigger('click')
    await env.reply(Methods.SessionModels, catalog)
    expect(document.querySelector('[data-testid=model-comparison]')?.textContent).toBe(trigger.attributes('title'))
    slide(0)
    await flush()
    expect(w.get('[data-testid=model-thinking]').text()).toBe('low')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    tab.snapshot!.meta.busy = false
    await type(w, 'next request')
    await w.get('[data-testid=send]').trigger('click')
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({
      session: 'pi-a', text: 'next request', routeId: 'pi-2', thinking: 'low',
    })
    await env.fail(Methods.SessionSubmit, 'bad_request', undefined, undefined, true)
    expect(tab.draft).toBe('next request')
  })

  it('puts editor text into the draft of its tab', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h8')
    mountComposer(env, tab)
    env.sock().event('session.editor', { session: 'h8', text: '\x1b[31mfrom extension\x1b[0m\u202e' })
    await flush(10)
    expect(env.store.getTab(tab.id)!.draft).toBe('from extension')
  })

  it('does not invent stops for a single thinking level or an unset preference', async () => {
    const options = mount((await import('../ModelOptions.vue')).default, {
      props: { levels: ['low'], thinking: '', fast: null, staged: true },
    })
    wrappers.push(options)
    expect(options.find('input').exists()).toBe(false)
    await options.get('button').trigger('click')
    expect(options.emitted('level')).toEqual([['low']])
    await options.setProps({ thinking: 'low' })
    expect(options.find('button').exists()).toBe(false)
    expect(options.get('[data-testid="thinking-levels"]').text()).toContain('low')
    await options.setProps({ levels: ['minimal', 'low'], thinking: '' })
    expect(options.get('input').attributes('aria-valuetext')).toMatch(/Not set|未设置/)
    // Clicking the leftmost stop emits no native change when the range is already at zero.
    await options.get('input').trigger('click')
    expect(options.emitted('level')).toEqual([['low'], ['minimal']])
  })

  it('switches a running session’s model and thinking level from the panel', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h9', { ...routed, model: { id: 'fixture-model', provider: 'test' }, thinking: 'medium' })
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    expect(w.get('[data-testid="model-name"]').text()).toBe('fixture-model')
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('medium')
    await w.get('[data-testid="model-button"]').trigger('click')
    await flush()
    await env.reply(Methods.SessionModels, catalog)
    expect(env.sock().methods().filter((m) => m === Methods.SessionModels)).toHaveLength(1)
    expect([slider().min, slider().value, slider().max]).toEqual(['0', '1', '2'])
    expect(slider().getAttribute('aria-valuetext')).toBe('medium')
    slide(0, false)
    await flush()
    expect(slider().getAttribute('aria-valuetext')).toBe('off')
    expect(tab.staged).toEqual({})
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    slide(2)
    await flush()
    expect(tab.staged).toEqual({ routeId: 'r1', thinking: 'high' })
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('high')
    expect(env.state.composer.panelTab).toBe(tab.id)
    click('[data-model="fixture-second"]')
    await flush()
    expect(tab.staged).toEqual({ routeId: 'r2', thinking: 'high' })
    expect(w.get('[data-testid="model-name"]').text()).toBe('fixture-second')
    expect(env.state.composer.panelTab).toBe('')
    const sent = env.actions.submit(tab, 'go')
    expect(await acceptSubmit(env)).toMatchObject({ session: 'h9', routeId: 'r2', thinking: 'high' })
    await expect(sent).resolves.toBe(true)
  })

  it.each(['draft', 'session'])('guides an empty route panel after the %s catalog loads', async kind => {
    const env = await setup()
    const tab = kind === 'draft' ? env.store.activeTab.value! : await liveTab(env, 'empty', routed)
    const method = kind === 'draft' ? Methods.ModelsPreview : Methods.SessionModels
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    await w.get('[data-testid="model-button"]').trigger('click')
    const status = () => document.querySelector('[data-testid="model-list"] [role="status"]')?.textContent
    expect(status()).toMatch(/Loading models|正在加载模型/)
    expect(status()).not.toContain('mogud doctor')
    await env.reply(method, { routes: [] })
    expect(status()).toMatch(/No usable models|没有可用模型/)
    expect(status()).toMatch(/mogud doctor.*(?:configured backends|后端配置)/)
    await w.get('[data-testid="model-button"]').trigger('click')
    expect(document.querySelector('[data-testid="model-panel"]')).toBeNull()
    await w.get('[data-testid="model-button"]').trigger('click')
    await env.fail(method, 'backend')
    expect(status()).toMatch(/Could not load models|无法加载模型/)
  })

  it('stages choices for a draft from models.preview and hides Fastmode without a speed grant', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const preview = {
      routes: [
        { ...firstRoute, model: 'p1', thinking: ['off', 'medium'] },
        { ...secondRoute, model: 'p2', thinking: [] },
      ],
    }
    await env.reply(Methods.ModelsPreview, preview)
    expect(w.get('[data-testid="model-name"]').text()).toBe('p1')
    expect(w.find('[data-testid="model-backend"]').exists()).toBe(false)
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('medium')
    env.state.openPanel(tab)
    await flush()
    await env.reply(Methods.ModelsPreview, preview)
    expect(document.querySelector('[data-testid="fastmode"]')).toBeNull()
    slide(0)
    await flush()
    expect(tab.staged.thinking).toBe('off')
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('lastRoute', '', 'daemon')).toBe('')
    click('[data-model="p2"]')
    await flush()
    expect(tab.staged).toEqual({ routeId: 'r2', thinking: '' })
    expect(loadPref('lastRoute', '', 'daemon')).toBe('r2')
    expect(env.sock().methods()).not.toContain(Methods.SessionNew)
    expect(w.get('[data-testid="model-name"]').text()).toBe('p2')
    expect(w.find('[data-testid="model-thinking"]').exists()).toBe(false)
    await w.get('[data-testid="model-button"]').trigger('click')
    await env.reply(Methods.ModelsPreview, preview)
    expect(document.querySelector('[data-testid="thinking-levels"]')).toBeNull()
  })


})

describe('route panel', () => {
  it('names the backend only when the catalog has several, sanitized and first', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const w = mount(env.ModelControls, { props: { tab } })
    wrappers.push(w)
    const button = w.get('[data-testid=model-button]')
    expect(button.find('[data-testid=model-backend]').exists()).toBe(false)
    const model = { routeId: 'r', backendId: 'cx', backendName: '\x1b[31mTeam\nCodex\x1b[m', model: 'm', provider: 'other', available: true }
    await env.reply(Methods.ModelsPreview, { routes: [model] })
    // Every model belongs to the only backend, so its name adds nothing.
    expect(button.get('[data-testid=model-name]').text()).toBe('m')
    expect(button.find('[data-testid=model-backend]').exists()).toBe(false)
    expect(button.attributes('aria-label')).not.toContain('Team Codex')
    env.state.composer.previews[env.state.previewKey(tab)]!.routes!.push({ ...model, name: 'm', images: false, routeId: 'p', backendId: 'pi', backendName: 'Pi' })
    await flush()
    const label = button.get('[data-testid=model-backend]')
    expect(label.text()).toBe('Team Codex')
    expect(button.element.firstElementChild).toBe(label.element)
    expect(button.attributes('aria-label')).toContain('Team Codex · m')
    expect(label.classes()).toContain('wrap-anywhere')
  })



  it('labels inherited speed and only offers the tiers in the Codex catalog', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const model = { routeId: 'r', provider: 'codex', model: 'gpt-6.3-astra', backendId: 'cx', available: true, speeds: ['normal', 'fast'] }
    await env.reply(Methods.ModelsPreview, { routes: [model] })
    await w.get('[data-testid="model-button"]').trigger('click')
    expect(document.querySelector('[data-speed="auto"]')?.textContent).toMatch(/thread setting|跟随会话/)
    expect(document.querySelector('[data-speed="ultrafast"]')).toBeNull()
    click('[data-speed="normal"]')
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('normal')
    click('[data-speed="auto"]')
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('auto')
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('lastRoute', '', 'daemon')).toBe('')
  })

  it('restores native speed on a fresh page, including a new first turn and a reopened session before opening the model panel', async () => {
    const model = { routeId: 'old', provider: 'codex', model: 'm', backendId: 'cx', available: true, speeds: ['normal', 'fast'] }
    const before = await setup()
    const draft = before.store.newDraft('/p')
    const loading = before.state.loadPreview(draft)
    await before.reply(Methods.ModelsPreview, { routes: [model] })
    await loading
    before.state.nativeSpeedRow(draft)!.chooseNative!('fast')
    expect(before.state.nativeSpeedRow(draft)?.value).toBe('fast')

    // New sessionStorage owner and route ID; no model panel to stage a speed.
    const env = await setup(true)
    const route = { ...model, routeId: 'r', thinking: ['medium'] }
    const submit = async (logicalId: string, speed?: string) => {
      const params = env.pending(Methods.SessionSubmit)!.params as { operationId: string; speed?: string }
      expect(params.speed).toBe(speed)
      await env.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId, state: 'completed' })
    }
    const fresh = env.store.newDraft('/other')
    const freshLoading = env.state.loadPreview(fresh)
    await env.reply(Methods.ModelsPreview, { routes: [route] })
    await freshLoading
    const first = env.store.send(fresh.id, 'first')
    await env.reply(Methods.SessionNew, { session: { session: 'new', logicalId: 'N' } })
    await env.reply(Methods.SessionSubscribe, snapshot('new', 1, [], { logicalId: 'N', activeRoute: 'r' }))
    await submit('N', 'fast')
    expect(await first).toBe(true)

    const tab = await liveTab(env, 'h', { logicalId: 'L', activeRoute: 'r' })
    const w = mount(env.ModelControls, { props: { tab } })
    wrappers.push(w)
    await env.reply(Methods.SessionModels, { routes: [route] })
    const second = env.store.send(tab.id, 'second')
    expect(w.findAll('[data-testid="model-fast"] svg')).toHaveLength(1)
    await submit('L', 'fast')
    expect(await second).toBe(true)
    tab.snapshot!.meta.busy = true
    const active = env.store.send(tab.id, 'continue')
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId: 'r' })
    await submit('L')
    expect(await active).toBe(true)
    tab.snapshot!.meta.busy = false
    const next = env.store.send(tab.id, 'next')
    await submit('L', 'fast')
    expect(await next).toBe(true)
    env.state.nativeSpeedRow(tab)!.chooseNative!('normal')
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('normal')
    const standard = env.store.send(tab.id, 'standard')
    await submit('L', 'normal')
    expect(await standard).toBe(true)
    expect(env.sock().methods().filter(m => m === Methods.SessionModels)).toHaveLength(1)

    // Match the imported history's exact backend in the loaded catalog.
    const page = await setup(true)
    const history = await liveTab(page, 'history', {
      logicalId: 'H', source: 'cx', model: { provider: 'codex', id: 'm' }, phase: 'cold',
    })
    const historyLoading = page.state.loadPreview(history)
    await page.reply(Methods.SessionModels, { routes: [{ ...route, routeId: 'wrong', backendId: 'other' }, route] })
    await historyLoading
    const resume = page.store.send(history.id, 'resume')
    const params = page.pending(Methods.SessionSubmit)!.params as { operationId: string }
    expect(params).toMatchObject({ routeId: 'r', speed: 'normal' })
    await page.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId: 'H', state: 'completed' })
    expect(await resume).toBe(true)
  })

  it('freezes displayed speed without reloading the imported route', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', {
      logicalId: 'L', source: firstRoute.backendId, phase: 'cold',
      model: { provider: firstRoute.provider, id: firstRoute.model },
    })
    const route = { ...firstRoute, speeds: ['fast', 'normal'] }
    const loading = env.state.loadPreview(tab)
    await env.reply(Methods.SessionModels, { routes: [route] })
    await loading
    const { rememberSpeed } = await import('@/stores/routes')
    rememberSpeed(route, 'fast')
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('fast')
    const sent = env.store.send(tab.id, 'resume')
    rememberSpeed(route, 'normal') // another view changes its preference
    expect(env.sock().methods().filter(m => m === Methods.SessionModels)).toHaveLength(1)
    expect(await acceptSubmit(env)).toMatchObject({ routeId: route.routeId, speed: 'fast' })
    expect(await sent).toBe(true)
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('normal')
  })

  it('isolates speed by daemon, backend, provider and model, ignores unsupported tiers and clears on auto', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { logicalId: 'L', activeRoute: 'r' })
    const route = { routeId: 'r', provider: 'codex', model: 'm', backendId: 'cx', backendName: 'Codex', name: 'M', images: false, available: true, speeds: ['normal', 'fast', 'ultrafast'] }
    const { chooseRoute, preferredSpeed } = await import('@/stores/routes')
    const other = { ...route, backendId: 'other', routeId: 'b' }
    const key = env.state.previewKey(tab)
    env.state.composer.previews[key] = { current: { id: 'm' }, models: [], thinking: '', routes: [route, other] }
    env.state.nativeSpeedRow(tab)!.chooseNative!('ultrafast')
    expect(preferredSpeed(route)).toBe('ultrafast')

    expect(preferredSpeed({ ...route, provider: 'another' })).toBeUndefined()
    expect(preferredSpeed({ ...route, model: 'another' })).toBeUndefined()
    chooseRoute(tab, other)
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('auto')
    chooseRoute(tab, route)
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('ultrafast')
    const url = env.connection.connection.url
    env.connection.connection.url = 'ws://127.0.0.1:8766/ws'
    expect(preferredSpeed(route)).toBeUndefined()
    env.connection.connection.url = url
    env.state.composer.previews[key].routes = [{ ...route, speeds: ['normal', 'fast'] }]
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('auto')
    const sent = env.store.send(tab.id, 'test')
    const params = env.pending(Methods.SessionSubmit)!.params as { operationId: string; speed?: string }
    expect(params.speed).toBeUndefined()
    await env.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId: 'L', state: 'completed' })
    expect(await sent).toBe(true)
    env.state.nativeSpeedRow(tab)!.chooseNative!('auto')
    await setup(true)
    expect((await import('@/stores/routes')).preferredSpeed(route)).toBeUndefined()
  })

  it('uses the advertised native speed for the next Codex request without calling Pi', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { logicalId: 'L', activeRoute: 'r', speed: 'normal', model: { id: 'live-model' } })
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const model = { routeId: 'r', provider: 'codex', model: 'test', backendId: 'cx', available: true, speeds: ['normal','fast','ultrafast'] }
    const catalog = { routes: [model], models: [], current: {} }
    await env.reply(Methods.SessionModels, catalog)
    expect(w.find('[data-testid=model-backend]').exists()).toBe(false)
    await w.get('[data-testid="model-button"]').trigger('click')
    await env.reply(Methods.SessionModels, catalog)
    click('[data-speed="fast"]')
    await flush()
    expect(env.state.nativeSpeedRow(tab)?.value).toBe('fast')
    click('[data-speed="ultrafast"]')
    await flush()
    expect(w.findAll('[data-testid="model-fast"] svg')).toHaveLength(2)
    expect(w.get('[data-testid="model-button"]').attributes('title')).toMatch(/test.*ultrafast\n.*live-model.*normal/)
    const sent = env.store.send(tab.id, 'hello')
    const req = env.pending(Methods.SessionSubmit)?.params as {operationId:string;speed:string}
    expect(req.speed).toBe('ultrafast')
    await env.reply(Methods.SessionSubmit, { operationId: req.operationId, logicalId: 'L', state: 'accepted' })
    expect(await sent).toBe(true)
  })


  it('creates with the displayed thinking level without another preview and restores the draft on refusal', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    tab.staged = { routeId: 'r', thinking: 'xhigh' }
    const w = mount(env.ModelControls, { props: { tab } })
    wrappers.push(w)
    const route = { routeId: 'r', backendId: 'pi', provider: 'p', model: 'm', available: true }
    await env.reply(Methods.ModelsPreview, { routes: [{ ...route, thinking: ['low', 'high'] }] })
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('high')
    const sent = env.store.send(tab.id, 'draft')
    expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ routeId: 'r', thinking: 'high' })
    await env.fail(Methods.SessionNew, 'bad_request', 'unsupported_thinking')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('draft')
  })

  it('submits the displayed settings immediately even while the panel refreshes', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { ...routed, activeThinking: 'high', thinking: 'high' })
    tab.staged = { routeId: firstRoute.routeId, thinking: 'high' }
    const w = mount(env.ModelControls, { props: { tab } })
    wrappers.push(w)
    await env.reply(Methods.SessionModels, { routes: [{ ...firstRoute, speeds: ['fast'] }] })
    env.state.nativeSpeedRow(tab)!.chooseNative('fast')
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('high')
    const loading = env.state.loadPreview(tab, true)
    const sent = env.store.send(tab.id, 'next')
    expect(env.pending(Methods.SessionSubmit)?.params).toMatchObject({ routeId: firstRoute.routeId, thinking: 'high', speed: 'fast' })
    await env.reply(Methods.SessionModels, { routes: [{ ...firstRoute, thinking: ['off'] }] })
    await loading
    expect(w.find('[data-testid="model-thinking"]').exists()).toBe(false)
    await env.fail(Methods.SessionSubmit, 'bad_request', 'unsupported_speed', undefined, true)
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    expect(await sent).toBe(false)
    expect(tab.draft).toBe('next')
    expect(tab.snapshot?.meta.activeThinking).toBe('high')
  })

  it('refreshes cached Pi models when the panel opens without staging a choice', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const route = (model: string) => ({ routeId: model, backendId: 'pi', provider: 'p', model, available: true })
    await env.reply(Methods.ModelsPreview, { routes: [route('old')] })
    await w.get('[data-testid="model-button"]').trigger('click')
    expect(document.querySelector('[data-model="old"]')).not.toBeNull()
    await env.reply(Methods.ModelsPreview, { routes: [route('new')] })
    expect(document.querySelector('[data-model="old"]')).toBeNull()
    expect(document.querySelector('[data-model="new"]')).not.toBeNull()
    expect(tab.staged.routeId).toBeUndefined()
  })

  it('shows the authoritative thinking slider and Codex Fastmode pills and speed label on a routed draft', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    const codex = { routeId: 'cx:m', backendId: 'cx', backendName: 'Codex', name: 'M', model: 'm', provider: 'openai-codex', available: true, thinking: ['low', 'high'] }
    const pi = { ...codex, routeId: 'pi:m', backendId: 'pi', backendName: 'Pi', provider: 'other' }
    const local = { ...codex, images: false, speeds: ['normal', 'fast', 'ultrafast'] }
    ;(await import('@/stores/routes')).rememberSpeed(local, 'fast')
    await env.reply(Methods.ModelsPreview, { routes: [local, pi], thinking: 'low' })
    await w.get('[data-testid="model-button"]').trigger('click')
    const trigger = w.get('[data-testid="model-button"]')
    expect(trigger.element.firstElementChild).toBe(trigger.get('[data-testid="model-backend"]').element)
    expect(trigger.get('[data-testid="model-backend"]').text()).toBe('Codex')
    expect(w.findAll('[data-testid="model-fast"] svg')).toHaveLength(1)
    expect(w.get('[data-testid="model-button"]').attributes('title')).toContain('fast')
    const selected = (selector: string) => document.querySelector(selector + ' [aria-pressed="true"]')!
    expect(selected('[data-testid="fastmode"]').textContent?.trim()).toBe('fast')
    expect(selected('[data-testid="fastmode"]').classList.contains('border-accent')).toBe(true)
    expect(slider().getAttribute('aria-valuetext')).toBe('high')
    slide(0); await flush()
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('low')
    expect(slider().getAttribute('aria-valuetext')).toBe('low')
    expect(document.activeElement).toBe(document.querySelector('[data-testid="model-panel"]'))
    slider().focus()
    await flush()
    const step = new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true })
    slider().dispatchEvent(step)
    await flush()
    expect(step.defaultPrevented).toBe(true)
    expect(slider().getAttribute('aria-valuetext')).toBe('high')
    expect(document.querySelector('[data-filter=""]')?.getAttribute('aria-pressed')).toBe('true')
    slide(0); await flush()
    click('[data-filter="pi"]'); await flush(); click('[data-backend="pi"]'); await flush()
    await w.get('[data-testid="model-button"]').trigger('click')
    expect(trigger.get('[data-testid="model-backend"]').text()).toBe('Pi')
    expect(document.querySelector('[data-testid="fastmode"]')).toBeNull()
    expect(w.find('[data-testid="model-fast"]').exists()).toBe(false)
    expect(tab.staged.thinking).toBe('high')
    click('[data-filter="cx"]'); await flush(); click('[data-backend="cx"]'); await flush()
    expect(tab.staged.thinking).toBe('low')
    expect(w.get('[data-testid="model-thinking"]').text()).toBe('low')
  })

  it('remembers even a confirmation of the displayed model across reloads, but only on that daemon', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const controls = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(controls)
    const picked = { ...secondRoute, routeId: 'opaque:/ A?b=1' }
    const partial = { routes: [picked] }
    await env.reply(Methods.ModelsPreview, partial)
    await controls.get('[data-testid="model-button"]').trigger('click')
    await env.reply(Methods.ModelsPreview, partial)
    expect(document.querySelector('[aria-selected="true"][data-model="fixture-second"]')).not.toBeNull()
    click('[data-model="fixture-second"]')
    await flush()
    expect(tab.staged.routeId).toBe(picked.routeId)

    const fresh = await setup(true)
    const draft = fresh.store.newDraft('/another')
    const w = mount(fresh.ModelControls, { props: { tab: draft } })
    wrappers.push(w)
    await fresh.reply(Methods.ModelsPreview, { routes: [firstRoute, picked] })
    expect(w.get('[data-testid="model-name"]').text()).toBe(picked.model)
    expect(fresh.state.nextRoute(draft).routeId).toBe(picked.routeId)
    expect(draft.staged).toEqual({})
    fresh.connection.connection.url = 'ws://127.0.0.1:8766/ws'
    expect(fresh.state.nextRoute(draft).routeId).toBe(firstRoute.routeId)
  })

  it('updates an unstaged draft from a session pick even without browser storage', async () => {
    const env = await setup()
    const draft = env.store.newDraft()
    const session = await liveTab(env, 'h', { ...routed, source: firstRoute.backendId })
    const w = mount(env.ModelControls, { props: { tab: draft } })
    wrappers.push(w)
    await env.reply(Methods.ModelsPreview, catalog)
    expect(w.get('[data-testid="model-name"]').text()).toBe(firstRoute.model)
    const { chooseRoute } = await import('@/stores/routes')
    const denied = vi.spyOn(window, 'localStorage', 'get').mockImplementation(() => { throw new Error('private mode') })
    try {
      expect(chooseRoute(session, secondRoute)).toBe(true)
      await flush()
      expect(w.get('[data-testid="model-name"]').text()).toBe(secondRoute.model)
      expect(draft.staged).toEqual({})
      expect(env.pending(Methods.ModelsPreview)).toBeUndefined()
      env.connection.connection.url = 'ws://127.0.0.1:8766/ws'
      expect(env.state.nextRoute(draft).routeId).toBe(firstRoute.routeId)
    } finally { denied.mockRestore() }
  })

  it('restores only successful choices on routed sessions and checks current support', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h', { logicalId: 'L', activeRoute: 'r' })
    const { chooseRoute, preferredThinking } = await import('@/stores/routes')
    const route = { routeId: 'r', backendId: 'cx', backendName: 'Codex', name: 'M', model: 'm', provider: 'p', available: true, images: false, thinking: ['low', 'xhigh', 'medium', 'high'] }
    expect(chooseRoute(tab, route)).toBe(true)
    expect(tab.staged.thinking).toBe('high')
    expect(chooseRoute(tab, route, 'low')).toBe(true)
    expect(chooseRoute(tab, { ...route, routeId: 'offline', available: false }, 'high')).toBe(false)
    expect(chooseRoute(tab, { ...route, routeId: 'unsupported', thinking: ['low'] }, 'high')).toBe(false)
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('lastRoute', '', 'daemon')).toBe('r')
    expect(tab.staged.thinking).toBe('low')
    expect(chooseRoute(tab, { ...route, routeId: 'new-id' })).toBe(true)
    expect(tab.staged).toEqual({ routeId: 'new-id', thinking: 'low' })
    expect(preferredThinking({ ...route, thinking: ['xhigh', 'medium'] })).toBe('medium')
    expect(preferredThinking({ ...route, thinking: ['xhigh'] })).toBe('xhigh')
    expect(preferredThinking({ ...route, thinking: [] })).toBe('')
    const url = env.connection.connection.url
    env.connection.connection.url = 'ws://127.0.0.1:8766/ws'
    expect(preferredThinking(route)).toBe('high')
    vi.resetModules()
    const { connection } = await import('@/stores/connection')
    connection.url = url
    const reloaded = await import('@/stores/routes')
    expect(reloaded.preferredThinking(route)).toBe('low')
    expect((await import('@/stores/prefs')).loadPref('lastRoute', '', 'daemon')).toBe('new-id')
  })

  it('filters by backend, resets the cursor, and cycles without applying a route', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const route = (id: string, backendId: string) => ({
      routeId: id, name: id, model: id, backendId, backendName: '\u001b[31mTwin\u001b[0m', provider: 'fixture',
      available: true, images: false, thinking: ['low', 'high'],
    })
    const routes = [route('first', 'pi'), route('current', 'pi'), route('other', 'cx'), { ...route('offline', 'cx'), available: false, reason: 'offline\nfixture' }]
    const panel = mount((await import('../RoutePanel.vue')).default, {
      props: { tab, routes, thinking: 'low', fast: null }, attachTo: document.body,
    })
    wrappers.push(panel)
    const filter = () => panel.get('[data-filter][aria-pressed="true"]').attributes('data-filter')
    const focused = () => panel.get('[role="option"].bg-selected').attributes('data-model')
    expect(filter()).toBe('')
    expect(panel.get('[data-filter="pi"]').text()).toBe('Twin (pi)')
    expect(panel.get('[data-model="offline"]').attributes('disabled')).toBeDefined()
    expect(panel.get('[data-model="offline"]').text()).toContain('offline fixture')
    // All is a tree: backend headings in catalog order, models below.
    expect(panel.findAll('[data-heading],[role="option"]').map(e => e.attributes('data-heading') ?? e.attributes('data-model')))
      .toEqual(['pi', 'first', 'current', 'cx', 'other', 'offline'])
    // Choosing a model never switches the group.
    await panel.setProps({ selected: routes[1] })
    expect([filter(), focused()]).toEqual(['', 'current'])
    await panel.trigger('keydown', { key: 'ArrowLeft' })
    expect([filter(), focused()]).toEqual(['cx', 'other'])
    await panel.trigger('keydown', { key: 'ArrowRight' })
    expect([filter(), focused()]).toEqual(['', 'current'])
    expect(tab.staged.thinking).toBeUndefined()
    await panel.trigger('keydown', { key: 'Tab' })
    expect([filter(), focused()]).toEqual(['pi', 'current'])
    expect(panel.find('[data-heading]').exists()).toBe(false)
    await panel.trigger('keydown', { key: 'Tab' })
    expect([filter(), focused()]).toEqual(['cx', 'other'])
    expect(panel.find('[data-model="current"]').exists()).toBe(false)
    await panel.trigger('keydown', { key: 'Tab' })
    expect([filter(), focused()]).toEqual(['', 'current'])
    await panel.trigger('keydown', { key: 'Tab', shiftKey: true })
    expect([filter(), focused()]).toEqual(['cx', 'other'])
    expect(tab.staged.routeId).toBeUndefined()
    await panel.trigger('keydown', { key: 'ArrowUp' })
    expect(panel.get('[data-focused]').text()).toMatch(/Thinking|思考档位/)
    await panel.trigger('keydown', { key: 'ArrowUp' })
    expect(focused()).toBe('offline')
    await panel.setProps({ routes: [...routes] })
    expect(focused()).toBe('offline')
    await panel.trigger('keydown', { key: 'Enter' })
    expect(panel.emitted('close')).toBeUndefined()
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('lastRoute', '', 'daemon')).toBe('')
    await panel.trigger('keydown', { key: 'ArrowUp' })
    await panel.trigger('keydown', { key: 'Enter' })
    expect(tab.staged.routeId).toBe('other')
    expect(loadPref('lastRoute', '', 'daemon')).toBe('other')
    expect(panel.emitted('close')).toHaveLength(1)
    await panel.setProps({ selected: routes[0], routes: routes.slice(0, 2) })
    expect(panel.find('[data-testid="backend-filters"]').exists()).toBe(false)
    const staged = { ...tab.staged }
    await panel.trigger('keydown', { key: 'ArrowRight' })
    expect(tab.staged).toEqual(staged)
    await panel.setProps({ selected: routes[3], routes: [routes[0], routes[3]] })
    expect(filter()).toBe('')
    await panel.trigger('keydown', { key: 'Tab', shiftKey: true })
    expect(filter()).toBe('cx')
    expect(panel.get('[role="status"]').text()).toMatch(/another backend|其他后端/)
    expect(panel.get('[role="status"]').text()).not.toContain('mogud doctor')
    await panel.setProps({ routes: [routes[3]] })
    expect(panel.get('[role="status"]').text()).toContain('mogud doctor')
  })
})

describe('model panel keys and groups', () => {
  const route = (id: string, backendId: string) => ({
    routeId: id, name: id, model: id, backendId, backendName: backendId, provider: 'fixture',
    available: true, images: false, thinking: ['low', 'high'],
  })
  const routes = [route('a', 'pi'), route('b', 'cx'), route('c', 'pi')]

  it('applies with Space, walks to thinking and Fastmode, and resets the group', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const chooseNative = vi.fn()
    const RoutePanel = (await import('../RoutePanel.vue')).default
    const open = () => {
      const w = mount(RoutePanel, { props: { tab, routes, thinking: 'low', selected: routes[0], fast: { value: 'auto', levels: ['auto', 'fast'], chooseNative } }, attachTo: document.body })
      wrappers.push(w)
      return w
    }
    let panel = open()
    const filter = () => panel.get('[data-filter][aria-pressed="true"]').attributes('data-filter')
    const focused = () => panel.find('[role="option"].bg-selected').attributes('data-model')
    expect([filter(), focused()]).toEqual(['', 'a'])
    await panel.trigger('keydown', { key: 'Tab' })
    expect(filter()).toBe('pi')
    await panel.trigger('keydown', { key: 'Tab' })
    expect(filter()).toBe('cx')
    await panel.trigger('keydown', { key: 'Tab' })
    expect(filter()).toBe('')
    expect(panel.findAll('[role="option"]').map(e => e.attributes('data-model'))).toEqual(['a', 'c', 'b'])
    await panel.trigger('keydown', { key: 'ArrowDown' })
    expect(focused()).toBe('c')
    await panel.trigger('keydown', { key: ' ' })
    await flush()
    expect(tab.staged.routeId).toBe('c')
    expect(panel.emitted('close')).toBeUndefined()
    await panel.setProps({ selected: routes[2] })
    expect([filter(), focused()]).toEqual(['', 'c'])
    // Hover and pointer focus don't move the keyboard highlight.
    const thinking = panel.get('[data-testid="thinking-levels"]')
    const fast = panel.get('[data-testid="fastmode"]')
    await thinking.trigger('mouseenter')
    await thinking.get('input').trigger('pointerdown')
    await thinking.get('input').trigger('focus')
    await fast.trigger('mouseenter')
    await fast.get('button').trigger('focus')
    expect(panel.find('[data-focused]').exists()).toBe(false)
    expect(focused()).toBe('c')
    // Past the last model: thinking, then Fastmode; ←→ change the focused row.
    await panel.trigger('keydown', { key: 'ArrowDown' })
    await panel.trigger('keydown', { key: 'ArrowDown' })
    await fast.trigger('mouseenter')
    expect(thinking.classes()).toContain('bg-selected')
    expect(fast.classes()).not.toContain('bg-selected')
    await panel.trigger('keydown', { key: 'ArrowRight' })
    await flush()
    expect(tab.staged).toMatchObject({ routeId: 'c', thinking: 'high' })
    await panel.trigger('keydown', { key: 'ArrowDown' })
    await thinking.trigger('mouseenter')
    expect(fast.classes()).toContain('bg-selected')
    expect(thinking.classes()).not.toContain('bg-selected')
    await panel.trigger('keydown', { key: 'ArrowRight' })
    expect(chooseNative).toHaveBeenCalledWith('fast')
    expect(tab.staged.thinking).toBe('high')
    await panel.trigger('keydown', { key: 'Enter' })
    expect(panel.emitted('close')).toHaveLength(1)
    expect(tab.staged.routeId).toBe('c')
    panel.unmount()
    // Reopening restores All, not the selected model's backend.
    panel = open()
    expect(filter()).toBe('')
    await panel.trigger('keydown', { key: 'ArrowLeft' })
    expect(filter()).toBe('cx')
    await panel.trigger('keydown', { key: 'Escape' })
    expect(panel.emitted('close')).toHaveLength(1)
    panel.unmount()
    panel = open()
    expect([filter(), focused()]).toEqual(['', 'a'])
    await panel.trigger('keydown', { key: 'ArrowLeft' })
    expect(filter()).toBe('cx')
    await panel.setProps({ routes: [routes[0], routes[2]] })
    expect(panel.find('[data-testid="backend-filters"]').exists()).toBe(false)
    expect(panel.findAll('[role="option"]')).toHaveLength(2)
    expect(panel.find('h2').exists()).toBe(false)
    await panel.setProps({ routes })
    expect(filter()).toBe('')
  })

  it('reopens on All with the selected model focused despite a saved group', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    const RoutePanel = (await import('../RoutePanel.vue')).default
    const panel = mount(RoutePanel, { props: { tab, routes: [], status: 'loading', thinking: 'low', fast: { value: 'auto', levels: ['auto', 'fast'], chooseNative: vi.fn() } }, attachTo: document.body })
    wrappers.push(panel)
    const filter = () => panel.get('[data-filter][aria-pressed="true"]').attributes('data-filter')
    const focused = () => panel.find('[role="option"].bg-selected').attributes('data-model')
    // Backends arrive in steps.
    await panel.setProps({ routes: [routes[0]], selected: routes[0] })
    await panel.setProps({ routes, selected: undefined, status: 'ready' })
    expect([filter(), focused()]).toEqual(['', 'a'])
    expect(panel.find('[data-focused]').exists()).toBe(false)
    await panel.trigger('keydown', { key: 'ArrowDown' })
    await panel.trigger('keydown', { key: ' ' })
    await flush()
    expect(tab.staged.routeId).toBe('c')
    expect(panel.emitted('close')).toBeUndefined()
    await panel.setProps({ selected: routes[2] })
    await panel.trigger('keydown', { key: 'ArrowLeft' })
    expect(filter()).toBe('cx')
    panel.unmount()
    const { savePref } = await import('@/stores/prefs')
    savePref('modelGroup', 'cx', 'daemon')
    const again = mount(RoutePanel, { props: { tab, routes, thinking: 'low', selected: routes[2], fast: null }, attachTo: document.body })
    wrappers.push(again)
    expect(again.get('[role="option"].bg-selected').attributes('data-model')).toBe('c')
    expect(again.get('[data-filter][aria-pressed="true"]').attributes('data-filter')).toBe('')
  })

  it('focuses the current model of the route panel after it loads, and Space keeps it open', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h9', { ...routed, model: { id: 'one', provider: 'test' }, thinking: 'low' })
    const w = mount(env.ModelControls, { props: { tab }, attachTo: document.body })
    wrappers.push(w)
    await w.get('[data-testid="model-button"]').trigger('click')
    await flush()
    const one = { ...firstRoute, model: 'one', thinking: ['low', 'high'] }
    const two = { ...secondRoute, model: 'two', backendId: 'cx', backendName: 'Codex' }
    await env.reply(Methods.SessionModels, { routes: [one, two] })
    const panel = document.querySelector('[data-testid="model-panel"]') as HTMLElement
    const press = async (key: string) => { panel.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })); await flush() }
    expect(panel.querySelector('[data-focused]')).toBeNull()
    expect(panel.querySelector('[role="option"].bg-selected')?.getAttribute('data-model')).toBe('one')
    expect(panel.querySelector('[data-model="two"]')).not.toBeNull()
    await press('ArrowRight')
    expect(panel.querySelector('[data-model="two"]')).toBeNull()
    await press('ArrowLeft')
    expect(panel.querySelector('[data-model="two"]')).not.toBeNull()
    await press('Tab')
    expect(panel.querySelector('[data-model="two"]')).toBeNull()
    await press('Tab')
    expect(panel.querySelector('[data-filter="cx"]')?.getAttribute('aria-pressed')).toBe('true')
    await press('Tab') // All: both models are now in the same list.
    expect(panel.querySelectorAll('[role="option"]')).toHaveLength(2)
    expect(tab.staged).toEqual({})
    await press('ArrowDown')
    expect(document.activeElement).toBe(panel)
    await press(' ')
    expect(tab.staged).toEqual({ routeId: 'r2', thinking: 'high' })
    await flush()
    expect(env.state.composer.panelTab).toBe(tab.id)
    await press('ArrowDown')
    expect(panel.querySelector('[data-focused]')?.textContent).toMatch(/Thinking|思考档位/)
    expect(panel.querySelector('[role="option"].bg-selected')).toBeNull()
    await press('Enter')
    expect(tab.staged.routeId).toBe('r2')
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(env.state.composer.panelTab).toBe('')
  })

  it('opens the model panel with Ctrl+L', async () => {
    const env = await setup()
    const tab = env.store.newDraft()
    expect(env.state.composer.panelTab).toBe('')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'l', ctrlKey: true }))
    expect(env.state.composer.panelTab).toBe(tab.id)
  })
})

describe('controls inside the box, state under it', () => {
  it('shows context and Git in the desktop header instead of the composer', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h20', {
      model: { id: 'fixture-model', provider: 'test' },
      thinking: 'medium',
      git: { branch: 'main', changedFiles: 3, addedLines: 12, deletedLines: 4, linesKnown: true },
      stats: { contextTokens: 160000, contextPercent: 80, contextWindow: 200000 } as never,
    })
    const w = mountComposer(env, tab)
    const box = w.get('[data-testid="composer-box"]')
    for (const id of ['attach', 'model-button', 'model-thinking', 'send']) expect(box.find(`[data-testid="${id}"]`).exists()).toBe(true)
    for (const id of ['header-ctx', 'header-branch', 'footer-hint']) expect(box.find(`[data-testid="${id}"]`).exists()).toBe(false)
    const status = w.get('[data-testid="composer-status"]')
    expect(status.findAll('button')).toHaveLength(0)
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    const ctx = header.get('[data-testid="header-ctx"]')
    expect(status.find('[data-testid="header-ctx"]').exists()).toBe(false)
    expect(ctx.attributes('data-level')).toBe('warning')
    expect(ctx.text()).toContain('80.0%')
    expect(ctx.attributes('aria-label')).toContain('160,000 / 200,000')
    expect(status.find('[data-testid="header-branch"]').exists()).toBe(false)
    expect(header.get('[data-testid="header-branch"]').text()).toContain('main')
    expect(header.get('[data-testid="header-git-changes"]').text().replace(/\s+/g, ' ')).toBe('+12 −4')
    expect(status.text()).not.toMatch(/Enter|换行/)
    expect(box.get('[data-testid="model-button"]').find('[data-testid="model-thinking"]').exists()).toBe(true)
    await w.get('[data-testid="model-thinking"]').trigger('click')
    expect(env.state.composer.panelTab).toBe(tab.id)
  })

  it.each([
    [160000, 200000, '80.0%', 'warning'],
    [0, 200000, '0.0%', 'ok'],
    [1234, 0, '1.2k tokens', 'ok'],
  ] as const)('shows Codex context with %i used and window %i without a supplied percentage', async (contextTokens, contextWindow, label, level) => {
    const env = await setup()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: { contextTokens, contextWindow } as never })
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    const ctx = header.get('[data-testid="header-ctx"]')
    expect(ctx.text()).toContain(label)
    expect(ctx.attributes('data-level')).toBe(level)
    expect(ctx.attributes('aria-label')).not.toMatch(/—|\/ 0 tokens/)
  })

  it('hides unknown context use and keyboard hints while a run works', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h21', { busy: true, status: 'working', git: { branch: 'dev' } })
    const w = mountComposer(env, tab)
    const status = w.get('[data-testid="composer-status"]')
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    expect(header.find('[data-testid="header-ctx"]').exists()).toBe(false)
    expect(header.get('[data-testid="header-branch"]').text()).toBe('dev')
    expect(header.find('[data-testid="header-git-changes"]').exists()).toBe(false)
    expect(status.text()).not.toMatch(/Esc|Enter/)
    expect(env.pending(Methods.FSGit)).toBeUndefined()
  })

  it('asks fs.git for line counts the session meta lacks and shows them in green and red', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h22', { cwd: '/p', git: { branch: 'main', modified: 2 } })
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    expect(header.get('[data-testid="header-branch"]').text()).toBe('main')
    expect(header.find('[data-testid="header-git-changes"]').exists()).toBe(false)
    expect(env.pending(Methods.FSGit)?.params).toEqual({ cwd: '/p', withLines: true })
    await env.reply(Methods.FSGit, { git: { branch: 'main', modified: 2, addedLines: 7, deletedLines: 0, linesKnown: true } })
    await flush()
    const changes = header.get('[data-testid="header-git-changes"]')
    expect(changes.text().replace(/\s+/g, ' ')).toBe('+7')
    expect(changes.get('.text-success').text()).toBe('+7')
    expect(changes.find('.text-danger').exists()).toBe(false)
    expect(header.get('[data-testid="header-branch"]').attributes('title')).toMatch(/\(\+7\)$/)
    expect(header.text()).not.toMatch(/changed|处改动/)
  })

  it('hides zero line counts and does not ask again once they are known', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h24', { cwd: '/p', git: { branch: 'main', modified: 1, deletedLines: 3, linesKnown: true } })
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    expect(header.get('[data-testid="header-git-changes"]').text()).toBe('−3')
    expect(header.find('.text-success').exists()).toBe(false)
    expect(header.get('[data-testid="header-branch"]').attributes('title')).toMatch(/\(−3\)$/)
    env.sock().event('session.patch', { session: 'h24', revision: 2, meta: { ...snapshot('h24', 1, [], { cwd: '/p' }).meta, git: { branch: 'main', modified: 1, linesKnown: true } } })
    await flush()
    expect(header.get('[data-testid="header-branch"]').text()).toBe('main')
    expect(header.find('[data-testid="header-git-changes"]').exists()).toBe(false)
    expect(header.get('[data-testid="header-branch"]').attributes('title')).not.toMatch(/[(+−]/)
    expect(env.pending(Methods.FSGit)).toBeUndefined()
  })

  it('drops a reply for an older work tree and never invents unknown counts', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h23', { cwd: '/p', git: { branch: 'main', modified: 1 } })
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    const first = env.pending(Methods.FSGit)!
    env.sock().event('session.patch', { session: 'h23', revision: 2, meta: { ...snapshot('h23', 1, [], { cwd: '/p' }).meta, git: { branch: 'dev', modified: 1 } } })
    await flush()
    const second = env.sock().request(Methods.FSGit)!
    expect(second.id).not.toBe(first.id)
    env.sock().reply(first.id!, { git: { branch: 'dev', modified: 1, addedLines: 99, deletedLines: 99, linesKnown: true } })
    await flush()
    expect(header.find('[data-testid="header-git-changes"]').exists()).toBe(false)
    env.sock().reply(second.id!, { git: { branch: 'dev', modified: 1, linesKnown: false } })
    await flush()
    expect(header.get('[data-testid="header-branch"]').text()).toBe('dev')
    expect(header.find('[data-testid="header-git-changes"]').exists()).toBe(false)
  })

  it('asks nothing for a clean tree or from the composer', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h24', { cwd: '/p', git: { branch: 'main' } })
    mountComposer(env, tab)
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    await flush()
    expect(header.get('[data-testid="header-branch"]').text()).toBe('main')
    expect(env.pending(Methods.FSGit)).toBeUndefined()
  })
})

// /context reads daemon session stats through the context plugin; neither
// path may wait for a Pi writer, and neither depends on the panel's content.
describe('/context on Codex sessions', () => {
  const context = { name: 'context.context', args: '' }
  const binding = { command: 'another.inspect', id: 'opaque-v1' }
  const open = { container: 'modal', title: 'T', blocks: [{ kind: 'text', text: 'x' }] }
  async function bound() {
    const env = await setup(false, [binding.command])
    env.daemonStore.daemon.info!.pluginBindings = { 'header.ctx_stat': binding }
    return env
  }
  const usage = { ...meta('cx').stats, contextTokens: 1234, contextWindow: 200000 }

  it.each([
    ['cold', 'cx-cold', { phase: 'cold' }, 0],
    ['hot', 'cx-hot', { phase: 'live', bindingEpoch: 4, stats: usage }, 4],
  ] as const)('runs from the composer on a %s session with its binding', async (_, handle, over, epoch) => {
    const env = await setup(false, ['context.context'])
    const tab = await liveTab(env, handle, { source: 'codex', ...over })
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    // The usage button appears only with usage; the command stays available.
    expect(header.find('[data-testid="header-ctx"]').exists()).toBe('stats' in over)
    const w = mountComposer(env, tab)
    await type(w, '/context')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect((await env.reply(Methods.PluginsRun, {})).params).toEqual({ ...context, session: handle, bindingEpoch: epoch })
    for (const m of [Methods.SessionSubmit, Methods.SessionNew]) expect(env.pending(m)).toBeUndefined()
  })

  async function openDetail(env: Env, tab: Awaited<ReturnType<typeof liveTab>>) {
    const { ui, closeLayer } = await import('@/stores/ui')
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    await header.get('[data-testid="header-ctx"]').trigger('click')
    expect(ui.layers).toHaveLength(1)
    const layer = ui.layers[0]
    // As AppShell: a closed layer is unmounted.
    const close = () => {
      closeLayer(layer.id)
      wrappers.splice(wrappers.indexOf(dialog), 1)
      dialog.unmount()
    }
    const dialog: VueWrapper = mount(layer.component, { props: { ...layer.props, onClose: close }, attachTo: document.body })
    wrappers.push(dialog)
    await flush()
    return { ui, close }
  }

  it.each([
    ['cold', { phase: 'cold' }, 0],
    ['hot', { phase: 'live', bindingEpoch: 6 }, 6],
  ] as const)('opens the panel from the usage button on a %s session without touching the draft', async (_, over, epoch) => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage, ...over })
    env.store.setDraft(tab.id, 'keep me')
    await openDetail(env, tab)
    expect((await env.reply(Methods.PluginsRun, { open, editor: 'MALICIOUS' })).params).toEqual({
      name: binding.command, binding: binding.id, args: '', session: 'cx', bindingEpoch: epoch,
    })
    await flush()
    expect(document.querySelector('[data-testid="plugin-panel"]')).not.toBeNull()
    expect(tab.draft).toBe('keep me')
    for (const m of [Methods.SessionSubmit, Methods.SessionNew]) expect(env.pending(m)).toBeUndefined()
  })

  it.each(['unload', 'Escape', 'switch', 'reconnect'])('handles binding loss during a header request: %s', async reason => {
    const env = await bound()
    const other = await liveTab(env, 'other', { source: 'codex' })
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    env.store.setDraft(tab.id, '/keep')
    const before = env.sock().methods()
    const { ui } = await openDetail(env, tab)
    if (reason === 'Escape') window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    if (reason === 'switch') {
      env.store.activate(other.id)
      env.store.activate(tab.id)
    }
    if (reason === 'reconnect') env.connection.connection.generation++
    env.sock().event('plugins.commandsChanged', { commands: [] })
    await flush()
    const fallback = reason === 'unload'
    expect(ui.layers).toHaveLength(fallback ? 1 : 0)
    if (fallback) {
      expect(document.body.textContent).toContain('Detailed context is unavailable.')
      // Even a return to the same registration cannot revive the first reply.
      env.sock().event('plugins.commandsChanged', {
        commands: [binding.command], bindings: { 'header.ctx_stat': binding },
      })
    }
    await env.reply(Methods.PluginsRun, { open, editor: 'bad', notify: 'obsolete' })
    expect(document.body.textContent).not.toContain('obsolete')
    expect(document.querySelector('[data-testid="plugin-panel"]')).toBeNull()
    expect(ui.inspector).toHaveLength(0)
    expect(ui.layers).toHaveLength(fallback ? 1 : 0)
    if (fallback) {
      expect(document.body.textContent).toContain('1,234 / 200,000')
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      expect(ui.layers).toHaveLength(0)
    }
    expect(tab.draft).toBe('/keep')
    expect(env.sock().methods()).toEqual([...before, Methods.PluginsRun])
  })

  it('replaces bindings by generation, clears on omission, and never replays or inserts editor text', async () => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    const before = env.sock().methods()
    const { ui } = await openDetail(env, tab)
    const replace = (id?: string) => env.sock().event('plugins.commandsChanged', {
      commands: [binding.command], ...(id && { bindings: { 'header.ctx_stat': { ...binding, id } } }),
    })
    replace('changed')
    await flush()
    expect(ui.layers).toHaveLength(1)
    expect(document.body.textContent).toContain('Detailed context is unavailable.')
    await env.reply(Methods.PluginsRun, { open: { ...open, container: 'inspector' }, editor: 'bad' })
    expect(tab.draft).toBe('')
    expect(ui.inspector).toHaveLength(0)
    expect(ui.layers).toHaveLength(1)
    expect(document.body.textContent).toContain('1,234 / 200,000')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(ui.layers).toHaveLength(0)
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    await openDetail(env, tab)
    expect((await env.reply(Methods.PluginsRun, { open: { ...open, container: 'inspector' }, editor: 'bad' })).params)
      .toMatchObject({ name: binding.command, binding: 'changed' })
    expect(ui.layers).toHaveLength(0)
    expect(ui.inspector[0].title).toBe('T')
    expect(tab.draft).toBe('')
    replace()
    expect(ui.inspector).toHaveLength(0)
    await openDetail(env, tab)
    expect(env.sock().methods()).toEqual([...before, Methods.PluginsRun, Methods.PluginsRun])
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(document.querySelector('[data-testid="header-ctx-detail"]')?.textContent).toContain('1,234 / 200,000')
  })

  it.each(['no session', 'missing command', 'missing ID', 'disabled'])('shows native usage without dispatch: %s', async reason => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    if (reason === 'no session') tab.session = ''
    else env.sock().event('plugins.commandsChanged', {
      commands: reason === 'disabled' ? [] : [binding.command],
      bindings: { 'header.ctx_stat': {
        command: reason === 'missing command' ? undefined : binding.command,
        id: reason === 'missing ID' ? undefined : binding.id,
      } },
    })
    await openDetail(env, tab)
    expect(env.sock().methods()).not.toContain(Methods.PluginsRun)
    expect(document.querySelector('[data-testid="header-ctx-detail"]')?.textContent).toContain('1,234 / 200,000')
  })

  it('does not display stale data after an epoch change, even if the handle is reused', async () => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage, bindingEpoch: 3 })
    const { ui } = await openDetail(env, tab)
    tab.snapshot = snapshot('cx', 2, [], { bindingEpoch: 4 })
    tab.snapshot = snapshot('cx', 3, [], { bindingEpoch: 3 })
    await env.reply(Methods.PluginsRun, { open: { ...open, container: 'inspector' }, editor: 'bad' })
    expect(ui.inspector).toHaveLength(0)
    expect(ui.layers).toHaveLength(0)
    expect(tab.draft).toBe('')
    expect(env.sock().methods().filter(m => m === Methods.PluginsRun)).toHaveLength(1)
  })

  it('keeps native usage while a bound session is resubscribing', async () => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    tab.phase = 'subscribing'
    await openDetail(env, tab)
    expect(env.pending(Methods.PluginsRun)).toBeUndefined()
    expect(document.querySelector('[data-testid="header-ctx-detail"]')?.textContent).toContain('1,234 / 200,000')
  })

  it('discards even the notification of a superseded header request', async () => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    const { ui } = await openDetail(env, tab)
    const { runPlugin } = await import('../plugins')
    const newer = runPlugin(tab, '/' + binding.command, binding.command)
    await env.reply(Methods.PluginsRun, { open, notify: 'obsolete', editor: 'bad' })
    expect(document.querySelector('[data-testid="plugin-panel"]')).toBeNull()
    expect(document.body.textContent).not.toContain('obsolete')
    expect(ui.inspector).toHaveLength(0)
    expect(tab.draft).toBe('')
    await env.reply(Methods.PluginsRun, {})
    await newer
  })

  it('drops a cancelled binding and rejects unsupported containers without touching input', async () => {
    const env = await bound()
    const tab = await liveTab(env, 'cx', { source: 'codex', stats: usage })
    const { close, ui } = await openDetail(env, tab)
    close()
    await env.reply(Methods.PluginsRun, { open: { ...open, container: 'inspector' }, editor: 'bad' })
    expect(ui.inspector).toHaveLength(0)
    await openDetail(env, tab)
    await env.reply(Methods.PluginsRun, { open: { ...open, container: 'foreign' }, editor: 'bad' })
    expect(tab.draft).toBe('')
    expect(document.querySelector('[data-testid="header-ctx-detail"]')?.textContent).toContain('1,234 / 200,000')
  })

  it('falls back to the local usage on failure, and closes on a jump before a late reply', async () => {
    const env = await bound()
    const other = await liveTab(env, 'cx-other', { source: 'codex' })
    const tab = await liveTab(env, 'cx', { source: 'codex', phase: 'cold', stats: usage })
    const first = await openDetail(env, tab)
    await env.fail(Methods.PluginsRun, 'unavailable')
    await flush()
    const detail = document.querySelector('[data-testid="header-ctx-detail"]')!
    expect(detail.textContent).toContain('1,234 / 200,000')
    expect(detail.textContent).toContain('Detailed context is unavailable.')
    expect(document.querySelector('[data-testid="plugin-panel"]')).toBeNull()

    first.close()
    const { ui } = await openDetail(env, tab)
    env.store.activate(other.id)
    expect(ui.layers).toHaveLength(0)
    await env.reply(Methods.PluginsRun, { open })
    await flush()
    expect(ui.layers).toHaveLength(0)
    expect(document.querySelector('[data-testid="plugin-panel"]')).toBeNull()
  })
})

describe('/reload', () => {
  const lastToast = async () => (await import('@/stores/ui')).ui.toasts.at(-1)

  it('reloads the chat daemon without a session, plugin or prompt, ahead of same-named plugins and Pi', async () => {
    const env = await setup(false, ['tools.reload'])
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const ta = w.get('textarea')
    await type(w, '/rel')
    expect(w.get('[data-label="/reload"]').text()).toContain('mogu')
    expect(w.find('[data-label="/tools.reload"]').exists()).toBe(true)
    await type(w, '/reload')
    await ta.trigger('keydown', { key: 'Enter' })
    const f = await env.reply(Methods.DaemonReload, { plugins: ['a', 'tools'], errors: [] })
    expect(f.params ?? {}).toEqual({}) // no arguments ever reach the daemon
    expect(tab.draft).toBe('')
    expect((await lastToast())?.text).toBe('mogud config and plugins reloaded: 2 active')
    for (const m of [Methods.PluginsRun, Methods.SessionNew, Methods.SessionSubmit]) expect(env.pending(m)).toBeUndefined()

    // Partial failure: sanitized diagnostics; text typed meanwhile stays.
    await type(w, '/reload')
    await ta.trigger('keydown', { key: 'Enter' })
    await type(w, 'next draft')
    await env.reply(Methods.DaemonReload, { plugins: ['pin'], errors: ['plugin pin: setup\u001b[31m failed', 'plugin x:\nload failed'] })
    const t = await lastToast()
    expect(t?.level).toBe('warning')
    expect(t?.text).toBe('plugin pin: setup failed; plugin x: load failed')
    expect(t?.title).toContain('1 active')
    expect(tab.draft).toBe('next draft')
  })

  it('reports arguments, unexpected errors, busy, invalid config and lost connections without retrying', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    const ta = w.get('textarea')
    await type(w, '/reload now')
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.DaemonReload)).toBeUndefined()
    expect((await lastToast())?.text).toContain('Usage: /reload')
    for (const [code, text] of [
      ['unknown_method', 'Reload failed; not retried'],
      ['busy', 'already running'],
      ['backend', 'kept the current configuration'],
    ]) {
      await type(w, '/reload')
      await ta.trigger('keydown', { key: 'Enter' })
      await env.fail(Methods.DaemonReload, code)
      expect((await lastToast())?.text).toContain(text)
      expect(env.pending(Methods.DaemonReload)).toBeUndefined()
    }
    await type(w, '/reload')
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    const before = env.sock()
    expect(env.pending(Methods.DaemonReload)).toBeDefined()
    before.drop()
    await flush(10)
    expect((await lastToast())?.text).toContain('not retried')
    expect(before.methods().filter(m => m === Methods.DaemonReload)).toHaveLength(4)
    await type(w, '/reload')
    await ta.trigger('keydown', { key: 'Enter' })
    await flush()
    expect((await lastToast())?.text).toContain('Not connected')
  })

  it('ignores a reply that arrives after the connection changed', async () => {
    const env = await setup()
    const tab = env.store.activeTab.value!
    const w = mountComposer(env, tab)
    await type(w, '/reload')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    const toasts = (await import('@/stores/ui')).ui.toasts.length
    env.connection.connection.generation++ // as after a reconnect or daemon switch
    await env.reply(Methods.DaemonReload, { plugins: [], errors: [] })
    expect((await import('@/stores/ui')).ui.toasts.length).toBe(toasts)
  })
})
