import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { connection } from '@/stores/connection'
import { language } from '@/lib/i18n'
import { readyTab } from '../../../tests/helpers'
import QueuedMessages from './QueuedMessages.vue'

vi.mock('@/stores/connection', async (load) => {
  const mod = await load<typeof import('@/stores/connection')>()
  return { ...mod, isOpen: () => mod.connection.state === 'open' }
})

let w: VueWrapper | undefined
beforeEach(() => {
  language.value = 'en'
  connection.state = 'open'
})
afterEach(() => {
  connection.state = 'idle'
  w?.unmount()
  w = undefined
})

describe('queued messages', () => {
  it('hides Resume queue while busy or when an unresolved receipt exists, keeping per-item Cancel', () => {
    const queuedOp = { logicalId: 'L', operationId: 'q1', state: 'queued' }
    const unknownOp = { logicalId: 'L', operationId: 'u1', state: 'unknown' }
    const base = {
      logicalId: 'L',
      queuePaused: true,
      queuedPreviews: { q1: { text: 'waiting next' } },
    }
    const makeTab = (over: Parameters<typeof readyTab>[0], ops: typeof queuedOp[]) => {
      const tab = readyTab({ ...base, ...over, pendingOperations: ops })
      tab.logicalId = 'L'
      tab.operations = new Map(ops.map(op => [op.operationId, op]))
      tab.pendingIds = new Set(ops.map(op => op.operationId))
      return tab
    }

    // Idle paused queue with no uncertainty offers both Resume queue and per-item Cancel.
    w = mount(QueuedMessages, { props: { tab: makeTab({ busy: false }, [queuedOp]) } })
    expect(w.find('[data-testid="queue-resume"]').exists()).toBe(true)
    expect(w.find('[data-testid="queue-cancel"]').exists()).toBe(true)
    w.unmount()

    // While running, Resume queue is withheld while undispatched Cancel remains available.
    w = mount(QueuedMessages, { props: { tab: makeTab({ busy: true }, [queuedOp]) } })
    expect(w.find('[data-testid="queue-resume"]').exists()).toBe(false)
    expect(w.find('[data-testid="queue-cancel"]').exists()).toBe(true)
    w.unmount()

    // While an unknown receipt blocks reconciliation, Resume queue is withheld.
    w = mount(QueuedMessages, { props: { tab: makeTab({ busy: false }, [unknownOp, queuedOp]) } })
    expect(w.find('[data-testid="queue-resume"]').exists()).toBe(false)
    expect(w.find('[data-testid="queue-cancel"]').exists()).toBe(true)
  })
})
