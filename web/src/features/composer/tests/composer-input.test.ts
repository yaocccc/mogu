import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { SessionMeta } from '@/protocol/types'
import { flush, snapshot, startTestDaemon } from '../../../../tests/helpers'
import { type Env, setup, firstRoute, secondRoute, catalog, routed, acceptSubmit, liveTab, wrappers, mountComposer, type } from '../../../../tests/composer-helpers'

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
    ['not_accepted', true], ['unknown', true], ['turn_failed', false], ['interrupted', false],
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
    env.sock().event('session.operationChanged', { ...op, state, reason, notDelivered: reason === 'not_accepted', seq: 2 })
    await flush()
    expect(tab.draft).toBe(restore ? text : 'later')
    expect(env.state.attachmentsOf(tab.id)).toEqual([restore ? original : newer])
    expect(other.draft).toBe('different session')
    expect(env.state.attachmentsOf(other.id)).toEqual([])
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
  })

  it('restores the original image on a lost reply despite an identical uncorrelated history item', async () => {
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
    expect(env.state.attachmentsOf(tab.id)).toEqual([first])
    expect(tab.draft).toBe('')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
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

  it('drops pending image reads when a handoff replaces the same New draft', async () => {
    const env = await setup()
    const tab = env.store.newDraft('/p')
    const w = mountComposer(env, tab)
    await env.reply(Methods.ModelsPreview, catalog)
    const first = delayedPick(w)
    const queued = delayedPick(w)
    await flush()
    expect(first.read).toHaveBeenCalledOnce()
    expect(env.store.openHandoffDraft({ cwd: '/p', draft: 'handoff', targetBackend: 'other' })).toBe(tab)
    first.finish()
    queued.finish()
    await flush(16)
    expect(env.state.attachmentsOf(tab.id)).toEqual([])
    expect(queued.read).not.toHaveBeenCalled()
    expect(tab.draft).toBe('handoff')
    expect(env.pending(Methods.SessionNew)).toBeUndefined()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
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
    // Two concurrent reads straddle the same 8 MiB limit in both modes.
    const stress = process.env.MOGU_STRESS === '1'
    if (!stress) env.state.updateImages(tab, [{ id: 'seed', name: 'seed.png', size: 8 * 1024 * 1024 - 10, mimeType: 'image/png', data: 'AAAA' }])
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await flush()
    const bytes = new Uint8Array(stress ? 5 * 1024 * 1024 : 8)
    bytes.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
    const input = w.get('[data-testid="file-input"]').element as HTMLInputElement
    const pick = (name: string) => {
      const file = new File([bytes], name, { type: 'image/png' })
      const read = vi.spyOn(file, 'arrayBuffer')
      Object.defineProperty(input, 'files', { configurable: true, value: [file] })
      input.dispatchEvent(new Event('change'))
      return read
    }
    const { ui } = await import('@/stores/ui')
    const first = pick('a.png')
    const second = pick('b.png')
    await vi.waitFor(() => expect(ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total'))
    expect(first).toHaveBeenCalledOnce()
    expect(second).toHaveBeenCalledOnce()
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(stress ? ['a.png'] : ['seed.png', 'a.png'])
  })

  it.each(['cold', 'live'] as const)('disables input without naming an owner on a read-only %s session', async phase => {
    const env = await setup()
    const tab = await liveTab(env, 'h5', { phase, readOnly: true })
    const ta = mountComposer(env, tab).get('textarea')
    expect(ta.attributes('disabled')).toBeDefined()
    expect(ta.attributes('placeholder')).toBe('Read-only')
  })
})
