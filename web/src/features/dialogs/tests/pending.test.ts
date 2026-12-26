// @vitest-environment node
import { describe, expect, it } from 'vitest'
import type { Dialog } from '@/protocol/types'
import { deadline, dialogKey, expired, forgetAnswered, fractionLeft, pendingDialogs, secondsLeft } from '../pending'

const d = (id: string, created: number, timeoutMs?: number): Dialog => ({ id, method: 'confirm', created, timeoutMs })

describe('pending dialogs', () => {
  it('shows the oldest first and skips answered and expired ones', () => {
    const list = [d('b', 200), d('a', 100), d('c', 100), d('late', 50, 1000)]
    expect(pendingDialogs('s', list, new Set(), 900).map((x) => x.id)).toEqual(['late', 'a', 'c', 'b'])
    expect(pendingDialogs('s', list, new Set(), 1050).map((x) => x.id)).toEqual(['a', 'c', 'b'])
    expect(pendingDialogs('s', list, new Set([dialogKey('s', 'a')]), 1050).map((x) => x.id)).toEqual(['c', 'b'])
    // An answer in another session does not hide a dialog with the same id.
    expect(pendingDialogs('s', list, new Set([dialogKey('t', 'a')]), 1050)[0].id).toBe('a')
    expect(pendingDialogs('', list, new Set(), 0)).toEqual([])
    expect(pendingDialogs('s', undefined, new Set(), 0)).toEqual([])
  })

  it('counts down on the daemon clock', () => {
    const x = d('x', 10_000, 3000)
    expect(deadline(x)).toBe(13_000)
    expect(deadline(d('y', 10_000))).toBe(0)
    expect(secondsLeft(x, 10_000)).toBe(3)
    expect(secondsLeft(x, 9_900)).toBe(3) // a lagging clock never shows more than the limit
    expect(secondsLeft(x, 10_001)).toBe(3)
    expect(secondsLeft(x, 11_000)).toBe(2)
    expect(secondsLeft(x, 12_999)).toBe(1)
    expect(secondsLeft(x, 20_000)).toBe(0)
    expect(secondsLeft(d('y', 10_000), 0)).toBeNull()
    expect(fractionLeft(x, 11_500)).toBeCloseTo(0.5)
    expect(expired(x, 12_999)).toBe(false)
    expect(expired(x, 13_000)).toBe(true)
  })

  it('forgets answers the daemon no longer lists', () => {
    const answered = new Set([dialogKey('s', 'a'), dialogKey('s', 'b'), dialogKey('t', 'a')])
    expect(forgetAnswered(answered, 's', [d('a', 1), d('b', 2)])).toBeNull() // unchanged
    const next = forgetAnswered(answered, 's', [d('b', 2)])!
    expect([...next].sort()).toEqual([dialogKey('s', 'b'), dialogKey('t', 'a')].sort())
    expect([...forgetAnswered(answered, 's', [])!]).toEqual([dialogKey('t', 'a')])
  })
})
