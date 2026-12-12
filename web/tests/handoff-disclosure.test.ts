import { readFileSync } from 'node:fs'
import { expect, it } from 'vitest'
import { handoffCaption } from '@/features/transcript/handoff'
import { language } from '@/lib/i18n'
import type { HandoffSummary, Item } from '@/protocol/types'
import { canAcknowledge } from '@/stores/routes'

it('renders only evidenced ranges, never treating native tool details as a transfer', () => {
  const item = (h: HandoffSummary):Item => ({ id:'item',segmentId:'seg',role:'user',details:{handoff:h} })
  const full = item({status:'complete',target:'first',included:{records:2,ranges:[[1,2]]}})
  const excerpt = item({status:'excerpted',target:'reused',included:{records:4,ranges:[[1,1],[3,3],[5,5]],more:1},omitted:{records:1,ranges:[[6,6]]}})
  try {
    language.value='en'
    expect(handoffCaption(full)).toBe('First use of target · Included 2 (#1–2) · No omissions in this handoff')
    expect(handoffCaption(excerpt)).toBe('Target reused · Included 4 (#1, 3, 5, …+1) · Omitted 1 (#6)')
    expect(handoffCaption({...full,role:'tool'})).toBe('')
    expect(handoffCaption({...full,details:undefined})).toBe('')
    language.value='zh'
    expect(handoffCaption(excerpt)).toMatch(/复用目标 · 已传递.*已省略/)
    expect(handoffCaption(item({status:'unverified'}))).toBe('交接待核验')
    expect(handoffCaption({...full,details:{handoff:{status:'complete',target:'first'}}})).toBe('交接待核验')
  } finally {language.value='en'}
})

it('keeps the segment details wire keys aligned with the public Go schema', () => {
  const contract=readFileSync('../internal/view/handoff.go','utf8')
  const ts=readFileSync('src/protocol/types.ts','utf8')
  for (const [,key] of contract.matchAll(/`json:"(\w+)(?:,omitempty)?"`/g)) expect(ts).toMatch(new RegExp(`\\b${key}\\??:`))
})

it('offers acknowledgment for durable unknowns, not merely in-flight requests', () => {
  const check=(state:string,reason?:string)=>canAcknowledge({operationId:'a',logicalId:'b',state,reason})
  expect(['unknown','create_unknown'].every(s=>check(s))).toBe(true)
  expect(check('accepted','terminal_unknown')).toBe(true)
  expect(['queued','send_attempting','accepted','acknowledged'].some(s=>check(s))).toBe(false)
})
