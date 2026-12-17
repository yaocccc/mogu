import { describe, expect, it } from 'vitest'
import { syncSweeps } from '@/lib/sweep'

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
