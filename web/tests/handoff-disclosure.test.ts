import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import type { Item } from '@/protocol/types'
import { canAcknowledge } from '@/stores/routes'

it.each(['', '*Some earlier messages were omitted or shortened.*\n\n'])('shows the handoff as ordinary first input, including any omission notice: %s', notice => {
  const text = `# Conversation Handoff

You are continuing a conversation from another coding agent.
Previous tasks may already be completed.
Use the current workspace as the source of truth.
Focus on the latest user request.

## Previous Conversation

${notice}### User

Previous task

### Assistant

Already done

## Current Request

Next task`
  const items: Item[] = [
    { id: 'first', role: 'user', text },
    { id: 'tool', role: 'tool', toolName: 'example', details: { handoff: 'private tool metadata' } },
  ]
  const view = mount(TranscriptView, { props: { items, readonly: true } })
  try {
    expect(view.findAll('[data-role="user"] .rounded-bubble').map(row => row.text())).toEqual([text])
    expect(view.text()).not.toContain('private tool metadata')
  } finally { view.unmount() }
})

it('offers acknowledgment for durable unknowns, not merely in-flight requests', () => {
  const check=(state:string,reason?:string)=>canAcknowledge({operationId:'a',logicalId:'b',state,reason})
  expect(['unknown','create_unknown'].every(s=>check(s))).toBe(true)
  expect(check('accepted','terminal_unknown')).toBe(true)
  expect(['queued','send_attempting','accepted','acknowledged'].some(s=>check(s))).toBe(false)
})
