import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import { narrow } from '@/lib/media'
import { language } from '@/lib/i18n'
import { readyTab, snapshot } from '../../../tests/helpers'
import WorkingLine from './WorkingLine.vue'

let w: VueWrapper | undefined
beforeEach(() => (language.value = 'en'))
afterEach(() => {
  w?.unmount()
  w = undefined
  language.value = 'en'
})

const text = () => w!.get('[data-testid="working"]').text()

describe('working line across a resubscribe', () => {
  const working = (turn: number) => ({
    busy: true,
    working: { active: true, present: true, started: new Date().toISOString(), ended: '', turn, input: 0, output: 0 },
  })

  it('keeps the same handle\'s metrics mounted while subscribing, then updates them', async () => {
    const t = reactive(readyTab(working(3)))
    w = mount(WorkingLine, { props: { tab: t } })
    const row = w.get('[data-testid="working"]').element
    expect(text()).toContain('3 turns')

    t.phase = 'subscribing'
    await nextTick()
    expect(w.get('[data-testid="working"]').element).toBe(row)
    expect(text()).toContain('3 turns')

    t.snapshot = snapshot('h1', 9, [], working(4))
    t.phase = 'ready'
    await nextTick()
    expect(w.get('[data-testid="working"]').element).toBe(row)
    expect(text()).toContain('4 turns')
  })

  it('hides a snapshot that belongs to another handle', async () => {
    const t = reactive(readyTab(working(3)))
    w = mount(WorkingLine, { props: { tab: t } })
    t.session = 'h2'
    t.phase = 'subscribing'
    await nextTick()
    expect(w.find('[data-testid="working"]').exists()).toBe(false)
  })
})

it('shows only settled line-only totals on narrow screens', async () => {
  const previous = narrow.value
  narrow.value = true
  try {
    const run = {
      active: false, present: true, lineOnly: true, turn: 2, input: 30, output: 10,
      started: '2026-01-01T00:00:00Z', ended: '2026-01-01T00:00:03Z',
    }
    w = mount(WorkingLine, { props: { tab: readyTab({ working: run }) } })
    expect(w.get('[data-testid="working"] span[title]').attributes('title')).toBe('↑30 ↓10 · 3s')
    for (const tab of [
      readyTab({ working: { ...run, lineOnly: false } }),
      readyTab({ working: { ...run, active: true } }),
      readyTab({ working: run, busy: true }),
      readyTab({ working: run, compacting: true }),
      { ...readyTab({ working: run }), sending: true },
    ]) {
      await w.setProps({ tab })
      expect(w.find('[data-testid="working"]').exists()).toBe(false)
    }
  } finally {
    narrow.value = previous
  }
})

describe('working line read-only state', () => {
  it('shows read-only in either language', () => {
    w = mount(WorkingLine, { props: { tab: readyTab({ readOnly: true }) } })
    expect(text()).toBe('Read-only')
    w.unmount()
    language.value = 'zh'
    w = mount(WorkingLine, { props: { tab: readyTab({ readOnly: true }) } })
    expect(text()).toBe('只读')
    expect(text()).not.toContain('另一个实例')
  })
})
