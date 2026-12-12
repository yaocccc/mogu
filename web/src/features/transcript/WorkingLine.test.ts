import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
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

describe('working line read-only state', () => {
  it('names the other instance only when an owner holds the session', () => {
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true, owner: 'PID 42' }) } })
    expect(text()).toBe('Read-only · held by another instance · PID 42')
    w.unmount()
    language.value = 'zh'
    w = mount(WorkingLine, { props: { tab: tab({ readOnly: true, owner: 'PID 42' }) } })
    expect(text()).toBe('只读 · 由另一个实例写入 · PID 42')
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
