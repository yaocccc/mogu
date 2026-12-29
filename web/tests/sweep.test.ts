import { describe, expect, it } from 'vitest'
import { syncWorkingAnimations } from '@/lib/sweep'

describe('syncWorkingAnimations', () => {
  it('pins title sweeps and session spinners but not unrelated animations', () => {
    syncWorkingAnimations()
    const start = (name: string, className = '') => {
      const el = document.createElement('span')
      el.className = className
      const animations = [{ animationName: name, startTime: 1234 }, { animationName: 'mg-pulse', startTime: 1234 }]
      el.getAnimations = () => animations as unknown as Animation[]
      document.body.append(el)
      el.dispatchEvent(Object.assign(new Event('animationstart', { bubbles: true }), { animationName: name }))
      return animations.map((a) => a.startTime)
    }
    expect(start('mg-sweep')).toEqual([0, 1234])
    expect(start('spin', 'mg-session-spinner')).toEqual([0, 1234])
    expect(start('spin')).toEqual([1234, 1234])
    expect(start('mg-pulse')).toEqual([1234, 1234])
  })
})
