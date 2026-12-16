import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import type { SessionMeta } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import { language } from '@/lib/i18n'
import { snapshot } from '../../../tests/helpers'
import WorkingLine from './WorkingLine.vue'

function tab(over: Partial<SessionMeta> = {}): Tab {
  return {
    id: 't1',
    session: 'h1',
    file: '',
    cwd: '/p',
    phase: 'ready',
    snapshot: snapshot('h1', 1, [], over),
    draft: '',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
  } as Tab
}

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
    const t = reactive(tab(working(3)))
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
    const t = reactive(tab(working(3)))
    w = mount(WorkingLine, { props: { tab: t } })
    t.session = 'h2'
    t.phase = 'subscribing'
    await nextTick()
    expect(w.find('[data-testid="working"]').exists()).toBe(false)
  })
})

describe('working line read-only state', () => {
  it('shows the owner only when one is reported', () => {
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true, owner: 'PID 42' }) } })
    expect(text()).toBe('Read-only · PID 42')
    w.unmount()
    language.value = 'zh'
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true, owner: 'PID 42' }) } })
    expect(text()).toBe('只读 · PID 42')
  })

  it('says only read-only when no owner holds the session', () => {
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true, owner: '' }) } })
    expect(text()).toBe('Read-only')
    w.unmount()
    language.value = 'zh'
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true }) } })
    expect(text()).toBe('只读')
    expect(text()).not.toContain('另一个实例')
  })
})
