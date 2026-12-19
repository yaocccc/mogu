import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, it, vi } from 'vitest'
import type { Patch, Snapshot } from '@/protocol/types'
import { applyPatch } from '@/protocol/apply'
import recorded from '../../tests/multi-backend/trace/mixed.json'
import { FakeSocket, flush, info } from './helpers'

type Trace = { initial: Snapshot; patches: Patch[]; final: Snapshot }
function inputTrace(): Trace {
  if (process.env.MOGU_EXPORT_CLIENT_TRACE !== '1') return recorded as Trace
  const dir = process.env.MOGU_E2E ?? ''
  if (!/^\/tmp\/mogu-e2e\.\w+$/.test(dir) || process.env.HOME !== join(dir, 'home')) throw Error('not a sandbox')
  return JSON.parse(readFileSync(join(dir, 'client-trace.json'), 'utf8'))
}
const trace = inputTrace()

it('replays the same target approval and native resume revisions as Go', () => {
  let s = trace.initial
  expect(s.meta.source).toBe('cx')
  for (const p of trace.patches) {
    const next = applyPatch(s, p)
    expect(next.ok).toBe(true)
    if (!next.ok) throw Error(next.reason)
    s = next.snapshot
    expect(s.meta.source).toBe('cx')
    expect(s.meta.logicalId).toBe(trace.initial.meta.logicalId)
    expect(s.meta.nativeId).toBe(trace.initial.meta.nativeId)
  }
  expect(s).toEqual(trace.final)
  expect(s.items.some(i => i.role === 'tool' && i.hasResult)).toBe(true)
  expect(s.meta.bindingEpoch).toBeGreaterThan(trace.initial.meta.bindingEpoch!)
})

it('drops a middle frame, subscribes once and ignores old buffered revisions and editor text', async () => {
  vi.resetModules()
  const conn = await import('@/stores/connection'), store = await import('@/stores/sessions')
  store.installSessionStore()
  const sock = new FakeSocket('ws://localhost:8765/ws')
  conn.setSocketFactory(() => sock)
  const features = ['logicalSessionsV1','modelRoutesV1']
  const ready = conn.connect({url:sock.url, credential:'mogu_dev_testcredential00000000', remember:false})
  sock.open(); sock.reply(sock.request('daemon.info')!.id!,info({features})); await flush()
  sock.reply(sock.request('client.enableFeatures')!.id!,{features}); await ready
  const h = trace.initial.meta.session
  const tab = store.openSession({session:h})!
  sock.reply(sock.request('session.subscribe')!.id!,trace.initial); await flush()
  store.setDraft(tab.id,'do not overwrite')
  const count = () => sock.methods().filter(m => m === 'session.subscribe').length
  const mid = Math.floor(trace.patches.length / 2)
  for (const p of trace.patches.slice(0,mid)) sock.event('session.patch',p)
  const previous = tab.snapshot
  for (const p of trace.patches.slice(mid+1)) sock.event('session.patch',p)
  expect(tab.snapshot).toBe(previous)
  expect(count()).toBe(2) // initial subscription + one repair for the entire suffix
  sock.reply(sock.request('session.subscribe')!.id!,trace.final); await flush()
  sock.event('session.editor',{session:h,text:'old writer text'})
  expect(store.activeTab.value!.id).toBe(tab.id)
  expect(tab.draft).toBe('do not overwrite')
  expect(tab.snapshot).toEqual(trace.final)
  expect(count()).toBe(2)
  expect(sock.methods()).not.toContain('session.submit')
  conn.disconnect()
})
