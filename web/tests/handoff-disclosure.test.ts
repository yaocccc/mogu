import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import TranscriptView from '@/features/transcript/TranscriptView.vue'
import type { Item } from '@/protocol/types'

it('shows the handoff as ordinary first input, including the omission notice', () => {
  const text = `# Conversation Handoff

You are continuing a conversation from another coding agent.
Previous tasks may already be completed.
Use the current workspace as the source of truth.
Focus on the latest user request.

## Previous Conversation

*Some earlier messages were omitted or shortened.*

### User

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
