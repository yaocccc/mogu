import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { storageKey } from '@/lib/storage'
import { Methods } from '@/protocol/types'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import { bootTestPage, flush, items, snapshot } from './helpers'

const URL = 'ws://127.0.0.1:8765/ws'

// These tests keep two independent page module graphs alive simultaneously
// to verify cross-tab localStorage/sessionStorage coordination.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

async function isolatedSetup(keepStorage = false) {
  const { connection, sessions: store, sockets, sock, pending, reply, fail } = await bootTestPage({}, { keepStorage, isolated: true })
  if (!keepStorage && !store.activeTab.value) store.newDraft()
  return { connection, store, sockets, sock, reply, fail, pending }
}

async function viewIsolated(env: Awaited<ReturnType<typeof isolatedSetup>>, handle: string, over: Record<string, unknown> = {}) {
  const logicalId = 'logical-' + handle
  const tab = env.store.openSession({ session: handle, logicalId })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, items('x'), { logicalId, file: '/s/' + handle + '.jsonl', ...over }))
  return env.store.getTab(tab.id)!
}

describe('simultaneous multi-page coordination', () => {
  const key = storageKey('daemon', URL, 'views:v3')

  it('keeps another page’s new drafts when an untouched page disconnects', async () => {
    const a = await isolatedSetup()
    sessionStorage.clear()
    const b = await isolatedSetup(true)
    const session = await viewIsolated(a, 'shared')
    session.draft = 'session draft'
    await vi.advanceTimersByTimeAsync(300)
    a.connection.disconnect()
    b.connection.disconnect()
    const reloaded = await isolatedSetup(true)
    expect(reloaded.store.openSession({ logicalId: session.logicalId })!.draft).toBe('session draft')
  })

  it('merges independent session draft edits without restoring a cleared draft or a stale copy', async () => {
    const a = await isolatedSetup()
    const session = await viewIsolated(a, 'shared')
    session.draft = 'old'
    await vi.advanceTimersByTimeAsync(300)
    sessionStorage.clear()
    const b = await isolatedSetup(true)
    session.draft = 'revised'
    await vi.advanceTimersByTimeAsync(300)
    b.connection.disconnect()
    const saved = JSON.parse(localStorage.getItem(key)!)
    expect(saved.drafts[`logical:${session.logicalId}`].draft).toBe('revised')
    a.connection.disconnect()
    const page = await isolatedSetup(true)
    expect(page.store.openSession({ logicalId: session.logicalId })!.draft).toBe('revised')
  })

  it.each(['file', 'logical', 'quota'])('permanently deletes another page’s saved session draft by %s', async mode => {
    const a = await isolatedSetup()
    sessionStorage.clear()
    const b = await isolatedSetup(true)
    const target = { session: 's', file: '/s/shared.jsonl', logicalId: 'L' }
    const kept = { session: 's2', file: '/s/other.jsonl', logicalId: 'L2' }
    if (mode === 'file') {
      a.store.openSession(target)
      await a.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    }
    const tab = b.store.openSession(target)!
    await b.reply(Methods.SessionSubscribe, snapshot('s', 1, [], target))
    const other = b.store.openSession(kept)!
    await b.reply(Methods.SessionSubscribe, snapshot('s2', 1, [], kept))
    tab.draft = 'delete only this'
    other.draft = 'keep another session'
    await vi.advanceTimersByTimeAsync(300)
    const storage = window.localStorage
    expect(storage.getItem(key)).toContain('delete only this')
    const deny = vi.spyOn(window, 'localStorage', 'get')
    if (mode === 'quota') deny.mockReturnValue(Object.create(storage, {
      setItem: { value() { throw new DOMException('full', 'QuotaExceededError') } },
    }))
    try {
      a.store.forgetSession(mode === 'file' ? { file: target.file } : { logicalId: target.logicalId })
      if (mode === 'quota') expect(storage.getItem(key)).toContain('delete only this')
      else expect(storage.getItem(key)).not.toContain('delete only this')
    } finally { deny.mockRestore() }
    a.connection.disconnect()
    b.connection.disconnect()
    expect(storage.getItem(key)).not.toContain('delete only this')
    expect(storage.getItem(key)).toContain('keep another session')
  })

  it('applies only local membership changes across two pages, including during validation', async () => {
    const activeKey = storageKey('daemon', URL, 'active')
    const sum = (file: string, over: Partial<SessionSummary> = {}): SessionSummary => ({ file, nativeId: 'n' + file, cwd: '/p', modified: 1, ...over })
    const row = (id: string, modified = 0) => sum('/private/' + id, { logicalId: id, name: 'title ' + id, modified })
    const run = (id: string, modified: number, status: SessionInfo['status'] = 'working'): SessionInfo => ({
      session: 'handle-' + id, name: '', title: '', phase: 'live', status, ...row(id, modified),
    })
    const read = () => JSON.parse(localStorage.getItem(activeKey) ?? '[]')

    const a = await bootTestPage({}, { live: [run('first', 1), run('second', 2)], isolated: true })
    const b = await bootTestPage({}, { keepStorage: true, isolated: true })
    a.sessions.closeSession(a.sessions.tabByLogicalId('first')!.id)
    a.sessions.openSession(row('third', 3))
    await flush()
    await b.reply(Methods.SessionsList, { sessions: [row('first'), row('second')] })
    expect(b.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['second'])
    b.sessions.openSession(row('fourth', 4))
    await flush()
    expect(read().map((r: { logicalId: string }) => r.logicalId)).toEqual(['fourth', 'third', 'second'])
    b.sessions.closeSession(b.sessions.tabByLogicalId('second')!.id)
    a.sessions.openSession(row('fifth', 5))
    await flush()
    expect(read().map((r: { logicalId: string }) => r.logicalId)).toEqual(['fifth', 'fourth', 'third'])
  })
})
