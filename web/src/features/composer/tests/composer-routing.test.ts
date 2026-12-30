import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import { flush, snapshot } from '../../../../tests/helpers'
import { setup, firstRoute, secondRoute, catalog, routed, acceptSubmit, liveTab, wrappers, click, slider, slide, mountComposer, type } from '../../../../tests/composer-helpers'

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
  it('shows only the selected backend icon for multiple backends, falling back to a sanitized name', async () => {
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

    env.daemonStore.daemon.info!.backends = {
      cx: { short: '\x1b[31mC1\x1b[m', logo: 'hex-knot' },
      pi: { short: 'P2', logo: 'block-monogram' },
    }
    await flush()
    expect(label.text()).toBe('')
    expect(label.get('[data-testid="brand-icon"]').attributes('data-logo')).toBe('hex-knot')
    expect(button.attributes('title')).toContain('Team Codex · m')
    expect(button.attributes('aria-label')).toContain('Team Codex · m')

    env.daemonStore.daemon.info!.backends.cx = { short: 'C2', logo: 'unknown-logo' }
    await flush()
    expect(label.text()).toBe('Team Codex')
    expect(label.find('svg').exists()).toBe(false)

    tab.staged = { routeId: 'p' }
    await flush()
    expect(label.text()).toBe('')
    expect(label.get('[data-testid="brand-icon"]').attributes('data-logo')).toBe('block-monogram')
    expect(button.attributes('title')).toContain('Pi · m')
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

  it('polls a visible dirty worktree without overlapping requests or needing a file-count change', async () => {
    const env = await setup()
    const git = { branch: 'main', modified: 1 }
    const tab = await liveTab(env, 'dirty', { cwd: '/p', git })
    vi.useFakeTimers()
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    const requests = () => env.sock().methods().filter(m => m === Methods.FSGit).length
    await env.reply(Methods.FSGit, { git: { ...git, linesKnown: true, addedLines: 1 } })
    await vi.advanceTimersByTimeAsync(5000)
    expect(requests()).toBe(2)
    window.dispatchEvent(new Event('focus'))
    await vi.advanceTimersByTimeAsync(5000)
    expect(requests()).toBe(2)
    await env.reply(Methods.FSGit, { git: { ...git, linesKnown: true, addedLines: 8 } })
    expect(header.get('[data-testid="header-git-changes"]').text()).toBe('+8')

    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    try {
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(10000)
      expect(requests()).toBe(2)
    } finally {
      hidden.mockRestore()
    }
    document.dispatchEvent(new Event('visibilitychange'))
    expect(requests()).toBe(3)
    await env.reply(Methods.FSGit, { git: { ...git, linesKnown: true, deletedLines: 2 } })
    expect(header.get('[data-testid="header-git-changes"]').text()).toBe('−2')
    wrappers.pop()!.unmount()
    await vi.advanceTimersByTimeAsync(5000)
    expect(requests()).toBe(3)
  })

  it('finds edits during a run that started clean and rechecks after the end-of-run cache expires', async () => {
    const env = await setup()
    const clean = { cwd: '/p', git: { branch: 'main' } }
    const tab = await liveTab(env, 'run', { ...clean, busy: true })
    vi.useFakeTimers()
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    expect(env.pending(Methods.FSGit)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(5000)
    expect(env.pending(Methods.FSGit)?.params).toEqual({ cwd: '/p', withLines: true })
    const git = { branch: 'main', modified: 1, changedFiles: 1, addedLines: 3, linesKnown: true }
    await env.reply(Methods.FSGit, { git })
    expect(header.get('[data-testid="header-git-changes"]').text()).toBe('+3')
    expect(header.get('[data-testid="header-branch"]').attributes('title')).toMatch(/1 .*\(\+3\)$/)

    // The lightweight Git patch can arrive separately from the busy → idle patch.
    env.sock().event('session.patch', { session: 'run', revision: 2, meta: snapshot('run', 2, [], clean).meta })
    await flush()
    await env.reply(Methods.FSGit, { git })
    env.sock().event('session.patch', { session: 'run', revision: 3, meta: snapshot('run', 3, [], { cwd: '/p', git: { branch: 'main', modified: 1 } }).meta })
    await flush()
    await env.reply(Methods.FSGit, { git }) // cached
    await vi.advanceTimersByTimeAsync(2000)
    expect(env.pending(Methods.FSGit)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(500)
    expect(env.pending(Methods.FSGit)?.params).toEqual({ cwd: '/p', withLines: true })
    await env.reply(Methods.FSGit, { git: { ...git, addedLines: 11 } })
    expect(header.get('[data-testid="header-git-changes"]').text()).toBe('+11')
  })

  it('rechecks a clean snapshot once after a short run, then stops polling when idle and clean', async () => {
    const env = await setup()
    const clean = { cwd: '/p', git: { branch: 'main' } }
    const tab = await liveTab(env, 'short', { ...clean, busy: true })
    vi.useFakeTimers()
    const header = mount(env.HeaderStatus, { props: { tab } })
    wrappers.push(header)
    env.sock().event('session.patch', { session: 'short', revision: 2, meta: snapshot('short', 2, [], clean).meta })
    await flush()
    await env.reply(Methods.FSGit, { git: { branch: 'main', linesKnown: true } })
    await vi.advanceTimersByTimeAsync(2500)
    expect(env.pending(Methods.FSGit)?.params).toEqual({ cwd: '/p', withLines: true })
    await env.reply(Methods.FSGit, { git: { branch: 'main', linesKnown: true } })
    await vi.advanceTimersByTimeAsync(10000)
    expect(env.pending(Methods.FSGit)).toBeUndefined()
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
