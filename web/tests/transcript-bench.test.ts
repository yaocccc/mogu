// From web/: MOGU_BENCH=1 npm test -- transcript-bench --reporter=verbose
import { it, expect } from 'vitest'
import { layoutTranscript } from '@/features/transcript/TranscriptView.vue'
import type { Item } from '@/protocol/types'

const options = { thinking: true, itemBase: 100 }
for (const history of [false, true]) {
  const items: Item[] = Array.from({ length: history ? 20000 : 5000 }, (_, i) => {
    const id = String(i)
    if (history && i % 2 === 0) return { id, role: 'user', text: id }
    if (!history && i % 2 === 0) return { id, role: 'tool', toolName: 'read', hasResult: true }
    return { id, role: 'assistant', thinking: 'plan', text: id }
  })
  let layout = layoutTranscript(items, undefined, options)
  let tick = 0
  it(history ? '10k user/assistant pairs' : 'single turn: 2500 tool/thinking/reply triples', () => {
    function update() {
      items[items.length - 1] = { ...items[items.length - 1], text: 'stream ' + tick++ }
      layout = layoutTranscript(items, layout, options)
    }
    update()
    if (process.env.MOGU_BENCH) {
      const samples = []
      for (let i = -3; i < 15; i++) {
        const start = performance.now()
        for (let n = 0; n < 100; n++) update()
        if (i >= 0) samples.push((performance.now() - start) * 10)
      }
      console.log(samples.sort((a, b) => a - b)[7].toFixed(2), 'µs/update (median)')
    }
    const last = layout.blocks.at(-1)
    expect(last?.kind === 'turn' && last.items.at(-1)).toBe(items.at(-1))
  }, 30000)
}
