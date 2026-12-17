import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import type { Dialog, Frame } from '@/protocol/types'
import { FakeSocket, flush, info, snapshot } from '../../../../tests/helpers'

const fruit: Dialog = { id: 'd1', method: 'select', title: 'Pick a fruit', options: ['apple', 'banana', 'cherry'], created: 100 }
const sure: Dialog = { id: 'd2', method: 'confirm', title: 'Sure?', created: 200 }

// The stores are page singletons: fresh modules for every test.
async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  document.body.innerHTML = ''
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const store = await import('@/stores/sessions')
  const ui = await import('@/stores/ui')
  const { mount } = await import('@vue/test-utils')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  store.installSessionStore()
  ;(await import('../index')).install()
  const clock = await import('../clock')
  const Inline = (await import('../InlineDialogs.vue')).default
  const Hint = (await import('../PendingHint.vue')).default
  const drafts = await import('../drafts')
  const { defineComponent, h } = await import('vue')
  // What TranscriptView renders at the end of the active tab's transcript.
  const Host = defineComponent({
    setup: () => () => {
      const tab = store.activeTab.value
      return h(Inline, { tab, session: tab?.session ?? '', readonly: readonly.value })
    },
  })
  const { ref } = await import('vue')
  const readonly = ref(false)
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const sock = () => sockets[sockets.length - 1]
  const done = new Set<string>()
  async function boot() {
    sock().open()
    sock().reply(sock().request('daemon.info')!.id!, info())
    await flush(10)
  }
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  await boot()
  await ready
  function pending(method: string): Frame | undefined {
    return sock().sent.find((f) => f.method === method && !done.has(sockets.indexOf(sock()) + ':' + f.id))
  }
  async function reply(method: string, result: unknown) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    done.add(sockets.indexOf(sock()) + ':' + f.id)
    sock().reply(f.id!, result)
    await flush(10)
    await nextTick()
    return f
  }
  async function fail(method: string, code: string) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method)
    done.add(sockets.indexOf(sock()) + ':' + f.id)
    sock().fail(f.id!, code)
    await flush(10)
    await nextTick()
    return f
  }
  await reply('sessions.live', { sessions: [] })
  await reply('projects.list', { projects: [] })
  const host = mount(Host, { attachTo: document.body })
  const hint = mount(Hint, { attachTo: document.body })
  async function open(session: string, dialogs: Dialog[], over: Record<string, unknown> = {}) {
    const tab = store.openSession({ session })!
    await reply('session.subscribe', snapshot(session, 1, [], { dialogs, ...over }))
    return tab
  }
  async function patchMeta(session: string, revision: number, dialogs: Dialog[]) {
    const tab = store.tabBySession(session)!
    sock().event('session.patch', { session, revision, meta: { ...tab.snapshot!.meta, dialogs } })
    await flush()
    await nextTick()
  }
  return { connection, store, ui, clock, drafts, readonly, sock, sockets, boot, reply, fail, pending, host, hint, open, patchMeta }
}

beforeEach(() => vi.useRealTimers())
afterEach(() => {
  document.body.innerHTML = ''
})

const cards = (host: { findAll: (s: string) => unknown[] }) => host.findAll('[data-testid="extension-dialog"], [data-testid="questionnaire"]').length

describe('inline dialogs', () => {
  it('lists the active session\'s dialogs oldest first, as cards without a backdrop', async () => {
    const { host, sock, open, fail, ui } = await setup()
    await open('h1', [sure, fruit])
    const titles = host.findAll('[data-testid="extension-dialog"] h2').map((x) => x.text())
    expect(titles).toEqual(['Pick a fruit', 'Sure?'])
    expect(document.querySelector('[aria-modal="true"]')).toBeNull()
    expect(document.querySelector('.fixed.inset-0')).toBeNull()
    const banana = host.findAll('[role="option"]').find((b) => b.text().includes('banana'))!
    await banana.trigger('click')
    await nextTick()
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'd1', value: 'banana' })
    // Hidden at once; the other one stays.
    expect(host.text()).not.toContain('Pick a fruit')
    expect(host.text()).toContain('Sure?')
    // not_found: someone else answered first. Quietly stays closed.
    await fail('session.dialog', 'not_found')
    expect(host.text()).not.toContain('Pick a fruit')
    expect(ui.ui.toasts).toEqual([])
    // Confirm: y answers yes.
    await host.find('[data-testid="extension-dialog"]').trigger('keydown', { key: 'y' })
    expect(sock().sent.filter((f) => f.method === 'session.dialog').at(-1)!.params).toEqual({ session: 'h1', dialog: 'd2', confirmed: true })
    expect(cards(host)).toBe(0)
  })

  it('shows a card again, with what was typed, when the answer failed; drops it when the daemon does', async () => {
    const { host, open, fail, ui, patchMeta, drafts } = await setup()
    const ask: Dialog = { id: 'i1', method: 'input', title: 'Name?', created: 1 }
    await open('h1', [ask])
    await host.find('[data-testid="dialog-input"]').setValue('Ada')
    await host.find('[data-testid="dialog-submit"]').trigger('click')
    expect(cards(host)).toBe(0)
    await fail('session.dialog', 'bad_request')
    expect((host.find('[data-testid="dialog-input"]').element as HTMLInputElement).value).toBe('Ada')
    expect(ui.ui.toasts.map((t) => t.level)).toEqual(['error'])
    // Answered elsewhere: it leaves meta.dialogs, the card and its draft go.
    expect(drafts.hasDialogDraft('h1\u0000i1')).toBe(true)
    await patchMeta('h1', 2, [])
    expect(cards(host)).toBe(0)
    expect(drafts.hasDialogDraft('h1\u0000i1')).toBe(false)
  })

  it('keeps an answer with an unknown outcome hidden and never resends it', async () => {
    const { host, open, fail, ui, sock } = await setup()
    await open('h1', [fruit])
    await host.findAll('[role="option"]')[0].trigger('click')
    await fail('session.dialog', 'unknown')
    expect(host.text()).not.toContain('Pick a fruit')
    expect(ui.ui.toasts.map((t) => t.level)).toEqual(['warning'])
    expect(sock().sent.filter((f) => f.method === 'session.dialog').length).toBe(1)
  })

  it('waits while you work in another tab, keeps the unfinished answer and the hint leads back', async () => {
    const { host, hint, open, store, sock } = await setup()
    const ask: Dialog = { id: 'i1', method: 'editor', title: 'Notes', prefill: 'one', created: 1 }
    const a = await open('h1', [ask, { ...fruit, created: 2 }])
    await host.find('[data-testid="dialog-editor"]').setValue('one\ntwo')
    await host.findAll('[role="option"]')[2].trigger('mouseenter') // highlight cherry
    await open('h2', [])
    expect(store.activeTab.value!.session).toBe('h2')
    await nextTick()
    expect(cards(host)).toBe(0)
    expect(hint.text()).toMatch(/Waiting for your answer|等待你的回答/)
    expect(sock().request('session.dialog')).toBeUndefined()
    await hint.find('button').trigger('click')
    await nextTick()
    expect(store.activeTab.value!.id).toBe(a.id)
    expect((host.find('[data-testid="dialog-editor"]').element as HTMLTextAreaElement).value).toBe('one\ntwo')
    expect(host.findAll('[role="option"]')[2].attributes('aria-selected')).toBe('true')
    // The hint only lists other tabs.
    expect(hint.find('[data-testid="dialog-waiting"]').exists()).toBe(false)
    await host.find('[data-testid="dialog-submit"]').trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'i1', value: 'one\ntwo' })
  })

  it('counts down on the daemon clock and removes an expired card', async () => {
    const { host, open, clock } = await setup()
    const now = Date.now()
    await open('h1', [{ id: 't', method: 'confirm', title: 'Quick?', created: now - 1000, timeoutMs: 3000 }])
    clock.now.value = now
    await nextTick()
    expect(host.find('[data-testid="dialog-countdown"]').text()).toContain('2s')
    clock.now.value = now + 2500
    await nextTick()
    expect(cards(host)).toBe(0)
  })

  it('disables the cards while disconnected and enables them with the fresh snapshot', async () => {
    const { host, open, sock, boot, reply, connection } = await setup()
    await open('h1', [fruit])
    sock().drop()
    await flush(10)
    await nextTick()
    expect(connection.connection.state).toBe('reconnecting')
    expect(host.text()).toContain('Pick a fruit')
    expect(host.find('fieldset').attributes('disabled')).toBeDefined()
    const sent = sock().sent.length
    await host.findAll('[role="option"]')[1].trigger('click')
    expect(sock().sent.length).toBe(sent)
    // Reconnect: the fresh snapshot still lists it.
    await new Promise((r) => setTimeout(r, 300))
    await boot()
    await reply('sessions.live', { sessions: [] })
    await reply('session.subscribe', snapshot('h1', 3, [], { dialogs: [fruit] }))
    expect(connection.connection.state).toBe('open')
    expect(host.find('fieldset').attributes('disabled')).toBeUndefined()
    await host.findAll('[role="option"]')[1].trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'd1', value: 'banana' })
  })

  it('shows nothing in a read-only recording', async () => {
    const { host, open, readonly } = await setup()
    await open('h1', [fruit])
    expect(cards(host)).toBe(1)
    readonly.value = true
    await nextTick()
    expect(cards(host)).toBe(0)
  })
})

const colours = JSON.stringify({
  review: false,
  questions: [
    { label: 'Color', question: 'Favourite colour?', options: ['red', 'blue'] },
    { label: 'Pets', question: 'Which pets?', options: ['cat', 'dog'], multiSelect: true },
  ],
})
const TUI_VECTOR =
  '{"answers":[{"answers":["blue"],"wasCustom":false,"completed":true},{"answers":["cat","hamster"],"customAnswers":["hamster"],"wasCustom":false,"completed":true}],"cancelled":false}'

describe('questionnaire card', () => {
  it('sends the native binding epoch and selected answer for a Codex async question', async () => {
    const { host, open, sock } = await setup()
    const placeholder = JSON.stringify({ questions: [{ question: 'Where?', options: ['A', 'B'] }] })
    await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', bindingEpoch: 3, placeholder, created: 1 }])
    await host.get('[data-testid="quest-row-1"]').trigger('click')
    const reply = sock().request('session.dialog')!.params as {value:string}
    expect(reply).toMatchObject({ session: 'h1', dialog: 'q', bindingEpoch: 3 })
    expect(JSON.parse(reply.value).answers[0].answers).toEqual(['B'])
  })

  it('answers the TUI fixture with the TUI encoding', async () => {
    const { host, open, sock } = await setup()
    await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', placeholder: colours, created: 1 }])
    expect(host.find('[data-testid="questionnaire"]').exists()).toBe(true)
    expect(host.text()).toContain('Favourite colour?')
    await host.find('[data-testid="quest-row-1"]').trigger('click') // blue
    expect(host.text()).toContain('Which pets?')
    await host.find('[data-testid="quest-row-0"]').trigger('click') // check cat
    await host.find('[data-testid="quest-row-2"]').trigger('click') // type your own
    await host.find('[data-testid="quest-input"]').setValue('hamster')
    await host.find('form').trigger('submit')
    await host.find('[data-testid="quest-submit"]').trigger('click') // submit the question
    expect(host.text()).toMatch(/cat、hamster|cat, hamster/)
    await host.find('[data-testid="quest-submit"]').trigger('click') // submit all
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'q', value: TUI_VECTOR })
  })

  it('keeps its page and choices while another tab is in front', async () => {
    const { host, open, store, sock } = await setup()
    const a = await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', placeholder: colours, created: 1 }])
    await host.find('[data-testid="quest-row-1"]').trigger('click') // blue
    await host.find('[data-testid="quest-row-0"]').trigger('click') // check cat
    await host.find('[data-testid="quest-row-2"]').trigger('click') // type your own
    await host.find('[data-testid="quest-input"]').setValue('hams')
    await open('h2', [])
    await nextTick()
    expect(host.find('[data-testid="questionnaire"]').exists()).toBe(false)
    store.activate(a.id)
    await nextTick()
    expect(host.text()).toContain('Which pets?')
    const field = host.find('[data-testid="quest-input"]')
    expect((field.element as HTMLInputElement).value).toBe('hams')
    await field.setValue('hamster')
    await host.find('form').trigger('submit')
    expect(host.find('[data-testid="quest-row-0"]').attributes('aria-selected')).toBe('true') // cat is still checked
    await host.find('[data-testid="quest-submit"]').trigger('click')
    await host.find('[data-testid="quest-submit"]').trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'q', value: TUI_VECTOR })
  })

  it('keeps a typed answer per question while visiting other questions', async () => {
    const { host, open, sock } = await setup()
    await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', placeholder: colours, created: 1 }])
    await host.find('[data-testid="quest-row-1"]').trigger('click') // blue
    await host.find('[data-testid="quest-row-0"]').trigger('click') // check cat
    await host.find('[data-testid="quest-row-2"]').trigger('click') // type your own
    await host.find('[data-testid="quest-input"]').setValue('hams')
    await host.find('[data-testid="quest-tab-0"]').trigger('click')
    expect(host.text()).toContain('Favourite colour?')
    expect(host.find('[data-testid="quest-input"]').exists()).toBe(false)
    await host.find('[data-testid="quest-tab-1"]').trigger('click')
    await nextTick()
    const field = host.find('[data-testid="quest-input"]')
    expect(document.activeElement).toBe(field.element)
    expect((field.element as HTMLInputElement).value).toBe('hams')
    await field.setValue('hamster')
    await host.find('form').trigger('submit')
    await host.find('[data-testid="quest-submit"]').trigger('click')
    await host.find('[data-testid="quest-submit"]').trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'q', value: TUI_VECTOR })
  })

  it('falls back to a plain input for a malformed payload', async () => {
    const { host, open, sock } = await setup()
    await open('h1', [{ id: 'bad', method: 'input', title: 'pi-goui:ask-question:v1', placeholder: '{', created: 1 }])
    expect(host.find('[data-testid="questionnaire"]').exists()).toBe(false)
    await host.find('[data-testid="dialog-input"]').setValue('plain')
    await host.find('[data-testid="dialog-input"]').trigger('keydown', { key: 'Enter' })
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'bad', value: 'plain' })
  })
})

describe('questionnaire keys', () => {
  it('returns focus to the selected row without reopening a cancelled input', async () => {
    const { host, open } = await setup()
    await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', placeholder: colours, created: 1 }])
    await host.get('[data-testid="quest-row-1"]').trigger('click')
    await host.get('[data-testid="quest-row-2"]').trigger('click')
    await host.get('[data-testid="quest-input"]').setValue('discard')
    await host.get('form button[type="button"]').trigger('click')
    await nextTick()
    expect(host.find('[data-testid="quest-input"]').exists()).toBe(false)
    expect(document.activeElement).toBe(host.get('[data-testid="quest-row-2"]').element)
  })

  it('Enter in the answer field only saves the answer', async () => {
    const { host, open, sock } = await setup()
    const placeholder = JSON.stringify({ questions: [{ question: 'A?', options: ['x'] }, { question: 'B?', options: ['y', 'z'], multiSelect: true }] })
    await open('h1', [{ id: 'q', method: 'input', title: 'pi-goui:ask-question:v1', placeholder, created: 1 }])
    await host.find('[data-testid="quest-row-0"]').trigger('click') // x
    await host.find('[data-testid="quest-row-2"]').trigger('click') // type your own (multi)
    const field = host.find('[data-testid="quest-input"]')
    await field.setValue('w')
    await field.trigger('keydown', { key: 'Enter' })
    await nextTick()
    expect(document.activeElement).toBe(host.get('[data-testid="quest-row-0"]').element)
    // Still on B with the custom answer checked, not submitted.
    expect(host.text()).toContain('B?')
    expect(host.find('[data-testid="quest-input"]').exists()).toBe(false)
    expect(host.find('[data-testid="quest-row-2"]').attributes('aria-selected')).toBe('true')
    expect(host.text()).not.toMatch(/Check your answers|请检查答案/)
    // Arrow keys and Enter on the page then submit the question.
    await host.find('[data-testid="questionnaire"]').trigger('keydown', { key: 'Enter' })
    expect(host.text()).toMatch(/Check your answers|请检查答案/)
    await host.find('[data-testid="questionnaire"]').trigger('keydown', { key: 'Escape' })
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'q', cancelled: true })
  })
})

describe('directory trust', () => {
  it('offers trust only when advertised, never by default or shortcut, and sends it alone', async () => {
    const { host, sock, open } = await setup()
    const approve: Dialog = { id: 'a1', method: 'select', title: 'Run command?', options: ['Decline', 'Allow once'], trustDirectory: '/work/mogu', bindingEpoch: 4, created: 1 }
    const ok: Dialog = { id: 'a2', method: 'confirm', title: 'Allow?', trustDirectory: '/work/test\\mogu', bindingEpoch: 4, created: 2 }
    const plain: Dialog = { id: 'a3', method: 'input', title: 'Name?', trustDirectory: '/work/mogu', created: 3 }
    await open('h1', [approve, ok, plain, sure])
    const all = host.findAll('[data-testid="extension-dialog"]')
    expect(all.map((c) => c.find('[data-testid="dialog-trust"]').exists())).toEqual([true, true, false, false])
    expect(all[0].find('[data-testid="dialog-trust"]').text()).toMatch(/Trust \(mogu\)|信任\(mogu\)/)
    expect(all[0].find('[data-testid="dialog-trust-note"]').text()).toContain('/work/mogu')
    expect(all[1].find('[data-testid="dialog-trust"]').text()).toContain('(test\\mogu)')
    // The default choice is still the first (refusal) option; keys never trust.
    expect(all[0].find('[aria-selected="true"]').text()).toContain('Decline')
    await all[1].trigger('keydown', { key: 't' })
    await all[1].trigger('keydown', { key: 'Enter' })
    expect(sock().sent.filter((f) => f.method === 'session.dialog')).toEqual([])
    await all[0].find('[data-testid="dialog-trust"]').trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'a1', trustDirectory: true, bindingEpoch: 4 })
  })
})
