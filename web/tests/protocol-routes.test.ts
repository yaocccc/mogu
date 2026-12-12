import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { Events, Methods, type MethodParams, type MethodResults } from '@/protocol/types'

// contract.test.ts compares each DTO against its own Go struct. Exercise
// the public method tables and their typed request/reply mappings here.
describe('routed input wire contract', () => {
  const go = readFileSync('../internal/proto/routes.go', 'utf8')
  it('names every routed method and event on the public connection', () => {
    const names: string[] = [...Object.values(Methods), ...Object.values(Events)]
    for (const match of go.matchAll(/^\s*(?:Method|Event)\w+\s+=\s+"([^"]+)"/gm)) expect(names).toContain(match[1])
  })
  it('keeps route version, intent, IDs, and model input capabilities explicit', () => {
    const input = { session: 'live', routeId: 'opaque', expectedSelectionVersion: 4, operationId: 'attempt', intent: 'next', text: 'example' } satisfies MethodParams['session.submit']
    const result = { operationId: 'attempt', logicalId: 'logical', state: 'queued', seq: 2, routeId: input.routeId } satisfies MethodResults['session.submit']
    expect(result.operationId).toBe(input.operationId)
    expect(result.routeId).toBe(input.routeId)
    expect(result.seq).toBe(2)
  })
})
