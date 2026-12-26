import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import { installFeatures } from '@/features'
import type { Dialog, Frame } from '@/protocol/types'
import * as ui from '@/stores/ui'
import { flush, info, installTestPage, snapshot, trackRequests } from '../../../../tests/helpers'
import * as clock from '../clock'
import * as drafts from '../drafts'
import Inline from '../InlineDialogs.vue'
import Hint from '../PendingHint.vue'

const fruit: Dialog = { id: 'd1', method: 'select', title: 'Pick a fruit', options: ['apple', 'banana', 'cherry'], created: 100 }
const sure: Dialog = { id: 'd2', method: 'confirm', title: 'Sure?', created: 200 }
const mounted: VueWrapper[] = []

// Reset page singletons and mounted wrappers between tests.
async function setup() {
  while (mounted.length) mounted.pop()!.unmount()
  document.body.innerHTML = ''
  const { connection, sessions: store, sock } = await installTestPage()
  installFeatures()
  // What TranscriptView renders at the end of the active tab's transcript.
  const Host = defineComponent({
    setup: () => () => {
      const tab = store.activeTab.value
      return h(Inline, { tab, session: tab?.session ?? '', readonly: readonly.value })
    },
  })
  const readonly = ref(false)
  async function boot() {
    sock().open()
    sock().reply(sock().request('daemon.info')!.id!, info())
    await flush(10)
  }
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000' })
  await boot()
  await ready
  const requests = trackRequests(sock)
  const { pending } = requests
  const settle = async (f: Promise<Frame>) => {
    const frame = await f
    await nextTick()
    return frame
  }
  const reply = (method: string, result: unknown) => settle(requests.reply(method, result))
  const fail = (method: string, code: string) => settle(requests.fail(method, code))
  await reply('sessions.live', { sessions: [] })
  await reply('projects.list', { projects: [] })
  const host = mount(Host, { attachTo: document.body })
  const hint = mount(Hint, { attachTo: document.body })
  mounted.push(host, hint)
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
  return { connection, store, ui, clock, drafts, readonly, sock, boot, reply, fail, pending, host, hint, open, patchMeta }
}

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
  vi.useRealTimers()
  document.body.innerHTML = ''
})

const cards = (host: { findAll: (s: string) => unknown[] }) => host.findAll('[data-testid="extension-dialog"]').length

describe('inline dialogs', () => {
  it('keeps literal custom input distinct from a suggested display label', async () => {
    const { host, open, reply } = await setup()
    const literal = '"a\\u200d"'
    await open('h1', [{ ...fruit, questionnaire: { active: 0, questions: [{question: 'Choose?', options: [literal], multiSelect: true}] } }])
    await host.get('[data-testid="quest-row-1"]').trigger('click')
    const input = host.get('[data-testid="quest-input"]')
    await input.setValue(literal)
    await input.trigger('keydown', { key: 'Enter' })
    await host.get('[data-testid="quest-submit"]').trigger('click')
    expect((await reply('session.dialog', {})).params).toMatchObject({ answer: { custom: [literal] } })
  })

  it('restores the questionnaire tabs, checks and custom entries, and submits only from review', async () => {
    const { host, sock, open, patchMeta, reply } = await setup()
    const questions = [
      { label: 'Pets', question: 'Which pets?', options: ['cat', 'dog'], optionDescriptions: ['Feline', 'Canine'], multiSelect: true, answer: { choices: ['dog'], custom: ['owl'] } },
      { label: 'Notes', question: 'Extra notes?', optional: true },
    ]
    const form = { ...fruit, questionnaire: { questions, active: 0 } }
    await open('h1', [form])
    const get = (id: string) => host.get(`[data-testid="${id}"]`)
    expect(get('quest-tab-0').text()).toContain('Pets')
    expect(get('quest-row-0').text()).toContain('Feline')
    expect(get('quest-row-1').attributes('aria-selected')).toBe('true')
    expect(get('quest-row-2').text()).toContain('owl')
    await get('quest-row-1').trigger('click')
    await get('quest-row-0').trigger('click')
    await get('quest-row-3').trigger('click')
    await get('quest-input').setValue('fox')
    await get('quest-input').trigger('keydown', { key: 'Enter' })
    expect(sock().sent.filter(f => f.method === 'session.dialog')).toHaveLength(0)
    await get('quest-submit').trigger('click')
    const saved = await reply('session.dialog', {})
    expect(saved.params).toEqual({ session: 'h1', dialog: 'd1', answer: { choices: ['cat'], custom: ['owl', 'fox'] } })
    const review = { ...fruit, id: 'review', options: ['Edit 1', 'Edit 2', 'Send'], questionnaire: { questions, active: 2, submit: 'Send' } }
    await patchMeta('h1', 2, [review])
    expect(get('review-row-0').text()).toContain('owl')
    expect(get('review-row-1').text()).toContain('skipped (optional)')
    await get('review-row-0').trigger('click')
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'review', page: 0 })
    await patchMeta('h1', 3, [{ ...review, id: 'new-review' }])
    await get('quest-submit').trigger('click')
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'new-review', value: 'Send' })
  })

  it('hides tabs and custom input on single-question strict enum and supports skipping optional questions', async () => {
    const { host, open, patchMeta, reply } = await setup()
    await open('h1', [{
      ...fruit,
      questionnaire: {
        active: 0,
        problem: 'Pick a valid option',
        questions: [{
          label: 'Engine',
          question: 'Pick engine?',
          options: ['PostgreSQL', 'SQLite'],
          optionDescriptions: ['Relational SQL', 'Embedded file'],
          noCustom: true,
        }],
      },
    }])
    expect(host.findAll('[role="tab"]')).toHaveLength(0)
    expect(host.findAll('[role="option"]')).toHaveLength(2)
    expect(host.get('[data-testid="quest-problem"]').text()).toContain('Pick a valid option')
    expect(host.get('[data-testid="quest-row-0"]').text()).toContain('Relational SQL')
    await host.get('[data-testid="quest-row-1"]').trigger('click')
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'd1', answer: { choices: ['SQLite'] } })

    await patchMeta('h1', 2, [{
      ...fruit,
      id: 'opt',
      method: 'input',
      questionnaire: {
        active: 0,
        questions: [{ question: 'Optional comment?', optional: true }],
      },
    }])
    await host.get('[data-testid="quest-skip"]').trigger('click')
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'opt', answer: {} })
  })

  it('highlights and focuses default/saved single-choice answers, keeps Esc non-destructive in input, and labels multi-select Add clearly', async () => {
    const { host, sock, open, patchMeta, reply } = await setup()
    // 1. Boolean default:false highlights & focuses No (index 1), not Yes (index 0).
    await open('h1', [{
      ...fruit,
      id: 'bool-default',
      options: ['Yes', 'No'],
      questionnaire: {
        active: 0,
        questions: [{
          label: 'Copy',
          question: 'Copy current data?',
          options: ['Yes', 'No'],
          noCustom: true,
          answer: { choices: ['No'] },
        }],
      },
    }])
    await new Promise((r) => requestAnimationFrame(r))
    expect(host.get('[data-testid="quest-row-1"]').classes()).toContain('border-accent')
    expect(host.get('[data-testid="quest-row-0"]').classes()).not.toContain('border-accent')
    expect(document.activeElement).toBe(host.get('[data-testid="quest-row-1"]').element)
    await host.get('[data-testid="quest-row-1"]').trigger('click')
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'bool-default', answer: { choices: ['No'] } })

    // 2. Returning to edit a saved non-first option or custom answer highlights that exact row.
    await patchMeta('h1', 2, [{
      ...fruit,
      id: 'edit-custom',
      options: ['alpha', 'beta', 'Other…'],
      questionnaire: {
        message: '仅针对预发布数据库',
        active: 0,
        questions: [
          { label: 'First', question: 'Pick?', options: ['alpha', 'beta'], answer: { custom: ['gamma'] } },
          { label: 'Second', question: 'Reason?' },
        ],
      },
    }])
    expect(host.get('[data-testid="quest-message"]').text()).toBe('仅针对预发布数据库')
    expect(host.get('[data-testid="quest-row-2"]').classes()).toContain('border-accent')

    // 3. Multi-question pure-text Q2: pressing Esc in input exits editing instead of cancelling the whole questionnaire.
    await patchMeta('h1', 3, [{
      ...fruit,
      id: 'multi-text',
      method: 'input',
      questionnaire: {
        active: 1,
        questions: [
          { label: 'First', question: 'Pick?', options: ['alpha', 'beta'], answer: { choices: ['alpha'] } },
          { label: 'Notes', question: 'Any notes?' },
        ],
      },
    }])
    const sentBeforeEsc = sock().sent.length
    await host.get('[data-testid="quest-input"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    expect(sock().sent.length).toBe(sentBeforeEsc)
    expect(host.find('[data-testid="quest-input"]').exists()).toBe(false)
    // Pressing ArrowLeft now navigates back to Q1 without discarding saved answers.
    await host.get('[data-testid="questionnaire"]').trigger('keydown', { key: 'ArrowLeft' })
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'multi-text', page: 0 })

    // Explicit second Escape (outside edit mode) cancels the questionnaire cleanly.
    await patchMeta('h1', 4, [{
      ...fruit,
      id: 'multi-text-cancel',
      method: 'input',
      questionnaire: {
        active: 1,
        questions: [
          { label: 'First', question: 'Pick?', options: ['alpha', 'beta'], answer: { choices: ['alpha'] } },
          { label: 'Notes', question: 'Any notes?' },
        ],
      },
    }])
    await host.get('[data-testid="quest-input"]').trigger('keydown', { key: 'Escape' })
    await nextTick()
    await host.get('[data-testid="questionnaire"]').trigger('keydown', { key: 'Escape' })
    expect((await reply('session.dialog', {})).params).toEqual({ session: 'h1', dialog: 'multi-text-cancel', cancelled: true })

    // 4. Single-question multi-select custom input button says Add/添加, not Submit/提交.
    await patchMeta('h1', 5, [{
      ...fruit,
      id: 'single-multi',
      questionnaire: {
        active: 0,
        questions: [{ question: 'Tags?', options: ['a', 'b'], multiSelect: true }],
      },
    }])
    await host.get('[data-testid="quest-row-2"]').trigger('click')
    const formSubmit = host.get('[data-testid="quest-input"]').element.closest('form')!.querySelector('button[type="submit"]')!
    expect(formSubmit.textContent?.trim()).toMatch(/^(Add|添加)$/)
  })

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
    vi.useFakeTimers()
    const { host, open, sock, boot, reply, connection } = await setup()
    await open('h1', [fruit])
    const disconnected = sock()
    disconnected.drop()
    await flush(10)
    await nextTick()
    expect(connection.connection.state).toBe('reconnecting')
    expect(host.text()).toContain('Pick a fruit')
    expect(host.find('fieldset').attributes('disabled')).toBeDefined()
    const sent = sock().sent.length
    await host.findAll('[role="option"]')[1].trigger('click')
    expect(sock().sent.length).toBe(sent)
    // Reconnect: the fresh snapshot still lists it.
    await vi.advanceTimersByTimeAsync(300)
    expect(sock()).not.toBe(disconnected)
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

  it('treats a machine-looking title and JSON placeholder as ordinary input', async () => {
    const { host, open, sock } = await setup()
    const title = 'service:profile:v2'
    const placeholder = JSON.stringify({ questions: [{ question: 'Where?', options: ['A', 'B'] }] })
    await open('h1', [{ id: 'i', method: 'input', title, placeholder, created: 1 }])
    expect(host.get('h2').text()).toBe(title)
    const field = host.get('[data-testid="dialog-input"]')
    expect(field.attributes('placeholder')).toBe(placeholder)
    await field.setValue('plain')
    await field.trigger('keydown', { key: 'Enter' })
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'i', value: 'plain' })
  })

  it('moves focus between options and cancels with the binding epoch on Escape', async () => {
    const { host, open, sock } = await setup()
    await open('h1', [{ ...fruit, bindingEpoch: 3 }])
    const options = host.findAll('[role="option"]')
    await options[0].trigger('keydown', { key: 'ArrowDown' })
    await nextTick()
    expect(document.activeElement).toBe(options[1].element)
    expect(sock().request('session.dialog')).toBeUndefined()
    await options[1].trigger('keydown', { key: 'Escape' })
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'd1', bindingEpoch: 3, cancelled: true })
  })
})

describe('session trust', () => {
  it('offers trust only when advertised, never by default or shortcut, and sends it alone', async () => {
    const { host, sock, open } = await setup()
    const approve: Dialog = { id: 'a1', method: 'select', title: 'Run command?', options: ['Decline', 'Allow once'], trustSession: true, bindingEpoch: 4, created: 1 }
    const ok: Dialog = { id: 'a2', method: 'confirm', title: 'Allow?', trustSession: true, bindingEpoch: 4, created: 2 }
    const plain: Dialog = { id: 'a3', method: 'input', title: 'Name?', trustSession: true, created: 3 }
    await open('h1', [approve, ok, plain, sure])
    const all = host.findAll('[data-testid="extension-dialog"]')
    expect(all.map((c) => c.find('[data-testid="dialog-trust"]').exists())).toEqual([true, true, false, false])
    expect(all[0].findAll('footer button').map((b) => b.attributes('data-testid'))).toEqual(['dialog-cancel', 'dialog-trust'])
    expect(all[1].findAll('footer button').map((b) => b.attributes('data-testid'))).toEqual(['dialog-no', 'dialog-yes', 'dialog-trust'])
    expect(all[0].find('[data-testid="dialog-trust"]').text()).toMatch(/Trust this session|信任此会话/)
    const note = all[0].find('[data-testid="dialog-trust-note"]').text()
    expect(note).toMatch(/in this session until the daemon restarts|此会话中待处理及后续.*直至 daemon 重启/)
    expect(note).toMatch(/Actions can affect other paths|操作可影响目录之外/)
    // The default choice is still the first (refusal) option; keys never trust.
    expect(all[0].find('[aria-selected="true"]').text()).toContain('Decline')
    await all[1].trigger('keydown', { key: 't' })
    await all[1].trigger('keydown', { key: 'Enter' })
    expect(sock().sent.filter((f) => f.method === 'session.dialog')).toEqual([])
    await all[0].find('[data-testid="dialog-trust"]').trigger('click')
    expect(sock().request('session.dialog')!.params).toEqual({ session: 'h1', dialog: 'a1', trustSession: true, bindingEpoch: 4 })
  })
})
