import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { SessionMeta } from '@/protocol/types'
import { flush, info, meta, snapshot } from '../../../../tests/helpers'
import { type Env, setup, firstRoute, secondRoute, catalog, routed, acceptSubmit, liveTab, wrappers, mountComposer, type } from '../../../../tests/composer-helpers'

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

  it('does not carry completion dismissal to another tab with the same draft', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const env = await setup()
    const a = await liveTab(env, 'a', routed)
    const w = mountComposer(env, a)
    await env.reply(Methods.SessionModels, catalog)
    await type(w, '@src')
    await w.get('textarea').trigger('keydown', { key: 'Escape' })

    const b = await liveTab(env, 'b', { ...routed, logicalId: 'B' })
    b.draft = '@src'
    await w.setProps({ tab: b })
    await env.reply(Methods.SessionModels, catalog)
    vi.advanceTimersByTime(130)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    await flush()
    expect(env.pending(Methods.SessionSubmit)).toBeUndefined()
    expect(env.pending(Methods.FSFiles)?.params).toMatchObject({ session: 'b', query: 'src' })
    expect(b.draft).toBe('@src')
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
