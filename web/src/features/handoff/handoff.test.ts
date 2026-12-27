import { afterEach, beforeAll, beforeEach, describe, expect, test, vi } from 'vitest'
import { MoguError } from '@/protocol/errors'
import { Codes, HandoffReasons, Methods, type ModelRoute, type SessionHandoffResult } from '@/protocol/types'
import { findCommand, runCommand } from '@/ext'
import { installFeatures } from '@/features'
import { closeLayer, ui } from '@/stores/ui'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { onInbox, sessions, type Tab } from '@/stores/sessions'
import { pinned } from '@/stores/workspace'
import { language } from '@/lib/i18n'
import {
  cannotHandoff,
  handoffChoices,
  handoffFailureText,
  handoffReasonText,
  handoffing,
  requestHandoff,
  type HandoffDeps,
} from './handoff'

const target = { phase: 'live' as const, bindingEpoch: 7 }

const routeA: ModelRoute = {
  routeId: 'alpha:m1',
  backendId: 'alpha',
  backendName: 'Alpha',
  provider: 'prov',
  model: 'm1',
  name: 'M1',
  available: true,
  images: true,
  thinking: ['low', 'high'],
}

const routeB: ModelRoute = {
  routeId: 'beta:m2',
  backendId: 'beta',
  backendName: 'Beta',
  provider: 'prov',
  model: 'm2',
  name: 'M2',
  available: true,
  images: true,
  thinking: ['low', 'high'],
}

function addTab(over: Partial<Tab> = {}): Tab {
  const tab = {
    id: 'tab-1',
    session: 'S1',
    logicalId: 'L1',
    file: '',
    cwd: '/project',
    phase: 'ready',
    snapshot: {
      revision: 1,
      meta: {
        session: 'S1',
        logicalId: 'L1',
        source: 'alpha',
        ...target,
        actions: { handoff: true },
        busy: false,
        compacting: false,
      } as never,
      items: [],
    },
    draft: 'keep source draft',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
    ...over,
  } as Tab
  sessions.tabs.push(tab)
  return sessions.tabs[sessions.tabs.length - 1]
}

function deps(result: () => Promise<SessionHandoffResult>, over: Partial<HandoffDeps> = {}) {
  const d = {
    call: vi.fn((_m: string, _p: unknown) => result()),
    online: () => true,
    openDraft: vi.fn(() => ({ id: 'draft-1' }) as Tab),
    hasDraft: vi.fn(() => false),
    confirmOverwrite: vi.fn((onConfirm: () => void) => onConfirm()),
    notify: vi.fn(() => ''),
    ...over,
  }
  return d as typeof d & HandoffDeps
}

beforeAll(installFeatures)
beforeEach(() => {
  connection.state = 'open'
  language.value = 'en'
  pinned.value = null
  onInbox.value = false
  sessions.tabs.splice(0)
  closeLayer()
})
afterEach(() => {
  connection.state = 'idle'
  daemon.info = null
  pinned.value = null
  language.value = 'en'
  closeLayer()
  for (const k of Object.keys(handoffing)) delete handoffing[k]
})

describe('explicit handoff', () => {
  test('registers /handoff only when the session advertises Actions.handoff', () => {
    const tab = addTab()
    const cmd = findCommand('handoff')
    expect(cmd).toBeDefined()
    expect(cmd?.available?.({ tab, args: '' })).toBe(true)
    expect(runCommand('/handoff', tab)).toBe(true)
    expect(ui.layers.at(-1)?.props).toMatchObject({ tabId: tab.id, session: tab.session })

    tab.snapshot!.meta.actions = { handoff: false }
    expect(cmd?.available?.({ tab, args: '' })).toBe(false)
  })

  test('filters destination choices to other available backends and disambiguates duplicate labels', () => {
    const dupA: ModelRoute = { ...routeA, backendName: 'Shared' }
    const dupB: ModelRoute = { ...routeB, backendName: 'Shared' }
    const unavail: ModelRoute = { ...routeB, routeId: 'gamma:m', backendId: 'gamma', backendName: 'Gamma', available: false }
    expect(handoffChoices([dupA, dupB, unavail], 'alpha')).toEqual([
      { backendId: 'beta', label: 'Shared (beta)', detail: 'prov · m2' },
    ])
  })

  test('requests read-only session.handoff and fills New draft without touching the source', async () => {
    const tab = addTab()
    sessions.activeId = tab.id
    const handoffText = '# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nhello\n\n## Current Request\n\n'
    const d = deps(async () => ({ targetBackend: 'beta', cwd: '/project', text: handoffText }))
    const res = await requestHandoff(tab, 'beta', d)
    expect(res).toEqual({ targetBackend: 'beta', cwd: '/project', text: handoffText })
    expect(d.call).toHaveBeenCalledWith(Methods.SessionHandoff, {
      session: 'S1',
      targetBackend: 'beta',
      target,
    })
    expect(d.openDraft).toHaveBeenCalledWith({
      cwd: '/project',
      projectCwd: undefined,
      draft: handoffText,
      targetBackend: 'beta',
      background: false,
    })
    expect(d.notify).toHaveBeenCalledWith('success', expect.stringMatching(/Handoff draft ready/))
    expect(tab.draft).toBe('keep source draft')
    expect(handoffing[tab.id]).toBeUndefined()
  })

  test('refuses drafts, same-backend targets, offline calls, and explains daemon refusal reasons', async () => {
    const draft = addTab({ id: 'draft-tab', session: '', logicalId: undefined, phase: 'draft', snapshot: null })
    expect(cannotHandoff(draft)).toContain('/model')

    const tab = addTab()
    const same = deps(async () => ({ targetBackend: 'alpha', cwd: '/project', text: 'x' }))
    expect(await requestHandoff(tab, 'alpha', same)).toBeNull()
    expect(same.call).not.toHaveBeenCalled()

    const offline = { ...deps(async () => ({ targetBackend: 'beta', cwd: '/project', text: 'x' })), online: () => false }
    expect(await requestHandoff(tab, 'beta', offline)).toBeNull()
    expect(offline.call).not.toHaveBeenCalled()

    const busy = deps(async () => { throw new MoguError(Codes.Unavailable, 'session busy', { reason: HandoffReasons.Busy }) })
    expect(await requestHandoff(tab, 'beta', busy)).toBeNull()
    expect(busy.openDraft).not.toHaveBeenCalled()
    expect(busy.notify).toHaveBeenCalledWith('error', expect.stringMatching(/current turn/))
    expect(tab.draft).toBe('keep source draft')

    for (const reason of [
      HandoffReasons.Unsupported,
      HandoffReasons.TargetUnavailable,
      HandoffReasons.Busy,
      HandoffReasons.Empty,
      HandoffReasons.Budget,
      HandoffReasons.CredentialMaterial,
      HandoffReasons.UnextractableText,
      HandoffReasons.Unverified,
    ]) {
      const text = handoffReasonText(reason)
      expect(text).not.toContain('handoff_')
    }
    expect(handoffFailureText(new MoguError(Codes.ReadOnly, 'ro'))[0]).toBe('warning')
  })

  test('drops a late handoff reply if the grant was revoked while in flight', async () => {
    const tab = addTab()
    let finish!: (v: SessionHandoffResult) => void
    const d = deps(() => new Promise<SessionHandoffResult>(r => { finish = r }))
    const pending = requestHandoff(tab, 'beta', d)
    tab.snapshot!.meta.actions = { handoff: false }
    finish({ targetBackend: 'beta', cwd: '/project', text: '# Conversation Handoff\n\nbody' })
    expect(await pending).toBeNull()
    expect(d.openDraft).not.toHaveBeenCalled()
    expect(handoffing[tab.id]).toBeUndefined()
  })

  test('ignores overwrite confirmation after the handoff grant is revoked', async () => {
    const tab = addTab({ draft: '/handoff' })
    sessions.activeId = tab.id
    let confirm!: () => void
    const d = deps(async () => ({ targetBackend: 'beta', cwd: '/project', text: 'handoff' }), {
      hasDraft: () => true,
      confirmOverwrite: callback => { confirm = callback },
    })
    await requestHandoff(tab, 'beta', d)
    tab.snapshot!.meta.actions = { handoff: false }
    confirm()
    expect(d.openDraft).not.toHaveBeenCalled()
    expect(tab.draft).toBe('/handoff')
  })

  test('rejects mismatched targetBackend from daemon without opening a draft', async () => {
    const tab = addTab()
    sessions.activeId = tab.id
    const d = deps(async () => ({ targetBackend: 'gamma', cwd: '/project', text: '# Conversation Handoff\n\nbody' }))
    expect(await requestHandoff(tab, 'beta', d)).toBeNull()
    expect(d.openDraft).not.toHaveBeenCalled()
    expect(d.notify).toHaveBeenCalledWith('warning', expect.stringMatching(/consistent history snapshot/))
  })

  test('keeps a late handoff in the background on Inbox', async () => {
    const tab = addTab()
    sessions.activeId = tab.id
    const d = deps(async () => ({ targetBackend: 'beta', cwd: '/project', text: 'handoff' }))
    const pending = requestHandoff(tab, 'beta', d)
    onInbox.value = true
    await pending
    expect(d.openDraft).toHaveBeenCalledWith(expect.objectContaining({ background: true }))
  })

  test('opens late handoff draft in background when user already switched tabs or went Home', async () => {
    const tab = addTab({ draft: '/handoff' })
    const other = addTab({ id: 'tab-2', session: 'S2', logicalId: 'L2', draft: 'other work' })
    sessions.activeId = tab.id
    let finish!: (v: SessionHandoffResult) => void
    const d = deps(() => new Promise<SessionHandoffResult>(r => { finish = r }))
    const pending = requestHandoff(tab, 'beta', d)

    // User switches to another tab before daemon replies.
    sessions.activeId = other.id
    const handoffText = '# Conversation Handoff\n\n## Current Request\n\n'
    finish({ targetBackend: 'beta', cwd: '/project', text: handoffText })
    expect(await pending).not.toBeNull()
    expect(sessions.activeId).toBe(other.id)
    expect(d.openDraft).toHaveBeenCalledWith(expect.objectContaining({
      targetBackend: 'beta',
      background: true,
      draft: handoffText,
    }))
    expect(tab.draft).toBe('')

    // User switches to Home before daemon replies.
    sessions.activeId = tab.id
    const pendingHome = requestHandoff(tab, 'beta', d)
    sessions.activeId = ''
    finish({ targetBackend: 'beta', cwd: '/project', text: handoffText })
    expect(await pendingHome).not.toBeNull()
    expect(sessions.activeId).toBe('')
    expect(d.openDraft).toHaveBeenLastCalledWith(expect.objectContaining({ background: true }))
  })

  test('prompts with ConfirmDialog (defaulting to Cancel) before overwriting an existing draft', async () => {
    const tab = addTab({ draft: '/handoff' })
    sessions.activeId = tab.id
    const handoffText = '# Conversation Handoff\n\n## Current Request\n\n'
    const openDraft = vi.fn(() => ({ id: 'draft-1' }) as Tab)
    const notify = vi.fn(() => '')
    const callMock = vi.fn(async () => ({ targetBackend: 'beta', cwd: '/project', text: handoffText }))

    expect(await requestHandoff(tab, 'beta', { call: callMock, online: () => true, openDraft, hasDraft: () => true, notify })).not.toBeNull()
    const { ConfirmDialog } = await import('@/ui')
    const { mount } = await import('@vue/test-utils')
    const layer = ui.layers.at(-1)!
    expect(layer.component).toBe(ConfirmDialog)
    expect(layer.props).toMatchObject({ confirm: 'Overwrite' })
    expect(openDraft).not.toHaveBeenCalled()
    expect(tab.draft).toBe('/handoff')

    const w1 = mount(ConfirmDialog, { props: layer.props as never })
    await w1.get('[data-testid="confirm-cancel"]').trigger('click')
    expect(openDraft).not.toHaveBeenCalled()
    expect(tab.draft).toBe('/handoff')
    w1.unmount()

    const w2 = mount(ConfirmDialog, { props: layer.props as never })
    await w2.get('[data-testid="confirm-yes"]').trigger('click')
    expect(openDraft).toHaveBeenCalledWith({
      cwd: '/project',
      projectCwd: undefined,
      draft: handoffText,
      targetBackend: 'beta',
      background: false,
    })
    expect(tab.draft).toBe('')
    expect(notify).toHaveBeenCalledWith('success', expect.stringMatching(/Handoff draft ready/))
    w2.unmount()
  })

  test('does not overwrite or prompt when a late handoff arrives while another draft exists in background', async () => {
    const tab = addTab({ draft: '/handoff' })
    const other = addTab({ id: 'tab-2', session: 'S2', logicalId: 'L2', draft: 'other work' })
    sessions.activeId = tab.id
    let finish!: (v: SessionHandoffResult) => void
    const d = deps(() => new Promise<SessionHandoffResult>(r => { finish = r }), {
      hasDraft: () => true,
      confirmOverwrite: vi.fn(),
    })
    const pending = requestHandoff(tab, 'beta', d)
    sessions.activeId = other.id
    finish({ targetBackend: 'beta', cwd: '/project', text: '# Conversation Handoff\n\n## Current Request\n\n' })
    expect(await pending).not.toBeNull()
    expect(d.confirmOverwrite).not.toHaveBeenCalled()
    expect(d.openDraft).not.toHaveBeenCalled()
    expect(tab.draft).toBe('/handoff')
    expect(d.notify).toHaveBeenCalledWith('warning', expect.stringMatching(/unsent draft/))
  })

  test('refuses /handoff in guest (pinned) workspace mode', async () => {
    const tab = addTab()
    pinned.value = { url: 'ws://other', hasDraft: false } as never
    expect(cannotHandoff(tab)).toMatch(/workspace/i)
    const d = deps(async () => ({ targetBackend: 'beta', cwd: '/project', text: 'x' }))
    expect(await requestHandoff(tab, 'beta', d)).toBeNull()
    expect(d.call).not.toHaveBeenCalled()
  })

  test('rejects /handoff with extra arguments or multiline text', () => {
    const tab = addTab()
    expect(runCommand('/handoff beta', tab)).toBe(false)
    expect(runCommand('/handoff\nline 2\nline 3', tab)).toBe(false)
    expect(ui.layers).toHaveLength(0)
  })
})
