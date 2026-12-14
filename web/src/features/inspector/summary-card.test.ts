import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { Item } from '@/protocol/types'
import ToolSummaryCard from './ToolSummaryCard.vue'

describe('update_plan card', () => {
  it('starts folded; unfolded, fades completed steps without striking them through', async () => {
    const item = {
      id: 't1',
      role: 'tool',
      toolName: 'update_plan',
      hasResult: true,
      details: {
        plan: [
          { id: '1', goal: 'Read the files', status: 'completed' },
          { id: '2', goal: 'Port the sidebar', status: 'in_progress' },
        ],
      },
    } as unknown as Item
    const w = mount(ToolSummaryCard, { props: { item, tab: null, session: '', readonly: true } })
    expect(w.find('[data-testid="tool-body"]').exists()).toBe(false)
    await w.find('[data-testid="tool-toggle"]').trigger('click')
    // The shared second-level body: same background and left edge as codemode.
    const body = w.get('[data-testid="tool-body"]')
    expect(body.classes()).toEqual(expect.arrayContaining(['border-t', 'bg-code', 'text-left']))
    expect(body.get('[data-testid="plan-steps"]').classes()).toContain('px-3')
    const done = w.findAll('span').find((s) => s.text() === 'Read the files')!
    expect(done.classes()).toContain('text-dim')
    expect(done.classes().join(' ')).not.toMatch(/line-through/)
    const doing = w.findAll('span').find((s) => s.text() === 'Port the sidebar')!
    expect(doing.classes().join(' ')).not.toMatch(/line-through|text-dim/)
    w.unmount()
  })
})
