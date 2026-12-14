import { describe, expect, it } from 'vitest'
import { defineComponent, h, provide, reactive } from 'vue'
import { mount } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import { language } from '@/lib/i18n'
import { toolRowKey } from '@/ui/ToolFrame.vue'
import WorkerCard from './WorkerCard.vue'
import WorkerBatchReport from './WorkerBatchReport.vue'

const item = (running: boolean): Item => ({
  id: 'wk1',
  role: 'tool',
  toolName: 'worker',
  running,
  hasResult: !running,
  arguments: { tasks: [{ mode: 'executor', title: 'Port cards', objective: 'o' }] },
  details: {
    kind: 'worker-ui',
    batchId: 'fixture-batch',
    status: running ? 'running' : 'completed',
    tasks: [
      {
        index: 0,
        mode: 'executor',
        title: 'Port cards',
        status: running ? 'running' : 'completed',
        usage: { turns: 2, lastInput: 2400, output: 650 },
        activities: [{ type: 'tool', label: 'edit', detail: 'cards.go', status: 'running' }],
        result: running ? undefined : { status: 'completed', summary: ['Cards ported\nsecond line'] },
      },
    ],
  },
})

function host(it: Item, auto: Set<string>, scope = 'tab|') {
  return defineComponent({
    setup() {
      provide('mogu:tool-fold', { auto: (id: string) => auto.has(id), scope })
      return () => h(WorkerCard, { item: it, tab: null, session: 'h', readonly: false })
    },
  })
}

describe('Worker card', () => {
  it('is one line when folded, and one line per task when open', async () => {
    language.value = 'en'
    const auto = reactive(new Set<string>())
    const w = mount(host(item(false), auto))
    expect(w.find('[data-testid="worker-card"]').attributes('data-open')).toBe('false')
    expect(w.find('[data-testid="worker-task"]').exists()).toBe(false)
    expect(w.text()).toContain('1 executor · ') // named by mode, not "1 tasks"
    // Like codemode: the shared frame, with the short batch id and no View button.
    expect(w.get('[data-testid="worker-toggle"]').text()).toContain('batch fixture-')
    expect(w.get('[data-testid="worker-toggle"]').text()).not.toContain('fixture-batch')
    expect(w.find('[data-testid="tool-view"]').exists()).toBe(false)
    await w.find('[data-testid="worker-toggle"]').trigger('click')
    expect(w.get('[data-testid="worker-body"]').classes()).toEqual(expect.arrayContaining(['border-t', 'bg-code', 'text-left']))
    expect(w.get('[data-testid="worker-tasks"]').classes()).toContain('px-3')
    const row = w.find('[data-testid="worker-tasks"] [data-testid="worker-task"]')
    expect(row.text()).toContain('Port cards')
    expect(w.find('[data-testid="worker-task-line"]').text()).toBe('Cards ported second line')
  })

  it('uses group metadata and pins opened tasks until folded', async () => {
    const pins: boolean[] = []
    const w = mount(WorkerCard, {
      props: { item: item(false), tab: null, session: 'group-child', readonly: true },
      global: { provide: { [toolRowKey]: { grouped: true, meta: '≈1.8k', pin: (open: boolean) => pins.push(open) } } },
    })
    const toggle = w.get('[data-testid="worker-toggle"]')
    expect(w.get('[data-testid="tool-head"]').text()).toContain('≈1.8k')
    await toggle.trigger('click')
    expect(w.get('[data-testid="worker-task"]').text()).toContain('Port cards')
    await toggle.trigger('click')
    expect(pins).toEqual([true, false])
  })

  it('lists every task under the header, each opening on its own', async () => {
    language.value = 'en'
    const it6 = { ...item(false), id: 'wk6' }
    const d = it6.details as { tasks: Record<string, unknown>[] }
    d.tasks = Array.from({ length: 6 }, (_, i) => ({ ...d.tasks[0], index: i, title: 'Task ' + i }))
    const w = mount(host(it6, reactive(new Set<string>())))
    await w.get('[data-testid="worker-toggle"]').trigger('click')
    const rows = w.findAll('[data-testid="worker-tasks"] [data-testid="worker-task"]')
    expect(rows.map((r) => r.attributes('data-task'))).toEqual(['0', '1', '2', '3', '4', '5'])
    expect(w.findAll('[data-testid="tool-head"]')).toHaveLength(1)
  })

  it('shows the batch report status without its identifier', () => {
    language.value = 'en'
    const result = { batchId: 'fixture-batch', status: 'completed', tasks: [], note: '', truncated: false, raw: '' }
    const w = mount(WorkerBatchReport, { props: { result } })
    expect(w.text()).toMatch(/completed/i)
    expect(w.text()).not.toContain(result.batchId)
  })

  it('opens by itself while running, showing what each task does now', async () => {
    language.value = 'en'
    const auto = reactive(new Set<string>(['wk1']))
    const w = mount(host(item(true), auto, 'other|'))
    expect(w.find('[data-testid="worker-card"]').attributes('data-open')).toBe('true')
    expect(w.find('[data-testid="worker-task-line"]').text()).toBe('edit cards.go')
    auto.clear()
    await w.vm.$nextTick()
    expect(w.find('[data-testid="worker-card"]').attributes('data-open')).toBe('false')
  })
})
