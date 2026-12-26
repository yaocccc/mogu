import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { SessionMeta } from '@/protocol/types'
import {
  type Env, MAX_IMAGE_BYTES, acceptSubmit, catalog, cleanupComposer, firstRoute, flush, liveTab,
  mountComposer, routed, setup, snapshot, startTestDaemon, type, ui, wrappers,
} from '../../../../tests/composer-helpers'

afterEach(cleanupComposer)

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
    expect(env.pending(Methods.SessionNew)?.params).toMatchObject({ routeId: firstRoute.routeId, creationId: expect.any(String) })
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

  it('queues Enter even when only steer is advertised, and steers on explicit tap', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h2', { ...routed, intents: ['steer'], busy: true, status: 'working' })
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, 'turn left')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(await acceptSubmit(env)).toMatchObject({ text: 'turn left', intent: 'next' })
    await type(w, 'later')
    await w.get('[data-testid="steer"]').trigger('click')
    await flush()
    expect(await acceptSubmit(env)).toMatchObject({ text: 'later', intent: 'steer' })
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
        { operationId: 'op-q', logicalId: 'L', state: 'queued', seq: 3 },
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
  const submitted = (env: Env) => env.pending(Methods.SessionSubmit)?.params as { operationId: string; intent: string; text: string } | undefined

  it('taps Send with the same intents as Enter: next only never steers', async () => {
    const { env, w } = await routedBusy({ intents: ['next'] })
    await type(w, 'tap')
    expect(w.get('[data-testid="send"]').attributes('title')).toMatch(/next turn/)
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'tap', intent: 'next' })
  })

  it('steers only with Alt+Enter and queues Send without duplicate submissions', async () => {
    const { env, tab, w } = await routedBusy({ intents: ['steer', 'next'] })
    await type(w, 'later')
    expect(w.get('[data-testid="steer"]').attributes('title')).toMatch(/Alt\+Enter/)
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'later', intent: 'steer' })
    // While it is on its way neither Alt+Enter nor Send submits again.
    expect(env.store.getTab(tab.id)!.sending).toBe(true)
    await type(w, 'dup')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(env.sock().methods().filter(m => m === Methods.SessionSubmit)).toHaveLength(1)
    await acceptSubmit(env)
    await type(w, 'now')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'now', intent: 'next' })
  })

  it.each([
    ['no intents', [] as string[]],
    ['next only', ['next']],
  ])('sends nothing the daemon does not advertise: %s', async (_case, intents) => {
    const { env, w } = await routedBusy({ intents })
    await type(w, 'hold')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    await flush()
    expect(env.sock().methods()).not.toContain(Methods.SessionSubmit)
    expect(w.get('textarea').element.value).toBe('hold')
  })

  it('queues slash prompts even without a busy intent', async () => {
    const { env, w } = await routedBusy({ file: '/pi' })
    await type(w, '/review-this later')
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: '/review-this later', intent: 'next' })
  })

  it('a staged route change stays the next turn for a tap', async () => {
    const { env, tab, w } = await routedBusy({ intents: ['steer', 'next'] })
    tab.staged = { routeId: 'other' }
    await type(w, 'switch')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    expect(submitted(env)).toBeUndefined()
    expect(w.get('textarea').element.value).toBe('switch')
    expect(w.find('[data-testid="steer"]').exists()).toBe(false)
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)?.intent).toBe('next')
  })

  it('a staged thinking change forces next instead of steering the active turn', async () => {
    const { env, tab, w } = await routedBusy({ intents: ['steer', 'next'], activeThinking: 'low' })
    tab.staged = { routeId: 'r', thinking: 'high' }
    await type(w, 'deeper')
    await w.get('textarea').trigger('keydown', { key: 'Enter', altKey: true })
    expect(submitted(env)).toBeUndefined()
    expect(w.get('textarea').element.value).toBe('deeper')
    expect(w.find('[data-testid="steer"]').exists()).toBe(false)
    expect(w.get('[data-testid="send"]').attributes('title')).toMatch(/next turn/)
    await w.get('[data-testid="send"]').trigger('click')
    await flush()
    expect(submitted(env)).toMatchObject({ text: 'deeper', intent: 'next', thinking: 'high' })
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
    await env.fail(Methods.SessionSubmit, 'bad_request')
    await expect(sent).resolves.toBe(false)
    expect(env.state.attachmentsOf(tab.id)).toHaveLength(1)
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

  it('counts returned queue images when a pending image finishes', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4', routed)
    const { returned } = await import('@/stores/queuedInput')
    const { ui } = await import('@/stores/ui')
    const image = { mimeType: 'image/png', data: 'AAAA' }
    env.state.updateImages(tab, [{ ...image, id: 'a', name: 'a.png', size: 8 * 1024 * 1024 - 3 }])
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    const pick = delayedPick(w)
    await flush()
    expect(pick.read).toHaveBeenCalledOnce()
    returned[tab.id] = [image]
    await flush()
    pick.finish()
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['a.png', 'image'])
    expect(ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total')
  })

  it('keeps over-limit returned images but blocks submission until space is freed', async () => {
    const env = await setup()
    const tab = await liveTab(env, 'h4')
    const { returned } = await import('@/stores/queuedInput')
    const { ui } = await import('@/stores/ui')
    const image = { mimeType: 'image/png', data: 'AAAA' }
    env.state.updateImages(tab, [{ ...image, id: 'a', name: 'a.png', size: 8 * 1024 * 1024 }])
    returned[tab.id] = [image]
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
    // Start 10 bytes below MAX_IMAGE_BYTES so two concurrent 8-byte real PNG reads
    // exercise the exact 8 MiB boundary without allocating 10 MiB in happy-dom.
    env.state.updateImages(tab, [{ id: 'existing', name: 'existing.png', size: MAX_IMAGE_BYTES - 10, mimeType: 'image/png', data: 'AAAA' }])
    const w = mountComposer(env, tab)
    await env.reply(Methods.SessionModels, catalog)
    await flush()
    const bytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
    const input = w.get('[data-testid="file-input"]').element as HTMLInputElement
    const pick = (name: string) => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File([bytes], name, { type: 'image/png' })] })
      input.dispatchEvent(new Event('change'))
    }
    pick('a.png')
    pick('b.png')
    await vi.waitFor(() => expect(ui.toasts.at(-1)?.text).toBe('Images are limited to 8 MiB in total'))
    await flush()
    expect(env.state.attachmentsOf(tab.id).map(a => a.name)).toEqual(['existing.png', 'a.png'])
  })

  it.each(['cold', 'live'] as const)('disables input without naming an owner on a read-only %s session', async phase => {
    const env = await setup()
    const tab = await liveTab(env, 'h5', { phase, readOnly: true })
    const ta = mountComposer(env, tab).get('textarea')
    expect(ta.attributes('disabled')).toBeDefined()
    expect(ta.attributes('placeholder')).toBe('Read-only')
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
