// @vitest-environment jsdom
// jsdom: reports are Markdown and go through DOMPurify (see tests/markdown.test.ts).
//
// Samples follow what Pi and the worker extension actually record (read-only
// checks of their sources):
// - codemode details.calls[]: {id, name, args, status: running|ok|error|
//   cancelled, durationMs?, error?}; args is compact JSON cut to 200
//   characters (pi-coding-agent dist/extensions/codemode/tool.d.ts and
//   execute.js previewArgs / ARGS_PREVIEW_CHARS = 200).
// - the item text: "Script completed\nWall time N seconds\nOutput:\n" then the
//   output; several text() items start with "==> text N/M <==" (execute.js).
// - worker() returns JSON.stringify of {batchId, status, result: {status,
//   results}} when finished, or {batchId, status, finished: false, tasks:
//   [{taskId, status}], result: null, next_action} while running
//   (extensions/worker/index.ts batchResponse); results are data.ts
//   modelVisibleResult objects.
import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import { language } from '@/lib/i18n'
import { MAX_SCAN, asBatch, findWorkerResults, pairResults, scriptOutput, workerCalls } from './codemode'
import { fromPlain } from './json'
import CodemodeWorkers from './CodemodeWorkers.vue'

beforeEach(() => {
  language.value = 'en'
})

const finished = {
  batchId: 'b-1',
  status: 'completed',
  result: {
    status: 'completed',
    results: [
      {
        status: 'completed',
        summary: ['Did A <img src=x onerror=alert(1)>'],
        validation: [{ command: 'npm test', result: 'passed', details: '12 tests' }],
        risks: ['Not tried on Safari'],
        execution: { actual_model_id: 'model-x', resolved_preset: 'deep', usage: { turns: 3 } },
      },
      { status: 'blocked', summary: ['Needs a decision'], failure: { category: 'worker_blocked', reason: 'no access' } },
    ],
  },
}
const running = {
  batchId: 'b-2',
  status: 'running',
  finished: false,
  tasks: [{ taskId: 't1', status: 'running' }],
  result: null,
  next_action: 'Call worker({batchId}) to await completion, or worker({batchId, cancel:true}) to cancel and clean up.',
}
const header = (s: string) => 'Script completed\nWall time 12.5 seconds\nOutput:\n' + s

function args(tasks: object[]): string {
  return JSON.stringify({ tasks })
}

describe('worker() results in codemode output', () => {
  it('reads the finished and running batch shapes', () => {
    const a = asBatch(fromPlain(finished))!
    expect(a.batchId).toBe('b-1')
    expect(a.status).toBe('completed')
    expect(a.tasks.map((t) => t.status)).toEqual(['completed', 'blocked'])
    expect(a.tasks[0].execution).toBe('model-x · deep · 3 turns')
    expect(a.tasks[0].markdown).toContain('## Summary')
    expect(a.tasks[0].markdown).toContain('## Verification')
    expect(a.tasks[0].markdown).not.toContain('actual_model_id')
    const r = asBatch(fromPlain(running))!
    expect(r.status).toBe('running')
    expect(r.note).toContain('await completion')
    expect(r.tasks).toHaveLength(1)
    expect(asBatch(fromPlain({ foo: 1 }))).toBeNull()
    expect(asBatch(fromPlain({ status: 'ok' }))).toBeNull()
    expect(asBatch(fromPlain([{ status: 'completed', summary: ['x'] }]))!.tasks).toHaveLength(1)
  })

  it('finds results printed whole, inside text() items or as parsed parts', () => {
    const out = scriptOutput(
      header(
        '==> text 1/3 <==\n' +
          JSON.stringify(finished) +
          '\n==> text 2/3 <==\nnot json {oops\n==> text 3/3 <==\nnote: ' +
          JSON.stringify({ status: 'completed', summary: ['Picked fields'], acceptance: [] }) +
          ' trailing',
      ),
    )
    const { results, skipped } = findWorkerResults(out)
    expect(skipped).toBe(false)
    expect(results.map((r) => r.batchId || r.tasks[0].status)).toEqual(['b-1', 'completed'])
    // Nested results of a batch are not found twice.
    expect(results).toHaveLength(2)
  })

  it('does not scan very large outputs', () => {
    expect(findWorkerResults('x'.repeat(MAX_SCAN + 1))).toEqual({ results: [], skipped: true })
  })

  it('reads calls, whole and cut, and pairs them with results', () => {
    const cut = '{"tasks":[{"mode":"executor","title":"First","objective":"Do the first thing"},{"mode":"review","title":"Sec' + '…'
    const calls = workerCalls({
      calls: [
        { id: 'c/1', name: 'read', args: '{"path":"x"}', status: 'ok' },
        { id: 'c/2', name: 'worker', args: args([{ mode: 'executor', title: 'A', objective: 'Do A', allowedPaths: ['src/**'] }]), status: 'ok', durationMs: 900 },
        { id: 'c/3', name: 'worker', args: cut, status: 'ok' },
        { id: 'c/4', name: 'worker', args: '{"batchId":"b-1"}', status: 'ok' },
      ],
    })
    expect(calls.map((c) => c.position)).toEqual([1, 2, 3])
    expect(calls[0].cut).toBe(false)
    expect(calls[0].contracts[0].fields.map((f) => f.key)).toEqual(['title', 'objective', 'mode', 'allowedPaths'])
    expect(calls[1].cut).toBe(true)
    expect(calls[1].contracts.map((k) => k.fields.find((f) => f.key === 'title'))).toHaveLength(2)
    expect(calls[2].batchId).toBe('b-1')
    // b-1 goes to its continue call; the two others stay apart (2 calls, 1 result).
    const left = pairResults(calls, [asBatch(fromPlain(finished))!, asBatch(fromPlain(running))!])
    expect(calls[2].result?.batchId).toBe('b-1')
    expect(calls[0].result).toBeNull()
    expect(left.map((r) => r.batchId)).toEqual(['b-2'])
    // As many results as calls: paired in order.
    const two = workerCalls({ calls: [{ name: 'worker', args: '{"tasks":[]}', status: 'ok' }, { name: 'worker', args: '{"tasks":[]}', status: 'ok' }] })
    expect(pairResults(two, [asBatch(fromPlain(running))!, asBatch(fromPlain(finished))!])).toEqual([])
    expect(two.map((c) => c.result?.batchId)).toEqual(['b-2', 'b-1'])
  })
})

describe('codemode details page: worker calls', () => {
  function page(item: Item) {
    return mount(CodemodeWorkers, { props: { item, tab: null, session: '', readonly: true }, attachTo: document.body })
  }

  it('formats the contract and the report, and shows the raw text on demand', async () => {
    const item: Item = {
      id: 'cm1',
      role: 'tool',
      toolName: 'codemode',
      details: { calls: [{ name: 'worker', args: args([{ mode: 'executor', title: 'Port A', objective: 'Port the A module' }, { mode: 'review', title: 'Check B', objective: 'Check B' }]), status: 'ok', durationMs: 61000 }] },
      text: header(JSON.stringify(finished)),
      hasResult: true,
    }
    const w = page(item)
    const call = w.find('[data-testid="codemode-worker"]')
    expect(call.text()).toContain('1 executor, 1 review')
    expect(call.text()).toContain('61.0s')
    expect(w.findAll('[data-testid="worker-contract"]')).toHaveLength(2)
    const reports = w.findAll('[data-testid="worker-task-report"]')
    expect(reports.map((r) => r.attributes('data-status'))).toEqual(['completed', 'blocked'])
    expect(reports[0].text()).toContain('Port A')
    expect(reports[1].text()).toContain('Check B')
    // Several tasks: reports start folded.
    expect(w.text()).not.toContain('Did A')
    await reports[0].find('button').trigger('click')
    const md = w.find('[data-testid="worker-task-report"] .md')
    expect(md.text()).toContain('Did A')
    expect(md.text()).toContain('npm test')
    expect(w.element.querySelector('img')).toBeNull()
    await w.find('[data-testid="worker-raw"]').trigger('click')
    const raw = w.find('[data-testid="worker-raw-view"]').text()
    expect(raw).toContain('"title": "Port A"')
    expect(raw).toContain('"batchId": "b-1"')
    w.unmount()
  })

  it('says when the arguments were cut or the output has no result', () => {
    const item: Item = {
      id: 'cm2',
      role: 'tool',
      toolName: 'codemode',
      details: { calls: [{ name: 'worker', args: '{"tasks":[{"mode":"executor","title":"Long","objective":"' + 'x'.repeat(170) + '…', status: 'ok' }] },
      text: header('done, nothing printed'),
      hasResult: true,
    }
    const w = page(item)
    expect(w.find('[data-testid="worker-args-cut"]').exists()).toBe(true)
    expect(w.text()).toContain('≥1 tasks')
    expect(w.find('[data-testid="worker-no-result"]').exists()).toBe(true)
    w.unmount()
  })

  it('shows nothing for scripts without worker calls', () => {
    const w = page({ id: 'cm3', role: 'tool', toolName: 'codemode', details: { calls: [{ name: 'read', args: '{}', status: 'ok' }] }, text: header(JSON.stringify(finished)) })
    expect(w.find('[data-testid="codemode-workers"]').exists()).toBe(false)
    w.unmount()
  })
})
