import { describe, expect, it } from 'vitest'
import { countByKind } from '@/lib/format'
import { syncSweeps } from '@/lib/sweep'

describe('countByKind', () => {
  it('counts kinds in first-seen order and gives up when one is missing', () => {
    expect(countByKind(['executor', 'executor'])).toBe('2 executor')
    expect(countByKind(['scout', 'executor', 'scout'])).toBe('2 scout, 1 executor')
    expect(countByKind(['scout', ''])).toBe('')
    expect(countByKind([])).toBe('')
  })
})

describe('syncSweeps', () => {
  it('pins every sweep, and only sweeps, to the timeline origin', () => {
    syncSweeps()
    const start = (name: string) => {
      const el = document.createElement('span')
      const animations = [{ animationName: 'mg-sweep', startTime: 1234 }, { animationName: 'mg-pulse', startTime: 1234 }]
      el.getAnimations = () => animations as unknown as Animation[]
      document.body.append(el)
      el.dispatchEvent(Object.assign(new Event('animationstart', { bubbles: true }), { animationName: name }))
      return animations.map((a) => a.startTime)
    }
    expect(start('mg-sweep')).toEqual([0, 1234])
    expect(start('mg-pulse')).toEqual([1234, 1234])
  })
})
