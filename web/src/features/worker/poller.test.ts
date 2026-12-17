import { afterEach, describe, expect, test } from 'vitest'
import { MoguError, LocalCodes } from '@/protocol/errors'
import type { WorkerTranscript, WorkerTranscriptParams } from '@/protocol/types'
import { language } from '@/lib/i18n'
import { NESTED, NOT_LISTED, OLD_DAEMON, STALE, TranscriptPoller, incompleteNote, modelTitle, reasonText, statusText } from './poller'

afterEach(() => {
  language.value = 'en'
})

/** A poller with a manual clock and manually answered requests. */
function harness(id = '') {
  const calls: { params: WorkerTranscriptParams; resolve: (v: WorkerTranscript) => void; reject: (e: unknown) => void }[] = []
  const timers: (() => void)[] = []
  const p = new TranscriptPoller({
    session: 'S1',
    id,
    toolId: 'tool-1',
    task: 2,
    call: (params) => new Promise((resolve, reject) => calls.push({ params, resolve, reject })),
    schedule: (fn) => {
      timers.push(fn)
      return () => {
        const i = timers.indexOf(fn)
        if (i >= 0) timers.splice(i, 1)
      }
    },
  })
  const tick = () => timers.splice(0).forEach((fn) => fn())
  const flush = () => new Promise((r) => setTimeout(r, 0))
  return { p, calls, timers, tick, flush }
}

const item = (id: string, text: string) => ({ id, role: 'assistant', text })

describe('polling', () => {
  test('reads, polls with the revision, keeps items when unchanged and stops at the end', async () => {
    const { p, calls, timers, tick, flush } = harness()
    p.start()
    expect(calls).toHaveLength(1)
    expect(calls[0].params).toEqual({ session: 'S1', toolId: 'tool-1', task: 2, revision: 0 })
    calls[0].resolve({ id: 'x', revision: 3, items: [item('a', 'one')], busy: true, ended: false, model: 'test/fixture-worker' })
    await flush()
    expect(p.state.loaded).toBe(true)
    expect(p.state.items.map((i) => i.text)).toEqual(['one'])
    expect(timers).toHaveLength(1)
    tick()
    expect(calls[1].params).toEqual({ session: 'S1', id: 'x', revision: 3 })
    calls[1].resolve({ id: 'x', revision: 3, unchanged: true, busy: false, ended: false })
    await flush()
    expect(p.state.items.map((i) => i.text)).toEqual(['one'])
    expect(p.state.busy).toBe(false)
    tick()
    calls[2].resolve({ id: 'x', revision: 3, unchanged: true, busy: false, ended: true })
    await flush()
    expect(p.state.ended).toBe(true)
    expect(p.done).toBe(true)
    expect(timers).toHaveLength(0)
    expect(p.state.items).toHaveLength(1)
  })

  test('rejects an unidentified reply for a pinned recording', async () => {
    const { p, calls, timers, flush } = harness('A')
    p.start()
    expect(calls[0].params).toEqual({ session: 'S1', id: 'A', revision: 0 })
    calls[0].resolve({ id: '', revision: 1, items: [item('a', 'wrong')], busy: false, ended: true })
    await flush()
    expect(p.state.fallback).toBe(STALE)
    expect(p.state.items).toEqual([])
    expect(timers).toHaveLength(0)
  })

  test.each([false, true])('checks the recording before applying a reply (unchanged: %s)', async (unchanged) => {
    const { p, calls, timers, tick, flush } = harness('A')
    p.start()
    calls[0].resolve({ id: 'A', revision: 4, items: [item('a', 'kept')], busy: true, ended: false })
    await flush()
    tick()
    calls[1].resolve({ id: 'B', revision: 5, unchanged, items: [item('b', 'wrong')], busy: false, ended: true })
    await flush()
    expect(p.state).toMatchObject({ id: 'A', revision: 4, reason: STALE, failed: true, ended: false })
    expect(p.state.items.map(i => i.text)).toEqual(['kept'])
    expect(timers).toHaveLength(0)
  })

  test('drops replies after a stop or a newer request', async () => {
    const { p, calls, flush } = harness()
    p.start()
    p.stop()
    calls[0].resolve({ id: 'x', revision: 9, items: [item('late', 'late')], busy: true, ended: false })
    await flush()
    expect(p.state.loaded).toBe(false)
    p.start()
    expect(calls).toHaveLength(2)
    calls[1].resolve({ id: 'x', revision: 1, items: [item('a', 'fresh')], busy: true, ended: false })
    await flush()
    expect(p.state.items[0].text).toBe('fresh')
    // A failure of the stopped request does not fall back either.
    p.stop()
    p.start()
    calls[2].reject(new MoguError('unavailable', 'gone', { reason: 'missing' }))
    await flush()
    expect(p.state.fallback).toBe('')
    expect(p.state.failed).toBe(true)
  })

  test('maps failures to the brief page', async () => {
    const cases: [MoguError, string][] = [
      ...['not_live', 'unsupported', 'not_recorded', 'missing', 'denied', 'invalid', 'failed'].map((r) => [new MoguError('unavailable', '', { reason: r }), r] as [MoguError, string]),
      [new MoguError('unavailable', ''), 'failed'],
      [new MoguError('unknown_method', 'no'), OLD_DAEMON],
      [new MoguError('not_found', 'no'), NOT_LISTED],
      [new MoguError('bad_request', 'no'), 'failed'],
    ]
    for (const [err, reason] of cases) {
      const { p, calls, timers, flush } = harness()
      p.start()
      calls[0].reject(err)
      await flush()
      expect(p.state.fallback).toBe(reason)
      expect(p.done).toBe(true)
      expect(timers).toHaveLength(0)
    }
  })

  test('keeps what was read when a later read fails', async () => {
    const { p, calls, tick, flush } = harness()
    p.start()
    calls[0].resolve({ id: 'x', revision: 1, items: [item('a', 'kept')], busy: true, ended: false })
    await flush()
    tick()
    calls[1].reject(new MoguError('unavailable', 'x', { reason: 'missing' }))
    await flush()
    expect(p.state.fallback).toBe('')
    expect(p.state.failed && p.state.incomplete).toBe(true)
    expect(p.state.items[0].text).toBe('kept')
    expect(incompleteNote(p.state)).toContain('keeping what was read')
  })

  test('pauses without falling back when offline or the reply was lost', async () => {
    for (const err of [new MoguError(LocalCodes.NotConnected, '', { local: true }), new MoguError('unknown', 'lost')]) {
      const { p, calls, flush } = harness()
      p.start()
      calls[0].reject(err)
      await flush()
      expect(p.state.fallback).toBe('')
      expect(p.state.paused).toBe(true)
      p.start()
      expect(calls).toHaveLength(2)
    }
  })

  test('a fallback is final', () => {
    const { p, calls } = harness()
    p.fallBack(NESTED)
    p.start()
    expect(calls).toHaveLength(0)
  })

  test('retries a local read timeout on the same connection and revision', async () => {
    const { p, calls, timers, tick, flush } = harness('A')
    p.start()
    calls[0].resolve({ id: 'A', revision: 3, items: [item('a','partial')], busy: true, ended: false })
    await flush()
    tick()
    calls[1].reject(new MoguError('unknown', 'deadline exceeded', {local:true}))
    await flush()
    expect(p.state.items[0].text).toBe('partial')
    expect(timers).toHaveLength(1)
    tick()
    expect(calls[2].params).toEqual({session:'S1',id:'A',revision:3})
    calls[2].resolve({id:'A',revision:4,items:[item('a','final')],busy:false,ended:true})
    await flush()
    expect(p.state.items[0].text).toBe('final')
    expect(timers).toHaveLength(0)
  })
})

describe('texts', () => {
  test('status line and reasons follow the language', () => {
    const { p } = harness()
    const s = p.state
    expect(statusText(s)).toBe('Reading…')
    Object.assign(s, { loaded: true, model: 'test/fixture-worker' })
    expect(statusText(s)).toBe('Live · read-only · fixture-worker')
    Object.assign(s, { ended: true, status: 'completed' })
    language.value = 'zh'
    expect(statusText(s)).toBe('只读 · completed · fixture-worker')
    Object.assign(s, { incomplete: true })
    expect(statusText(s)).toBe('记录不完整 · 只读 · fixture-worker')
    expect(reasonText('missing')).toBe('记录文件不存在或已清理')
    expect(reasonText('whatever')).toBe('会话记录读取失败')
    expect(modelTitle('a/b/c')).toBe('b/c')
    expect(modelTitle('plain')).toBe('plain')
  })
})
