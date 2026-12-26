// @vitest-environment node
import { afterEach, beforeAll, beforeEach, describe, expect, test, vi } from 'vitest'
import { MoguError } from '@/protocol/errors'
import type { Item, SessionForked } from '@/protocol/types'
import { runCommand } from '@/ext'
import { installFeatures } from '@/features'
import { messageActions } from '@/features/transcript/actions'
import { closeLayer, ui } from '@/stores/ui'
import { connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { sessions, type Tab } from '@/stores/sessions'
import { language } from '@/lib/i18n'
import { failureText, forkChoices, forking, reasonText, requestFork, type ForkDeps } from './fork'

const user = (id: string, text: string): Item => ({ id, role: 'user', text })
const reply = (id: string, text: string): Item => ({ id, role: 'assistant', text })

const target = { phase: 'live' as const, bindingEpoch: 7 }

function addTab(over: Partial<Tab> = {}, busy = false): Tab {
  const tab = {
    id: 'tab-1',
    session: 'S1',
    file: '/s/a.jsonl',
    cwd: '/p',
    phase: 'ready',
    snapshot: { revision: 1, meta: { session: 'S1', ...target, actions: { fork: true }, busy, compacting: false } as never, items: [user('e1/0', 'one'), reply('a1', 'first'), user('e2/0', 'two'), { ...reply('a2', 'second'), running: busy }] },
    draft: 'keep me',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
    ...over,
  } as Tab
  sessions.tabs.push(tab)
  return sessions.tabs[sessions.tabs.length - 1]
}

function deps(result: () => Promise<SessionForked>) {
  const d = {
    call: vi.fn((_m: string, _p: unknown) => result()),
    online: () => true,
    open: vi.fn(() => null),
    notify: vi.fn(() => ''),
  }
  return d as typeof d & ForkDeps
}

const forked: SessionForked = { file: '/s/b.jsonl', nativeId: 'n', name: '[1]a', cwd: '/p', parentFile: '/s/a.jsonl', turn: 1 }

const branch: SessionForked = { ...forked, file: '', parentFile: '', logicalId: 'child', parentLogicalId: 'source' }

function logicalTab() {
  return addTab({ file: '', logicalId: 'source' })
}

beforeAll(installFeatures)
beforeEach(() => {
  language.value = 'en'
  connection.state = 'open'
  sessions.tabs.splice(0)
})
afterEach(() => {
  connection.state = 'idle'
  daemon.info = null
  language.value = 'en'
  for (const k of Object.keys(forking)) delete forking[k]
})

describe('fork', () => {
  test('opens the fork in a new tab and leaves the source alone', async () => {
    const tab = addTab()
    const d = deps(async () => forked)
    await requestFork(tab, 'e1/0', d)
    expect(d.call).toHaveBeenCalledWith('session.fork', { session: 'S1', entry: 'e1/0', target })
    expect(d.open).toHaveBeenCalledWith({ file: '/s/b.jsonl', cwd: '/p' })
    expect(d.notify).toHaveBeenCalledWith('success', 'Forked from turn 1')
    expect(sessions.tabs[0].draft).toBe('keep me')
    expect(forking[tab.id]).toBeUndefined()
  })

  test('offers a hover action and /fork picker for a logical source', () => {
    const tab = logicalTab()
    const ctx = { item: tab.snapshot!.items[0], index: 0, session: tab.session, tab, readonly: false }
    expect(messageActions(ctx).some(a => a.id === 'fork')).toBe(true)
    expect(messageActions({ ...ctx, readonly: true }).some(a => a.id === 'fork')).toBe(false)
    expect(runCommand('/fork', tab)).toBe(true)
    expect(ui.layers.at(-1)?.props).toMatchObject({ tabId: tab.id, session: tab.session })
    closeLayer()
  })

  test('requests a logical fork and opens only its child by ID', async () => {
    const tab = logicalTab()
    const d = deps(async () => branch)
    await requestFork(tab, 'e1/0', d)
    expect(d.call).toHaveBeenCalledWith('session.fork', { session: 'S1', entry: 'e1/0', target })
    expect(d.open).toHaveBeenCalledWith({ logicalId: 'child', cwd: '/p' })
    expect(tab).toMatchObject({ logicalId: 'source', session: 'S1', draft: 'keep me' })
    tab.file = '/s/a.jsonl'
    const pi = deps(async () => forked)
    await requestFork(tab, 'e1/0', pi)
    expect(pi.call).toHaveBeenCalledWith('session.fork', { session: 'S1', entry: 'e1/0', target })
    expect(pi.open).toHaveBeenCalledWith({ file: forked.file, cwd: '/p' })
  })


  test('admits an advertised cold owner without guessing a backend from storage IDs', async () => {
    const tab = addTab({ file: '', logicalId: undefined })
    Object.assign(tab.snapshot!.meta, { phase: 'cold', bindingEpoch: undefined })
    const d = deps(async () => forked)
    await requestFork(tab, 'e1/0', d)
    expect(d.call).toHaveBeenCalledWith('session.fork', {
      session: 'S1', entry: 'e1/0', target: { phase: 'cold', bindingEpoch: 0 },
    })
    expect(d.open).toHaveBeenCalledWith({ file: forked.file, cwd: '/p' })
  })

  test('uses the advertised owner despite an unsent model pick and opens a logical child even when the source has a file', async () => {
    const tab = addTab({ logicalId: 'source', staged: { routeId: 'other' } }, true)
    const d = deps(async () => branch)
    await requestFork(tab, 'e1/0', d)
    expect(d.call).toHaveBeenCalledWith('session.fork', { session: 'S1', entry: 'e1/0', target })
    expect(d.open).toHaveBeenCalledWith({ logicalId: 'child', cwd: '/p' })
    expect(tab.staged).toEqual({ routeId: 'other' })
  })

  test('ignores revoked, read-only, missing and stale grants', async () => {
    const tab = addTab()
    const d = deps(async () => forked)
    const ctx = { item: tab.snapshot!.items[0], index: 0, session: tab.session, tab, readonly: false }
    for (const delta of [{ readOnly: true }, { readOnly: false, actions: undefined }]) {
      Object.assign(tab.snapshot!.meta, delta)
      expect(messageActions(ctx).some(a => a.id === 'fork')).toBe(false)
      expect(runCommand('/fork', tab)).toBe(false)
      await requestFork(tab, 'e1/0', d)
    }
    expect(d.call).not.toHaveBeenCalled()
    tab.snapshot!.meta.actions = { fork: true }
    const stale = deps(async () => {
      tab.snapshot!.meta.bindingEpoch = 8
      return forked
    })
    await requestFork(tab, 'e1/0', stale)
    expect(stale.open).not.toHaveBeenCalled()
  })

  test('lets the daemon resolve the latest Codex user item while busy', async () => {
    const tab = logicalTab()
    Object.assign(tab.snapshot!.meta, { busy: true, cwd: '/native' })
    const d = deps(async () => ({ ...branch, cwd: '/native', turn: 2 }))
    await requestFork(tab, 'e2/0', d)
    expect(d.call).toHaveBeenCalledTimes(1)
    expect(d.open).toHaveBeenCalledWith({ logicalId: 'child', cwd: '/native' })
  })

  test('never opens an unrelated, ambiguous or stale logical fork', async () => {
    const tab = logicalTab()
    Object.assign(tab.snapshot!.meta, { nativeId: 'original', cwd: '/p' })
    for (const fields of [
      { parentLogicalId: 'other' }, { logicalId: 'source' }, { logicalId: '' }, { logicalId: ' child' },
      { file: '/bad' }, { parentFile: '/bad' }, { nativeId: 'original' }, { nativeId: '' }, { nativeId: ' ' },
      { turn: 0 }, { turn: 1.5 }, { cwd: '' }, { cwd: '/other' },
    ]) {
      const d = deps(async () => ({ ...branch, ...fields }))
      await requestFork(tab, 'e1/0', d)
      expect(d.call).toHaveBeenCalledTimes(1)
      expect(d.open).not.toHaveBeenCalled()
      expect(d.notify).toHaveBeenCalledExactlyOnceWith('warning', 'Fork result unknown; not retried. Check the history list before trying again')
    }
    const stale = deps(async () => {
      tab.logicalId = 'other'
      return branch
    })
    await requestFork(tab, 'e1/0', stale)
    expect(stale.open).not.toHaveBeenCalled()
    expect(stale.notify).not.toHaveBeenCalled()
  })

  test('a reply for a closed or re-bound tab opens nothing', async () => {
    const tab = addTab()
    const d = deps(async () => {
      sessions.tabs[0].session = 'S2'
      return forked
    })
    await requestFork(tab, 'e1/0', d)
    expect(d.open).not.toHaveBeenCalled()
  })

  test('refuses drafts, unsaved sessions, the running turn and a second fork', async () => {
    const d = deps(async () => forked)
    await requestFork(addTab({ id: 'd', session: '', file: '' }), 'x', d)
    await requestFork(addTab({ id: 'u', file: '', snapshot: { revision: 1, meta: { busy: false } as never, items: [] } }), 'x', d)
    await requestFork(addTab({ id: 'b' }, true), 'e2/0', d)
    expect(d.call).not.toHaveBeenCalled()
    expect(d.notify.mock.calls.map((c) => (c as unknown[])[1])).toEqual([
      'A draft cannot be forked; send a message to create the session first',
      'This session is not saved yet and cannot be forked',
      'That turn is still running; fork it after the run ends',
    ])
    // An earlier turn of a running session can be forked.
    let release!: (v: SessionForked) => void
    const slow = deps(() => new Promise((r) => (release = r)))
    const running = sessions.tabs.find((t) => t.id === 'b')!
    const first = requestFork(running, 'e1/0', slow)
    await requestFork(running, 'e1/0', slow)
    expect(slow.call).toHaveBeenCalledTimes(1)
    release(forked)
    await first
    expect(slow.open).toHaveBeenCalledTimes(1)
  })

  test('explains every refusal and never retries an unknown outcome', async () => {
    language.value = 'zh'
    const tab = addTab()
    const cases: [MoguError, string, string][] = [
      [new MoguError('unavailable', '', { reason: 'fork_busy_turn' }), 'error', '该轮仍在运行，请等本轮结束后再分叉'],
      [new MoguError('unavailable', '', { reason: 'fork_incomplete_reply' }), 'error', '该轮的助手回复未完成，无法分叉'],
      [new MoguError('unavailable', '', { reason: 'fork_changed' }), 'error', '对话已变化，请重新选择要分叉的轮次'],
      [new MoguError('unavailable', '', { reason: 'fork_no_turn' }), 'error', '当前对话中找不到该轮'],
      [new MoguError('unavailable', 'disk full', { reason: 'fork_failed' }), 'error', '创建分支失败：读取或写入会话失败 · disk full'],
      [new MoguError('read_only', 'other session'), 'warning', '会话只读，暂时无法分叉 · other session'],

      [new MoguError('unavailable', 'lost', { reason: 'delivery_unknown' }), 'error', '分叉结果未知，未自动重试；请先查看历史列表再决定是否重试 · lost'],
      [new MoguError('unknown', 'lost'), 'error', '分叉结果未知，未自动重试；请先查看历史列表再决定是否重试 · lost'],
    ]
    for (const [err, level, text] of cases) {
      expect(failureText(err)).toEqual([level, text])
      const d = deps(() => Promise.reject(err))
      await requestFork(tab, 'e1/0', d)
      expect(d.call).toHaveBeenCalledTimes(1)
      expect(d.notify).toHaveBeenCalledWith(level, text)
      expect(d.open).not.toHaveBeenCalled()
    }
    language.value = 'en'
    expect(reasonText('fork_changed')).toBe('The conversation changed meanwhile; choose the turn again')
    for (const reason of ['logical_session_required', 'binding_changed', 'identity_pending', 'read_only']) {
      const text = reasonText(reason, `logical session unavailable: ${reason}`)
      expect(text).not.toContain('logical session')
      expect(text).not.toContain('Fork failed')
    }
    expect(reasonText('logical_session_required')).toContain('reopen it from the history list')
  })

  test('lists turns newest first with their replies', () => {
    expect(forkChoices([user('e1/0', 'one'), reply('a1', ''), reply('a1b', 'first'), user('e2/0', 'two')])).toEqual([
      { id: 'e2/0', text: 'two', reply: '', turn: 2 },
      { id: 'e1/0', text: 'one', reply: 'first', turn: 1 },
    ])
  })
})
