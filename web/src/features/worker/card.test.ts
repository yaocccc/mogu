import { describe, expect, it } from 'vitest'
import { defineComponent, h, provide, reactive } from 'vue'
import { mount } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import { language } from '@/lib/i18n'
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
    expect(w.get('[data-testid="worker-toggle"]').text()).not.toContain('fixture-batch')
    await w.find('[data-testid="worker-toggle"]').trigger('click')
    const row = w.find('[data-testid="worker-task"]')
    expect(row.text()).toContain('Port cards')
    expect(w.find('[data-testid="worker-task-line"]').text()).toBe('Cards ported second line')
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
