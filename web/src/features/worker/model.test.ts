import { afterEach, describe, expect, test } from 'vitest'
import type { Item } from '@/protocol/types'
import { language } from '@/lib/i18n'
import { activitySteps, formatDuration, overallStatus, runtimeLine, taskOutcome, thinkingSteps, workerView } from './model'
import { briefResult } from './brief'

afterEach(() => {
  language.value = 'en'
})

// The shape of tests/fake_rpc.py worker_task (kind=worker-ui details).
function task(index: number, status: string, extra: Record<string, unknown> = {}) {
  return {
    index,
    mode: 'implement',
    title: 'Task ' + index,
    objective: 'Task ' + index + ' objective',
    status,
    requestedPreset: 'normal',
    modelId: 'test/fixture-worker',
    sessionMode: 'fork',
    startedAt: 1000,
    usage: { input: 20, lastInput: 2400, output: 650, turns: 2 },
    activities: [
      { id: 'r', type: 'tool', status: 'completed', label: 'read', detail: 'worker.go' },
      { id: 'e', type: 'tool', status: 'running', label: 'edit', detail: 'cards.go' },
    ],
    transcript: { version: 1, id: 'T' + index },
    ...extra,
  }
}

function batch(tasks: unknown[], status = 'running', extra: Partial<Item> = {}): Item {
  return { id: 'w1', role: 'tool', toolName: 'worker', toolId: 'tool-1', details: { kind: 'worker-ui', batchId: 'fixture-batch', status, snapshotAt: 3000, tasks } as never, ...extra }
}

describe('worker view', () => {
  test('reads an authoritative batch', () => {
    const v = workerView(batch([task(0, 'running'), task(3, 'queued', { result: { status: 'failed', summary: 'nope' } })]))
    expect(v.authoritative).toBe(true)
    expect(v.batch).toBe('fixture-batch')
    expect(v.tasks.map((c) => [c.index, c.position, c.status, c.recorded])).toEqual([
      [0, 0, 'running', true],
      [3, 1, 'failed', true],
    ])
    expect(runtimeLine(v.tasks[0], v.now)).toBe('normal · 2 turns · ↑2k ↓650 · 2s')
    language.value = 'zh'
    expect(runtimeLine(v.tasks[0], v.now)).toBe('normal · 2 轮 · ↑2k ↓650 · 2s')
    expect(overallStatus(batch([task(0, 'running')]), v)).toBe('failed')
  })

  test('overall status', () => {
    const done = batch([task(0, 'completed'), task(1, 'completed')], 'completed')
    expect(overallStatus(done, workerView(done))).toBe('completed')
    const mixed = batch([task(0, 'completed'), task(1, 'queued')], '')
    expect(overallStatus(mixed, workerView(mixed))).toBe('queued')
    const failed = { ...done, error: true }
    expect(overallStatus(failed, workerView(failed))).toBe('failed')
  })

  test('reads an older batch from its arguments and JSON result', () => {
    const item: Item = {
      id: 'w2',
      role: 'tool',
      toolName: 'worker',
      arguments: { tasks: [{ mode: 'review', title: 'Check', objective: 'Check it' }] },
      text: JSON.stringify({ status: 'completed', results: [{ status: 'completed', summary: ['all good'], execution: { resolved_preset: 'deep', actual_model_id: 'm/x' } }] }),
      hasResult: true,
    }
    const v = workerView(item)
    expect(v.authoritative).toBe(false)
    expect(v.tasks[0]).toMatchObject({ mode: 'review', status: 'completed', preset: 'deep', model: 'm/x', recorded: false })
    expect(taskOutcome(v.tasks[0], false).summary).toEqual(['all good'])
    const text: Item = { id: 'w3', role: 'tool', toolName: 'worker', text: 'not json', hasResult: true }
    expect(workerView(text).text).toBe('not json')
  })

  test('activity and progress', () => {
    const c = workerView(batch([task(0, 'running', { toolCalls: 6, activities: [{ type: 'thinking', detail: '**Plan** first **Then** second' }, { type: 'tool', label: 'read', status: 'completed' }] })])).tasks[0]
    const steps = activitySteps(c)
    expect(steps.steps.map((s) => s.text)).toEqual(['Plan first', 'Then second', 'read'])
    expect(thinkingSteps('**Plan** first **Then** second')).toEqual(['Plan first', 'Then second'])
    expect(steps.total).toBe(8)
    expect(steps.hidden).toBe(5)
    const queued = workerView(batch([task(0, 'queued', { activities: [] })])).tasks[0]
    expect(taskOutcome(queued, false).progress).toEqual(['Waiting to run…'])
    expect(formatDuration(1000, 0, 125_000)).toBe('2m4s')
    expect(formatDuration(0, 5, 10)).toBe('')
  })

  test('brief result uses the report format and an allowlist', () => {
    language.value = 'en'
    const c = workerView(batch([task(0, 'completed', { result: { status: 'completed', summary: ['done it'], execution: { secret: 'x' }, taskId: 'id' } })])).tasks[0]
    const md = briefResult(c)
    expect(md).toContain('**Status:** completed')
    expect(md).toContain('- done it')
    expect(md).not.toContain('secret')
    expect(md).not.toContain('taskId')
  })
})
