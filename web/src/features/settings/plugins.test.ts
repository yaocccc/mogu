import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Codes, Events, Methods } from '@/protocol/types'
import type { BackendToolSettings, Frame, PluginList } from '@/protocol/types'
import { flush, info, scriptedSockets } from '../../../tests/helpers'

async function setup(infoFields: Record<string, unknown> = {}) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const plugins = await import('./plugins')
  const i18n = await import('@/lib/i18n')
  i18n.language.value = 'en'
  daemonStore.installDaemonStore()
  plugins.installPluginSettings()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  const answered = new Set<Frame>()
  const all = (method: string) => sock().sent.filter((f) => f.method === method && !answered.has(f))
  async function reply(method: string, result: unknown, which = 0) {
    const f = all(method)[which]
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    answered.add(f)
    sock().reply(f.id!, result)
    await flush(10)
  }
  async function fail(method: string, code: string) {
    const f = all(method)[0]
    answered.add(f)
    sock().fail(f.id!, code)
    await flush(10)
  }
  async function open(over: Record<string, unknown> = infoFields) {
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info(over))
    await flush(10)
  }
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000' })
  await open()
  await ready
  const count = (method: string) => sock().sent.filter((f) => f.method === method).length
  const { mount } = await import('@vue/test-utils')
  const Section = (await import('./PluginsSection.vue')).default
  const show = async () => {
    const w = mount(Section)
    await flush(10)
    return w
  }
  const showSettings = async (section: string, attachTo?: HTMLElement) => {
    const { installFeatures } = await import('@/features')
    installFeatures()
    const w = mount((await import('./SettingsModal.vue')).default, { attachTo })
    await w.get(`[data-testid="settings-tab-${section}"]`).trigger('click')
    await flush(10)
    return w
  }
  return { connection, plugins, sock, reply, fail, pending: all, open, count, show,
    showUsage: () => showSettings('usage'), showTools: (attachTo?: HTMLElement) => showSettings('backend-tools', attachTo),
    showDelegates: () => showSettings('delegates') }
}

function list(over: Partial<PluginList> = {}): PluginList {
  return {
    plugins: [
      { id: 'devFlow', name: 'Dev Flow', description: 'flow', enabled: false, active: false, available: true },
      { id: 'quota', name: 'Quota', description: 'quota', enabled: true, active: true, available: true },
    ],
    ...over,
  }
}

beforeEach(() => vi.useRealTimers())

describe('subagent settings', () => {
  const profile = { name: 'review', description: 'Check changes', backend: 'one', model: 'small', thinking: 'high' }
  const routes = [
    { routeId: 'hidden', backendId: 'offline', model: 'hidden', available: false },
    { routeId: 'local', backendId: 'one', backendName: 'Local', model: 'small', provider: 'cloud', thinking: ['high'], available: true },
    { routeId: 'remote', backendId: 'two', backendName: 'Remote', model: 'large', provider: '', available: true },
  ]

  it('validates a new profile and only offers available models and their thinking levels', async () => {
    const { showDelegates, reply, pending, count } = await setup()
    const { setCwd } = await import('@/stores/workspace')
    setCwd('/project')
    expect(count(Methods.DelegatesList)).toBe(0)
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [] })
    expect(w.text()).toContain('No profiles')
    expect(count(Methods.ModelsPreview)).toBe(0)
    await w.get('[role="tabpanel"] button').trigger('click')
    expect(pending(Methods.ModelsPreview)[0].params).toEqual({ cwd: '/project' })
    await reply(Methods.ModelsPreview, { routes })
    const form = w.get('form')
    expect(form.text()).not.toContain('offline')
    await form.get('[name="description"]').setValue('Check changes')
    for (const invalid of ['_bad', 'two words', 'a'.repeat(129)]) {
      const name = form.get('input[name="name"]')
      await name.setValue(invalid)
      expect(name.attributes('aria-invalid')).toBe('true')
      expect(form.get('#' + name.attributes('aria-describedby')).text()).toContain('1–128')
      await form.trigger('submit')
    }
    await form.get('[name="name"]').setValue('v1.check-2')
    await form.get('[name="description"]').setValue('  ')
    await form.trigger('submit')
    expect(count(Methods.DelegatesUpdate)).toBe(0)
    await form.get('[name="description"]').setValue('Check changes')
    await form.get('[name="thinking"]').setValue('high')
    await form.get('[name="backend"]').setValue('two')
    await form.trigger('submit')
    const after = { name: 'v1.check-2', description: profile.description, backend: 'two', model: 'large' }
    expect(pending(Methods.DelegatesUpdate).map(f => f.params)).toEqual([{ after, cwd: '/project' }])
    await reply(Methods.DelegatesUpdate, { profiles: [after] })
    expect(w.text()).toContain(after.name)
    expect(w.find('form').exists()).toBe(false)
    w.unmount()
  })

  it('switches profiles, protects unsaved changes on switch and Add, and cancels back to the list', async () => {
    const { showDelegates, reply, count } = await setup()
    const w = await showDelegates()
    const other = { ...profile, name: 'w'.repeat(128), description: 'Write docs' }
    await reply(Methods.DelegatesList, { profiles: [profile, other] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    const panel = w.get('[role="tabpanel"]')
    const button = (label: string) => panel.findAll('button').find(b => b.text() === label)!
    expect(panel.get('button[aria-current="true"]').text()).toBe(profile.name)
    await button(other.name).trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    expect(panel.get<HTMLInputElement>('input[name="name"]').element.value).toBe(other.name)
    const description = panel.get<HTMLTextAreaElement>('textarea[name="description"]')
    expect(description.element.value).toBe(other.description)
    expect(panel.get('#' + description.attributes('aria-describedby')).text()).toContain('parent')
    await description.setValue('First line\nSecond line')
    for (const target of [profile.name, 'Add profile']) {
      await button(target).trigger('click')
      expect(w.get('[data-testid="confirm-yes"]').text()).toBe('Discard')
      await w.get('[data-testid="confirm-cancel"]').trigger('click')
      expect(description.element.value).toBe('First line\nSecond line')
      expect(panel.get('button[aria-current="true"]').text()).toBe(other.name)
      expect(count(Methods.ModelsPreview)).toBe(2)
    }
    await button('Add profile').trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    expect(panel.get<HTMLInputElement>('input[name="name"]').element.value).toBe('')
    expect(panel.text()).not.toContain('Delete profile')
    await button('Cancel').trigger('click')
    expect(panel.find('form').exists()).toBe(false)
    await panel.get('[aria-label="Edit review"]').trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(panel.find('form').exists()).toBe(false)
    expect(w.emitted('close')).toBeUndefined()
    expect(count(Methods.DelegatesUpdate)).toBe(0)
    w.unmount()
  })

  it('guards a model-only edit when leaving the Subagents tab, including Tab navigation', async () => {
    const { showDelegates, reply, count } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await w.get('[name="backend"]').setValue('two')
    await w.get('[data-testid="settings-tab-delegates"]').trigger('keydown', { key: 'ArrowLeft' })
    expect(w.find('[data-testid="confirm-yes"]').exists()).toBe(false)
    expect(w.get('[role="tabpanel"]').attributes('data-section')).toBe('delegates')
    await w.get('[data-testid="settings-tab-delegates"]').trigger('keydown', { key: 'Tab' })
    await w.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(w.get<HTMLSelectElement>('[name="backend"]').element.value).toBe('two')
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    expect(w.get('[role="tabpanel"]').attributes('data-section')).toBe('appearance')
    expect(count(Methods.DelegatesUpdate)).toBe(0)
    w.unmount()
  })

  it('returns to the list via parent back button, current group tab, and Cancel with draft and save protection', async () => {
    const { showDelegates, reply, fail, count } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    const panel = w.get('[role="tabpanel"]')

    // Clean profile: clicking the header parent back button exits to the list.
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await panel.get('[data-testid="delegates-back"]').trigger('click')
    expect(panel.find('form').exists()).toBe(false)

    // Clean profile: clicking the active Subagents group tab exits to the list.
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await w.get('[data-testid="settings-tab-delegates"]').trigger('click')
    expect(panel.find('form').exists()).toBe(false)

    // Dirty profile: parent back button, current group tab, and Cancel all ask before discarding.
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await w.get('[name="name"]').setValue('edited')
    for (const leave of [
      () => panel.get('[data-testid="delegates-back"]').trigger('click'),
      () => w.get('[data-testid="settings-tab-delegates"]').trigger('click'),
      () => panel.findAll('button').find(b => b.text() === 'Cancel')!.trigger('click'),
    ]) {
      await leave()
      expect(w.get('[data-testid="confirm-yes"]').text()).toBe('Discard')
      await w.get('[data-testid="confirm-cancel"]').trigger('click')
      expect(panel.find('form').exists()).toBe(true)
      expect(w.get<HTMLInputElement>('[name="name"]').element.value).toBe('edited')
    }

    // While saving, clicking the current group tab or parent back button stays locked.
    await w.get('form').trigger('submit')
    await w.get('[data-testid="settings-tab-delegates"]').trigger('click')
    expect(panel.find('form').exists()).toBe(true)
    expect(panel.get<HTMLButtonElement>('[data-testid="delegates-back"]').element.disabled).toBe(true)
    await fail(Methods.DelegatesUpdate, Codes.Unavailable)
    await reply(Methods.DelegatesList, { profiles: [profile] })

    // Confirming Discard from the active group tab returns to the list.
    await w.get('[data-testid="settings-tab-delegates"]').trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    expect(panel.find('form').exists()).toBe(false)
    expect(count(Methods.DelegatesUpdate)).toBe(1)
    w.unmount()
  })

  it('confirms editor deletion against the original snapshot and locks actions during the write', async () => {
    const { showDelegates, reply, pending, sock } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    const { language } = await import('@/lib/i18n')
    language.value = 'zh'
    await w.get('[name="name"]').setValue('rename')
    const remove = w.get('form').findAll('button').find(b => b.text() === '删除配置')!
    await remove.trigger('click')
    expect(w.get('[data-testid="confirm-message"]').text()).toContain('review')
    await w.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(pending(Methods.DelegatesUpdate)).toHaveLength(0)
    expect(w.get<HTMLInputElement>('[name="name"]').element.value).toBe('rename')
    sock().event(Events.DelegatesChanged, {})
    await reply(Methods.DelegatesList, { profiles: [{ ...profile, description: 'Remote change' }] })
    await remove.trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    expect(pending(Methods.DelegatesUpdate).map(f => f.params)).toEqual([{ before: profile }])
    expect(w.get<HTMLFieldSetElement>('fieldset').element.disabled).toBe(true)
    for (const b of w.findAll('[role="tabpanel"] button')) expect(b.attributes('disabled')).toBeDefined()
    await reply(Methods.DelegatesUpdate, { profiles: [] })
    expect(w.find('form').exists()).toBe(false)
    expect(w.text()).toContain('暂无子会话配置')
    w.unmount()
  })

  it('keeps a pending deletion visible when switching groups from an unchanged profile', async () => {
    const { showDelegates, reply, fail } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await w.get('form').findAll('button').find(b => b.text() === 'Delete profile')!.trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    await w.get('[data-testid="settings-tab-delegates"]').trigger('keydown', { key: 'Tab' })
    expect(w.get('[role="tabpanel"]').attributes('data-section')).toBe('delegates')
    await fail(Methods.DelegatesUpdate, Codes.Unavailable)
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toContain('Subagent change not confirmed')
    w.unmount()
  })

  it.each(['close button', 'backdrop', 'Escape'])('guards %s during a write and after a failed save', async target => {
    const { showDelegates, reply, fail, count } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    const close = () => {
      if (target === 'backdrop') return w.trigger('mousedown')
      if (target === 'close button') return w.get('[data-close]').trigger('click')
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      return flush()
    }
    await w.get('[name="name"]').setValue('audit')
    await w.get('form').trigger('submit')
    await close()
    expect(w.emitted('close')).toBeUndefined()
    expect(w.find('[data-testid="confirm-yes"]').exists()).toBe(false)
    await fail(Methods.DelegatesUpdate, Codes.Unavailable)
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toContain('Subagent change not confirmed')
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await close()
    await w.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(w.emitted('close')).toBeUndefined()
    expect(w.get<HTMLInputElement>('[name="name"]').element.value).toBe('audit')
    await close()
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    if (target === 'Escape') {
      expect(w.emitted('close')).toBeUndefined()
      expect(w.find('form').exists()).toBe(false)
    } else {
      expect(w.emitted('close')).toHaveLength(1)
    }
    expect(count(Methods.DelegatesUpdate)).toBe(1)
    w.unmount()
  })

  it('preserves the original description until the sanitized text is edited', async () => {
    const { showDelegates, reply, pending } = await setup()
    const w = await showDelegates()
    const before = { ...profile, description: '  Review\r\nchanges  ' }
    await reply(Methods.DelegatesList, { profiles: [before] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('Review\nchanges')
    await w.get('[name="name"]').setValue('audit')
    await w.get('form').trigger('submit')
    const renamed = { ...before, name: 'audit' }
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({ before, after: renamed })
    await reply(Methods.DelegatesUpdate, { profiles: [renamed] })
    await w.get('[aria-label="Edit audit"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes })
    await w.get('textarea').setValue('  Verify\nchanges  ')
    await w.get('form').trigger('submit')
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({
      before: renamed, after: { ...renamed, description: 'Verify\nchanges' },
    })
    w.unmount()
  })

  const joined = [
    { ...routes[1], routeId: 'first', provider: 'a', model: 'b/c', thinking: ['low'] },
    { ...routes[1], routeId: 'second', provider: 'a/b', model: 'c', thinking: ['high'] },
  ]

  it.each(joined)('keeps the exact $model route when qualified labels collide', async selected => {
    const { showDelegates, reply, pending } = await setup()
    const w = await showDelegates()
    const before = { ...profile, model: selected.model, thinking: selected.thinking[0] }
    await reply(Methods.DelegatesList, { profiles: [before] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    const literal = { ...routes[1], routeId: 'literal', provider: '', model: 'a · b/c' }
    await reply(Methods.ModelsPreview, { routes: [...joined, literal] })
    const model = w.get<HTMLSelectElement>('[name="model"]')
    const thinking = w.get<HTMLSelectElement>('[name="thinking"]')
    expect(thinking.findAll('option:not(:disabled)').map(o => o.text())).toEqual(['Default', before.thinking])
    expect(model.element.value).toBe(selected.routeId)
    expect(model.findAll('option').map(o => o.text())).toEqual(['1. b/c (a)', '2. c (a/b)', '3. a · b/c'])
    await w.get('[name="name"]').setValue('audit')
    await w.get('form').trigger('submit')
    const after = { ...before, name: 'audit' }
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({ before, after })
    await reply(Methods.DelegatesUpdate, { profiles: [after] })
    await w.get('[aria-label="Edit audit"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes: joined })
    const other = joined.find(r => r.routeId !== selected.routeId)!
    await w.get('[name="model"]').setValue(other.routeId)
    await w.get('[name="thinking"]').setValue(other.thinking[0])
    await w.get('form').trigger('submit')
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({
      before: after, after: { ...after, model: other.model, thinking: other.thinking[0] },
    })
    w.unmount()
  })

  it('refuses a model with no unique spelling, including conflicts with unavailable routes', async () => {
    const { showDelegates, reply, count } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [] })
    await w.get('[role="tabpanel"] button').trigger('click')
    await reply(Methods.ModelsPreview, { routes: [...joined,
      { ...joined[0], provider: 'x', routeId: 'offline', available: false },
    ] })
    await w.get('[name="name"]').setValue('audit')
    await w.get('[name="description"]').setValue('Review')
    expect(w.get<HTMLButtonElement>('[type="submit"]').element.disabled).toBe(true)
    expect(w.get('form [role="alert"]').text()).toContain('ambiguous')
    await w.get('form').trigger('submit')
    expect(count(Methods.DelegatesUpdate)).toBe(0)
    w.unmount()
  })

  it('retains the original bare model snapshot across invalidation and failed rename', async () => {
    const { showDelegates, reply, fail, pending, sock, count } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes: [...routes].reverse() })
    const form = w.get('form')
    await form.get('[name="name"]').setValue('audit')
    sock().event(Events.DelegatesChanged, {})
    const newer = { profiles: [{ ...profile, description: 'Changed remotely' }] }
    await reply(Methods.DelegatesList, newer)
    await form.trigger('submit')
    const change = { before: profile, after: { ...profile, name: 'audit' } }
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject(change)
    await fail(Methods.DelegatesUpdate, Codes.Unavailable)
    await reply(Methods.DelegatesList, newer)
    expect(count(Methods.DelegatesUpdate)).toBe(1)
    expect(w.get<HTMLInputElement>('[name="name"]').element.value).toBe('audit')
    await form.trigger('submit')
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject(change)
    w.unmount()
  })

  it('keeps the form through preview failure and requires an explicit choice for an ambiguous bare ID', async () => {
    const { showDelegates, reply, fail, pending } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await fail(Methods.ModelsPreview, Codes.Unavailable)
    const form = w.get('form')
    expect(form.get('[role="alert"]').text()).toContain('Could not load models')
    await form.get('fieldset button').trigger('click')
    await reply(Methods.ModelsPreview, { routes: [] })
    expect(form.get('[role="alert"]').text()).toContain('mogud doctor')
    await form.get('fieldset button').trigger('click')
    const other = { ...routes[1], routeId: 'other', provider: 'other', thinking: [] }
    await reply(Methods.ModelsPreview, { routes: [...routes, other] })
    expect(form.get<HTMLButtonElement>('[type="submit"]').element.disabled).toBe(true)
    await form.get('[name="model"]').setValue(other.routeId)
    await form.trigger('submit')
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({
      before: profile, after: { name: profile.name, description: profile.description, backend: 'one', model: 'other/small' },
    })
    expect(pending(Methods.DelegatesUpdate)[0].params).not.toHaveProperty('after.thinking')
    w.unmount()
  })

  it('requires an explicit selection if a qualified ID also names a different model', async () => {
    const { showDelegates, reply, pending } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [{ ...profile, model: 'cloud/small' }] })
    await w.get('[aria-label="Edit review"]').trigger('click')
    await reply(Methods.ModelsPreview, { routes: [...routes, { ...routes[1], routeId: 'other', provider: 'other', model: 'cloud/small' }] })
    expect(w.get<HTMLButtonElement>('[type="submit"]').element.disabled).toBe(true)
    await w.get('[name="model"]').setValue(routes[1].routeId)
    await w.get('form').trigger('submit')
    expect(pending(Methods.DelegatesUpdate)[0].params).toMatchObject({
      before: { ...profile, model: 'cloud/small' }, after: { backend: 'one', model: 'small' },
    })
    w.unmount()
  })

  it('confirms deletion without loading models and drops pending edits on disconnect', async () => {
    const { showDelegates, reply, pending, count, connection } = await setup()
    const w = await showDelegates()
    await reply(Methods.DelegatesList, { profiles: [profile] })
    const remove = w.get('[aria-label="Delete review"]')
    await remove.trigger('click')
    await w.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(count(Methods.DelegatesUpdate)).toBe(0)
    await remove.trigger('click')
    await w.get('[data-testid="confirm-yes"]').trigger('click')
    expect(pending(Methods.DelegatesUpdate).map(f => f.params)).toEqual([{ before: profile }])
    expect(count(Methods.ModelsPreview)).toBe(0)
    await reply(Methods.DelegatesUpdate, { profiles: [] })
    await w.get('[role="tabpanel"] button').trigger('click')
    expect(count(Methods.ModelsPreview)).toBe(1)
    connection.disconnect()
    await flush()
    expect(w.find('form').exists()).toBe(false)
    expect(w.text()).toContain('Not connected')
    w.unmount()
  })
})

describe('backend tools settings', () => {
  const fixed = { instanceId: 'one', label: 'Local', tools: ['Read'], customNames: false, disabledTools: [] }
  const custom = { instanceId: 'two', label: 'Remote', tools: [], customNames: true, disabledTools: ['extra:run'] }

  function pendingTools({ tools, customNames, disabledTools, ...row }: BackendToolSettings) {
    return { ...row, tools: [], customNames: false, disabledTools: [], pending: { tools, customNames, disabledTools } }
  }

  it('keeps instances without tool filtering selectable without offering changes', async () => {
    const { showTools, reply, count } = await setup()
    const w = await showTools()
    const unsupported = { ...fixed, instanceId: 'three', tools: [] }
    await reply(Methods.BackendTools, { instances: [fixed, unsupported, { ...custom, disabledTools: [] }] })
    const panel = w.get('[data-section="backend-tools"]')
    const select = panel.get<HTMLSelectElement>('select')
    await select.setValue('three')
    expect(select.element.value).toBe('three')
    expect(panel.text()).toContain('Mogu cannot disable tools for this instance.')
    expect(panel.text()).not.toContain('Changes are saved')
    expect(panel.find('form, input, button').exists()).toBe(false)
    await select.setValue('two')
    expect(panel.text()).toContain('Changes are saved')
    expect(panel.find('form input').exists()).toBe(true)
    expect(count(Methods.BackendSetToolDisabled)).toBe(0)
    w.unmount()
  })

  it('keeps an exact custom name after failure and checks saved state without repeating the write', async () => {
    const { showTools, reply, fail, sock, pending, count } = await setup()
    const w = await showTools()
    await reply(Methods.BackendTools, { instances: [custom] })
    const input = w.get<HTMLInputElement>('form input')
    for (const invalid of ['bad,*', ' plugin.tool', 'plugin.tool ']) {
      await input.setValue(invalid)
      expect(w.get<HTMLButtonElement>('form button').element.disabled).toBe(true)
    }
    await input.setValue('plugin.tool')
    await w.get('form').trigger('submit')
    expect(pending(Methods.BackendSetToolDisabled)[0].params).toEqual({
      instanceId: 'two', tool: 'plugin.tool', disabled: true,
    })
    sock().event(Events.BackendToolsChanged, {})
    await fail(Methods.BackendSetToolDisabled, Codes.Unavailable)
    await reply(Methods.BackendTools, { instances: [custom] })
    expect(count(Methods.BackendSetToolDisabled)).toBe(1)
    expect(input.element.value).toBe('plugin.tool')
    await w.get('form').trigger('submit')
    await reply(Methods.BackendSetToolDisabled, { instances: [{ ...custom, disabledTools: ['plugin.tool'] }] })
    expect(input.element.value).toBe('')
    expect(w.get('[data-tool="plugin.tool"]').text()).toContain('Disabled')
    w.unmount()
  })

  it('saves explicit exclusions, keeps the instance on invalidation and can undo custom exclusions', async () => {
    const { showTools, reply, sock, pending } = await setup()
    const w = await showTools()
    await reply(Methods.BackendTools, { instances: [fixed, custom] })
    const panel = w.get('[data-section="backend-tools"]')
    expect(panel.get('option').text()).toMatch(/Local.*one/)
    expect(panel.find('form').exists()).toBe(false)
    const toggle = panel.get<HTMLButtonElement>('[data-tool="Read"]')
    await toggle.trigger('click')
    expect(toggle.element.disabled).toBe(true)
    expect(pending(Methods.BackendSetToolDisabled).map(f => f.params)).toEqual([
      { instanceId: 'one', tool: 'Read', disabled: true },
    ])
    await reply(Methods.BackendSetToolDisabled, { instances: [{ ...fixed, disabledTools: ['Read'] }, custom] })
    expect(toggle.text()).toContain('Disabled')
    await panel.get('select').setValue('two')
    sock().event(Events.BackendToolsChanged, {})
    await reply(Methods.BackendTools, { instances: [custom, fixed] })
    await panel.get('[data-tool="extra:run"]').trigger('click')
    expect(pending(Methods.BackendSetToolDisabled).map(f => f.params)).toEqual([
      { instanceId: 'two', tool: 'extra:run', disabled: false },
    ])
    // An ordinary preference write must not trap the user in this section.
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    expect(w.find('[data-section="backend-tools"]').exists()).toBe(false)
    w.unmount()
  })

  it('hides hook controls when hook is absent or null and never prompts to restart mogud', async () => {
    const { showTools, reply } = await setup()
    const w = await showTools()
    await reply(Methods.BackendTools, {
      instances: [
        pendingTools({ ...fixed, disabledTools: ['Read'] }),
        { ...custom, hook: null },
      ],
    })
    const panel = w.get('[data-section="backend-tools"]')
    expect(panel.find('[data-testid="backend-tool-hook"]').exists()).toBe(false)
    expect(panel.get('[data-testid="backend-tool-hook-required"]').text()).not.toMatch(/restart/i)
    expect(panel.get('[data-tool="Read"]').text()).toContain('Pending · Undo')
    await panel.get('select').setValue('two')
    expect(panel.find('[data-testid="backend-tool-hook"]').exists()).toBe(false)
    w.unmount()
  })

  const hookPath = '/srv/daemon/.config/tool-hooks.json'
  const installed = {
    instanceId: 'managed', label: 'Managed', tools: ['run_command'], customNames: true,
    disabledTools: ['run_command'], hook: { path: hookPath, installed: true },
  }
  const managed = pendingTools({ ...installed, hook: { path: hookPath, installed: false } })

  async function showHook(instances: BackendToolSettings[] = [managed]) {
    const api = await setup({ hostname: 'build-box' })
    const w = await api.showTools(document.body)
    await api.reply(Methods.BackendTools, { instances })
    const panel = w.get('[data-section="backend-tools"]')
    const action = () => panel.get<HTMLButtonElement>('[data-testid="backend-tool-hook-action"]')
    const status = () => panel.get('[data-testid="backend-tool-hook-status"]').text()
    const dialog = () => w.find('[data-testid="confirm-message"]')
    const confirm = () => w.get('[data-testid="confirm-yes"]').trigger('click')
    const writes = () => api.pending(Methods.BackendSetToolHook).map(f => f.params)
    return { ...api, w, panel, action, status, dialog, confirm, writes }
  }

  it('confirms install and uninstall with safe defaults, bilingual disclosures and immediate refresh', async () => {
    const { w, panel, action, status, dialog, confirm, writes, pending, count, reply } = await showHook()
    const { language } = await import('@/lib/i18n')
    const tool = () => panel.get('[data-tool="run_command"]').text()
    expect(status()).toBe('Not installed')
    expect(panel.get('[data-testid="backend-tool-hook-path"]').text()).toBe(hookPath)
    expect(panel.get('[data-testid="backend-tool-hook-required"]').text()).not.toMatch(/restart/i)
    expect(tool()).toContain('Pending · Undo')

    await panel.get('form input').setValue('extra.tool')
    await panel.get('form').trigger('submit')
    expect(pending(Methods.BackendSetToolDisabled).map(f => f.params)).toEqual([
      { instanceId: 'managed', tool: 'extra.tool', disabled: true },
    ])
    expect(count(Methods.BackendSetToolHook)).toBe(0)
    await reply(Methods.BackendSetToolDisabled, {
      instances: [{ ...managed, pending: { ...managed.pending, disabledTools: ['run_command', 'extra.tool'] } }],
    })
    expect(panel.get('[data-tool="extra.tool"]').text()).toContain('Pending · Undo')

    await action().trigger('click')
    expect(count(Methods.BackendSetToolHook)).toBe(0)
    expect(document.activeElement).toBe(w.get('[data-testid="confirm-cancel"]').element)
    const host = 'build-box (127.0.0.1:8765)'
    for (const part of [host, hookPath, 'Managed (managed)', 'back up', 'built-in hook entry', 'shares this change', 'new session processes']) {
      expect(dialog().text()).toContain(part)
    }
    language.value = 'zh'
    await flush()
    for (const part of [host, hookPath, '备份', '内置 Hook 条目', '共享', '新启动的会话进程']) {
      expect(dialog().text()).toContain(part)
    }
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flush()
    expect(dialog().exists()).toBe(false)
    expect(w.emitted('close')).toBeUndefined()
    expect(document.activeElement).toBe(action().element)
    expect(count(Methods.BackendSetToolHook)).toBe(0)

    language.value = 'en'
    await flush()
    await action().trigger('click')
    await w.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(count(Methods.BackendSetToolHook)).toBe(0)

    await action().trigger('click')
    await confirm()
    expect(writes()).toEqual([{ instanceId: 'managed', action: 'install', confirmPath: hookPath }])
    expect(action().element.disabled).toBe(true)
    expect(panel.get<HTMLSelectElement>('select').element.disabled).toBe(true)
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    expect(w.get('[role="tabpanel"]').attributes('data-section')).toBe('backend-tools')
    await reply(Methods.BackendSetToolHook, { instances: [installed] })
    expect(status()).toBe('Installed')
    expect(action().text()).toBe('Uninstall hook')
    expect(panel.find('[data-testid="backend-tool-hook-required"]').exists()).toBe(false)
    expect(tool()).toContain('Disabled · Undo')

    await action().trigger('click')
    for (const part of [host, hookPath, 'back up', 'remove only its built-in hook entry']) {
      expect(dialog().text()).toContain(part)
    }
    await confirm()
    expect(writes()).toEqual([{ instanceId: 'managed', action: 'uninstall', confirmPath: hookPath }])
    await reply(Methods.BackendSetToolHook, { instances: [managed] })
    expect(status()).toBe('Not installed')
    expect(tool()).toContain('Pending · Undo')
    w.unmount()
  })

  it('blocks unsafe hook changes but allows uninstall without the runtime', async () => {
    const cases = [
      ['conflict', false, 'Conflict', /will not overwrite/i],
      ['unavailable', false, 'Unavailable', /cannot be modified safely/i],
      ['unknown', false, 'Unavailable', /cannot be modified safely/i],
      ['runtime_missing', false, 'Runtime missing', /cannot be installed/i],
      ['runtime_missing', true, 'Installed · Runtime missing', /still uninstall/i],
    ] as const
    const instances = cases.map(([problem, installed], i) => pendingTools({
      ...fixed, instanceId: `work-${i}`, hook: { path: `/srv/${i}.json`, installed, problem },
    }))
    const { w, panel, status, action, dialog, confirm, writes, count } = await showHook(instances)
    for (const [i, [, removable, expected, reason]] of cases.entries()) {
      await panel.get('select').setValue(`work-${i}`)
      expect(status()).toBe(expected)
      expect(panel.get('[data-testid="backend-tool-hook-problem"]').text()).toMatch(reason)
      expect(action().element.disabled).toBe(!removable)
      await action().trigger('click')
      expect(dialog().exists()).toBe(removable)
      if (!removable) continue
      expect(action().text()).toBe('Uninstall hook')
      await confirm()
      expect(writes()).toEqual([{ instanceId: `work-${i}`, action: 'uninstall', confirmPath: `/srv/${i}.json` }])
    }
    expect(count(Methods.BackendSetToolHook)).toBe(1)
    w.unmount()
  })

  it('reports unconfirmed hook writes and resyncs without retrying', async () => {
    const { w, action, confirm, fail, count, reply, status } = await showHook()
    const { ui } = await import('@/stores/ui')
    const unavailable = pendingTools({ ...installed, hook: { ...installed.hook, problem: 'unavailable' } })
    const attempts = [
      ['install', Codes.Conflict, installed, 'Installed'],
      ['uninstall', Codes.Unavailable, unavailable, 'Installed · Unavailable'],
    ] as const
    for (const [i, [kind, code, result, expected]] of attempts.entries()) {
      await action().trigger('click')
      await confirm()
      await fail(Methods.BackendSetToolHook, code)
      expect(ui.toasts.at(-1)?.text).toContain(`Tool hook ${kind} not confirmed`)
      expect(count(Methods.BackendSetToolHook)).toBe(i + 1)
      expect(count(Methods.BackendTools)).toBe(i + 2)
      await reply(Methods.BackendTools, { instances: [result] })
      expect(status()).toBe(expected)
    }
    w.unmount()
  })

  it('rejects stale hook confirmation on refresh, selection change and disconnect', async () => {
    const second = pendingTools({ ...custom, hook: { path: '/srv/b.json', installed: false } })
    const { w, action, dialog, confirm, reply, sock, count, connection } = await showHook([managed, second])
    const moved = { ...managed, hook: { path: '/srv/moved.json', installed: false } }
    async function review() {
      await action().trigger('click')
      expect(dialog().exists()).toBe(true)
    }
    await review()
    sock().event(Events.BackendToolsChanged, {})
    await reply(Methods.BackendTools, { instances: [moved, second] })
    expect(dialog().exists()).toBe(false)
    expect(count(Methods.BackendSetToolHook)).toBe(0)

    await review()
    sock().event(Events.BackendToolsChanged, {})
    await flush()
    await confirm()
    expect(count(Methods.BackendSetToolHook)).toBe(0)
    const { ui } = await import('@/stores/ui')
    expect(ui.toasts.at(-1)?.text).toContain('Settings are refreshing')
    await reply(Methods.BackendTools, { instances: [moved, second] })

    await review()
    await w.get('select').setValue('two')
    expect(dialog().exists()).toBe(false)
    await review()
    sock().event(Events.BackendToolsChanged, {})
    await reply(Methods.BackendTools, { instances: [managed] })
    expect(dialog().exists()).toBe(false)
    await review()
    connection.disconnect()
    await flush()
    expect(dialog().exists()).toBe(false)
    expect(count(Methods.BackendSetToolHook)).toBe(0)
    w.unmount()
  })

  it('sanitizes control escapes in displayed hook paths but echoes the exact confirmPath', async () => {
    const path = '/srv/a  b/\x1b[31mhooks.json'
    const { w, panel, action, dialog, confirm, writes } = await showHook([{ ...fixed, hook: { path, installed: false } }])
    expect(panel.get('[data-testid="backend-tool-hook-path"]').text()).toBe('/srv/a  b/hooks.json')
    await action().trigger('click')
    expect(dialog().text()).toContain('/srv/a  b/hooks.json')
    expect(dialog().text()).not.toContain('\x1b')
    await confirm()
    expect(writes()).toEqual([{ instanceId: 'one', action: 'install', confirmPath: path }])
    w.unmount()
  })
})

describe('built-in plan quota settings', () => {

  const off = { available: true, enabled: false, sources: [] }
  const source = { instanceId: 'pi', provider: 'codex', item: '5h', enabled: true, label: 'Codex' }
  const on = { available: true, enabled: true, sources: [source, { ...source, instanceId: 'other' }] }

  it('enables discovery and selects by the whole source identity, not a plugin id or label', async () => {
    const { showUsage, reply, sock, pending } = await setup({})
    expect(sock().methods()).not.toContain('usage.settings')
    const w = await showUsage()
    await reply('usage.settings', off)
    expect(w.text()).toMatch(/enable.*automatically/i)
    const toggle = w.get<HTMLInputElement>('[data-usage-toggle]')
    await toggle.trigger('change')
    expect(toggle.element.disabled).toBe(true)
    expect(toggle.element.checked).toBe(false)
    expect(pending('usage.setEnabled').map(f => f.params)).toEqual([{ enabled: true }])
    await reply('usage.setEnabled', { ...on, sources: [] })
    expect(toggle.element.checked).toBe(true)
    expect(w.text()).toMatch(/automatically/)
    sock().event('usage.settingsChanged', {})
    await reply('usage.settings', on)
    const sources = () => w.findAll<HTMLInputElement>('[data-usage-source]')
    expect(sources()).toHaveLength(2)
    await sources()[1].trigger('change')
    expect(pending('usage.setSource').map(f => f.params)).toEqual([
      { instanceId: 'other', provider: 'codex', item: '5h', enabled: false },
    ])
    // An invalidation may arrive before the write's own (older) snapshot.
    sock().event('usage.settingsChanged', {})
    await reply('usage.setSource', on)
    await reply('usage.settings', { ...on, sources: [source, { ...on.sources[1], enabled: false }] })
    expect(sources().map(b => b.element.checked)).toEqual([true, false])
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    sock().event('usage.settingsChanged', {})
    await flush()
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual([
      'usage.settings', 'usage.setEnabled', 'usage.settings', 'usage.setSource', 'usage.settings',
    ])
    w.unmount()
  })

  it('shows and toggles each native source once, without touching plugins', async () => {
    const { showUsage, reply, pending, sock } = await setup()
    const w = await showUsage()
    const sources = [
      { instanceId: 'pi', provider: 'codex', item: '5h', enabled: true },
      { instanceId: 'pi', provider: 'claude', item: '5h', enabled: true },
      { instanceId: 'pi', provider: 'fable', item: '5h', enabled: true },
      { instanceId: 'codex', provider: 'codex', item: '5h', enabled: false },
    ].map(s => ({ ...s, label: s.instanceId + ' ' + s.provider + '\x1b[31m\n' + s.item }))
    await reply(Methods.UsageSettings, { ...on, sources })
    const boxes = () => w.findAll<HTMLInputElement>('[data-usage-source]')
    expect(boxes()).toHaveLength(4)
    for (const [i, s] of sources.entries()) {
      const { instanceId, provider, item, enabled } = s
      const box = boxes()[i]
      const label = box.element.closest('label')!.textContent!
      expect(label).toContain([instanceId, provider, item].join(' '))
      expect(label).toContain([instanceId, provider, item].join(' / '))
      await box.trigger('change')
      expect(box.element.disabled).toBe(true)
      await box.trigger('change')
      expect(pending(Methods.UsageSetSource).map(f => f.params)).toEqual([{ instanceId, provider, item, enabled: !enabled }])
      s.enabled = !enabled
      await reply(Methods.UsageSetSource, { ...on, sources })
      expect(boxes().map(b => b.element.checked)).toEqual(sources.map(row => row.enabled))
    }
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual([
      Methods.UsageSettings, ...Array(4).fill(Methods.UsageSetSource),
    ])
    w.unmount()
  })

  it('keeps the saved quota preference read-only when unavailable', async () => {
    const { showUsage, reply, sock, show } = await setup({})
    const w = await showUsage()
    await reply('usage.settings', { ...on, available: false })
    expect(w.text()).toContain('--no-plan-usage')
    const toggle = w.get<HTMLInputElement>('[data-usage-toggle]')
    expect(toggle.element.checked).toBe(true)
    expect(toggle.element.disabled).toBe(true)
    expect(w.get<HTMLInputElement>('[data-usage-source]').element.disabled).toBe(true)
    await toggle.trigger('change')
    await w.get('[data-usage-source]').trigger('change')
    w.unmount()
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual(['usage.settings'])
    const plugins = await show()
    await reply(Methods.PluginsList, list({ plugins: [] }))
    expect(plugins.find('[data-plugin-fallback]').exists()).toBe(false)
    expect(plugins.find('[data-usage-toggle]').exists()).toBe(false)
    expect(sock().methods().filter(m => /^(usage|plugins)\./.test(m))).toEqual(['usage.settings', Methods.PluginsList])
    plugins.unmount()
  })

  it('identifies the foreground daemon by hostname and port without exposing URL details', async () => {
    const { showUsage, reply, connection } = await setup({ hostname: 'chat-box' })
    const w = await showUsage()
    await reply('usage.settings', off)
    const notice = () => w.get('[data-testid="settings-usage"] p').text()
    expect(notice()).toContain('chat-box')
    expect(notice()).toContain('127.0.0.1:8765')
    connection.connection.url = 'ws://127.0.0.1:8766/private?token=secret'
    await flush()
    expect(notice()).toContain('chat-box')
    expect(notice()).toContain('127.0.0.1:8766')
    expect(notice()).not.toMatch(/8765|private|token|secret/)
    w.unmount()
  })

  it('coalesces invalidations, drops stale snapshots, re-reads failed writes and reconnects without replay', async () => {
    const { showUsage, reply, fail, sock, connection, open, count } = await setup({})
    const w = await showUsage()
    for (let i = 0; i < 12; i++) sock().event('usage.settingsChanged', {})
    await flush()
    expect(count('usage.settings')).toBe(1)
    await reply('usage.settings', off)
    expect(w.find('[data-usage-toggle]').exists()).toBe(false)
    await reply('usage.settings', on)
    expect(count('usage.settings')).toBe(2)
    const toggle = () => w.get<HTMLInputElement>('[data-usage-toggle]')
    expect(toggle().element.checked).toBe(true)
    await toggle().trigger('change')
    await fail('usage.setEnabled', 'bad_request')
    await reply('usage.settings', on)
    expect(toggle().element.checked).toBe(true)
    await toggle().trigger('change')
    const old = sock()
    const write = old.sent.at(-1)!
    expect(write.params).toEqual({ enabled: false })
    old.drop()
    await flush()
    expect(w.find('[data-usage-toggle]').exists()).toBe(false)
    connection.retryNow()
    await open()
    await reply('usage.settings', on)
    old.reply(write.id!, off)
    await flush()
    expect(toggle().element.checked).toBe(true)
    expect(toggle().element.disabled).toBe(false)
    expect(sock().methods().filter(m => m.startsWith('usage.'))).toEqual(['usage.settings'])
    w.unmount()
  })
})

describe('plugin settings', () => {
  it('lists the declared backend and tool names for active plugin views', async () => {
    const { reply, show } = await setup()
    const w = await show()
    const data = list()
    data.plugins[1].toolViews = ['pi:review', 'codex:report']
    await reply(Methods.PluginsList, data)
    expect(w.findAll('[data-tool-views]')).toHaveLength(1)
    expect(w.get('[data-plugin="quota"] [data-tool-views]').text()).toContain('pi:review, codex:report')
    w.unmount()
  })

  it('queries only while shown, lists real plugin IDs separately from usage settings', async () => {
    const { count, reply, pending, show } = await setup()
    expect(count(Methods.PluginsList)).toBe(0)
    const w = await show()
    expect(count(Methods.PluginsList)).toBe(1)
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['devFlow', 'quota'])
    expect(w.findAll('[data-plugin-name]').map(r => r.text())).toEqual(['Dev Flow', 'Quota'])
    expect(w.text()).toContain('devFlow')
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('host')
    // Daemon-wide and local scopes are both spelled out.
    expect(w.find('[data-testid="plugins-scope"]').text()).toContain('only affect this browser')
    expect(w.find('[data-usage-source]').exists()).toBe(false)
    expect(count(Methods.UsagePlans)).toBe(0)
    await w.get('[data-plugin="devFlow"] [data-plugin-toggle]').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map(f => f.params)).toEqual([{ id: 'devFlow', enabled: true }])
    const updated = list()
    updated.plugins[0].enabled = updated.plugins[0].active = true
    await reply(Methods.PluginsSetEnabled, updated)
    expect(w.get<HTMLInputElement>('[data-plugin="devFlow"] [data-plugin-toggle]').element.checked).toBe(true)
    expect(count(Methods.UsageSetSource)).toBe(0)
    w.unmount()
    expect(count(Methods.UsageUnsubscribe)).toBe(0)
  })

  it('drops stale replies: an older list, and any reply of an older connection', async () => {
    const { reply, sock, show, connection, open, count, plugins } = await setup()
    const w = await show()
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ plugins: [{ id: 'fresh', name: 'f', description: '', enabled: true, active: true, available: true }] }), 1)
    await reply(Methods.PluginsList, list()) // older request answered late
    expect(w.findAll('[data-plugin]').map((r) => r.attributes('data-plugin'))).toEqual(['fresh'])

    // A write in flight when the connection drops is not resent on reconnect.
    await w.find('[data-plugin-toggle]').trigger('change')
    expect(count(Methods.PluginsSetEnabled)).toBe(1)
    const old = sock()
    const write = old.sent.find((f) => f.method === Methods.PluginsSetEnabled)!
    old.drop()
    await flush()
    expect(w.find('[data-plugin-toggle]').exists()).toBe(false)
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    connection.retryNow()
    await open()
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    expect(count(Methods.PluginsList)).toBe(1)
    old.reply(write.id!, list({ plugins: [] })) // late reply of the old connection
    await flush(10)
    expect(plugins.pluginSettings.loaded).toBe(false)
    expect(plugins.pluginSettings.plugins).toEqual([])
    await reply(Methods.PluginsList, list())
    expect(w.findAll('[data-plugin]')).toHaveLength(2)
    expect((w.find('[data-plugin-toggle]').element as HTMLInputElement).disabled).toBe(false)
  })

  it('refreshes on plugins.changed only while shown; failures resync without resending', async () => {
    const { reply, fail, sock, show, count } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list())
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list())

    await w.find('[data-plugin="quota"] [data-plugin-toggle]').trigger('change')
    await fail(Methods.PluginsSetEnabled, Codes.Unavailable)
    expect(count(Methods.PluginsSetEnabled)).toBe(1)
    expect(count(Methods.PluginsList)).toBe(3) // resync, not a resend
    await reply(Methods.PluginsList, list())

    w.unmount()
    sock().event(Events.PluginsChanged, {})
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(3)
    expect(count(Methods.UsagePlans)).toBe(0)
  })

  it('keeps plugin controls separate from quota after a failed read; refresh re-reads, empty lists are not unsupported', async () => {
    const { count, fail, reply, show } = await setup()
    const w = await show()
    await fail(Methods.PluginsList, Codes.Unavailable)
    expect(w.find('[data-testid="plugins-error"]').exists()).toBe(true)
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    await w.find('[data-plugins-refresh]').trigger('click')
    await flush(10)
    expect(count(Methods.PluginsList)).toBe(2)
    await reply(Methods.PluginsList, list({ plugins: [] }))
    expect(w.find('[data-plugin-fallback]').exists()).toBe(false)
    expect(w.find('[data-testid="plugins-empty"]').text()).toContain('plugins/')
    expect(w.text()).not.toContain('cannot manage plugins')
  })

  it('follows the TUI switch rules: no source cannot start, a running plugin can stop', async () => {
    const { pending, reply, show } = await setup()
    const w = await show()
    await reply(Methods.PluginsList, list({ plugins: [
      { id: 'gone', name: '', description: '', enabled: false, active: false, available: false },
      { id: 'stray', name: '', description: '', enabled: false, active: true, available: true },
    ] }))
    const box = (id: string) => w.find(`[data-plugin="${id}"] [data-plugin-toggle]`)
    expect((box('gone').element as HTMLInputElement).disabled).toBe(true)
    expect(w.find('[data-plugin="gone"] [data-plugin-status]').text()).toBe('Source missing')
    expect(w.find('[data-plugin="gone"] [data-plugin-description]').text()).toBe('No description')
    expect((box('stray').element as HTMLInputElement).checked).toBe(true)
    expect(w.find('[data-plugin="stray"] [data-plugin-status]').text()).toBe('Running · disabled in config')
    expect(w.find('[data-plugin-reload]').exists()).toBe(false)
    await box('gone').trigger('change')
    await box('stray').trigger('change')
    expect(pending(Methods.PluginsSetEnabled).map((f) => f.params)).toEqual([{ id: 'stray', enabled: false }])
  })

  it('shows the active and file versions, reloads just the selected plugin and refreshes on failure', async () => {
    const { pending, reply, fail, show, count } = await setup()
    const w = await show()
    const demo = { id: 'demo', name: 'Demo', description: 'old', active: true, enabled: true, available: true,
      version: '2.0', activeVersion: '1.0', sourceChanged: true }
    await reply(Methods.PluginsList, list({ plugins: [demo] }))
    expect(w.get('[data-plugin-status]').text()).toBe('Reload needed')
    expect(w.get('[data-file-version]').text()).toBe('File 2.0')
    expect(w.get('[data-running-version]').text()).toBe('Running 1.0')
    const reload = () => w.get('[data-plugin-reload]')
    await reload().trigger('click')
    expect(pending(Methods.PluginsReload).map(f => f.params)).toEqual([{ id: 'demo' }])
    expect(reload().attributes('disabled')).toBeDefined()
    expect(w.get('[data-plugin-toggle]').attributes('disabled')).toBeDefined()
    await fail(Methods.PluginsReload, Codes.Backend)
    await reply(Methods.PluginsList, list({ plugins: [{ ...demo, loadError: 'compile' }] }))
    expect(w.get('[data-plugin-status]').text()).toMatch(/Previous version/)
    expect(w.get('[data-plugin-diagnostic]').text()).toContain('Lua syntax error')
    expect(count(Methods.PluginsReload)).toBe(1)
    await reload().trigger('click')
    await reply(Methods.PluginsReload, list({ plugins: [{ ...demo, sourceChanged: false, activeVersion: '2.0' }] }))
    expect(w.get('[data-running-version]').text()).toBe('Running 2.0')
    expect(w.find('[data-plugin-diagnostic]').exists()).toBe(false)
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })

  it('retains local sidebar visibility across plugin unloads', async () => {
    const widgets = [{ kind: 'sidebar', id: 'devFlow.summary', title: 'Coverage' }]
    const { count, reply, show, sock } = await setup({ pluginWidgets: widgets })
    const { loadPref } = await import('@/stores/prefs')
    const w = await show()
    await reply(Methods.PluginsList, list())
    const box = () => w.find('[data-plugin="devFlow"] [data-widget-toggle="sidebar:devFlow.summary"]')
    expect((box().element as HTMLInputElement).checked).toBe(true)
    await box().trigger('change')
    expect(loadPref('hiddenPluginSidebar', [])).toEqual(['devFlow.summary'])
    sock().event(Events.PluginsChanged, { widgets: [] })
    await flush(10)
    await reply(Methods.PluginsList, list())
    expect(box().exists()).toBe(false)
    sock().event(Events.PluginsChanged, { widgets })
    await flush(10)
    await reply(Methods.PluginsList, list())
    expect((box().element as HTMLInputElement).checked).toBe(false)
    await box().trigger('change')
    expect(loadPref('hiddenPluginSidebar', [])).toEqual([])
    expect((box().element as HTMLInputElement).checked).toBe(true)
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })

  it('accepts camelCase plugin ids in command names', async () => {
    await setup({ pluginCommands: ['devFlow.start', 'Bad.x'] })
    const { pluginCommands } = await import('@/stores/daemon')
    expect([...pluginCommands.value.keys()]).toEqual(['devFlow.start', 'start'])
  })

  it('distinguishes equally titled sidebar panels and does not offer switches for summaries', async () => {
    const pluginWidgets = [
      { kind: 'sidebar', id: 'devFlow.summary', title: 'Coverage' },
      { kind: 'sidebar', id: 'devFlow.tests', title: 'Coverage' },
      { kind: 'summary', id: 'devFlow.summary', title: 'Coverage' },
    ]
    const pluginSidebar = pluginWidgets.slice(0, 2).map(w => ({ id: w.id, title: w.title, text: w.id }))
    const { count, reply, show } = await setup({ pluginWidgets, pluginSidebar })
    const { mount } = await import('@vue/test-utils')
    const panel = mount((await import('../sidebar/PluginPanel.vue')).default)
    const visible = () => panel.findAll('[data-testid="plugin-sidebar-item"]').map(item => item.attributes('data-id'))
    const w = await show()
    await reply(Methods.PluginsList, list())
    const rows = w.findAll('[data-plugin="devFlow"] [data-widget-toggle]')
    expect(rows.map(row => row.element.parentElement?.textContent?.trim())).toEqual([
      'Show in sidebar · devFlow.summary · Coverage',
      'Show in sidebar · devFlow.tests · Coverage',
    ])
    expect(visible()).toEqual(['devFlow.summary', 'devFlow.tests'])
    await rows[0].trigger('change')
    expect(rows.map(row => (row.element as HTMLInputElement).checked)).toEqual([false, true])
    expect(visible()).toEqual(['devFlow.tests'])
    await rows[1].trigger('change')
    expect(rows.map(row => (row.element as HTMLInputElement).checked)).toEqual([false, false])
    expect(visible()).toEqual([])
    panel.unmount()
    expect(count(Methods.PluginsSetEnabled)).toBe(0)
    w.unmount()
  })
})
