// @vitest-environment node
import { expect, it } from 'vitest'
import { timeOf, workingText } from '@/lib/working'

it('shows only known call counts without losing other metrics', () => {
  const started = '2026-01-01T00:00:00Z'
  const ended = '2026-01-01T00:00:03Z'
  for (const [turn, prefix] of ['', '1 turn · ', '2 turns · '].entries()) {
    const w = { active: false, present: true, started, ended, turn, input: 8, output: 12 }
    expect(workingText(w, timeOf(ended), true)).toBe(prefix + '↑8 ↓12 · 4.0 TPS · 3s')
  }
})
