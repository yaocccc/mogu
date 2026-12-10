import { afterEach, describe, expect, test } from 'vitest'
import type { Item } from '@/protocol/types'
import { language } from '@/lib/i18n'
import { askQuestion, obsRecall, summary, updatePlan, webSearch, type Section } from './sections'

afterEach(() => {
  language.value = 'en'
})

const text = (rows: Section[]) => rows.map((r) => ('text' in r ? r.text : r.kind)).join('\n')

describe('tool details', () => {
  test('update_plan shows the recorded plan and keeps other fields', () => {
    const item: Item = {
      id: 'p',
      role: 'tool',
      toolName: 'update_plan',
      arguments: { steps: [{ id: 's1', goal: 'old', status: 'pending' }], progress: { files_changed: ['a.go'] } },
      details: { plan: [{ id: 's1', goal: 'Write tests', status: 'completed', extra: 1 }, { id: 's2', goal: 'Ship', status: 'in_progress' }], other: true },
      hasResult: true,
    }
    language.value = 'zh'
    const out = text(updatePlan(item))
    for (const w of ['计划', '✓ 1 · 完成', 'Write tests', 'id · s1', '"extra": 1', '● 2 · 进行中', '进展证据 · 已提交', 'a.go', '参数', '"other": true', '其他详情']) {
      expect(out).toContain(w)
    }
    expect(summary(item)).toBe('已完成 1/2')
  })

  test('ask_question marks chosen and custom answers', () => {
    const item: Item = {
      id: 'q',
      role: 'tool',
      toolName: 'ask_question',
      arguments: { questions: [{ question: 'Pick', options: ['A', 'B'], multiSelect: true }] },
      details: { questions: [{ answer: ['B', 'Mine'], customAnswers: ['Mine'] }] },
      hasResult: true,
      text: 'answered',
    }
    const rows = askQuestion(item)
    expect(rows).toContainEqual({ kind: 'option', marker: '✓', text: 'B', tone: 'success' })
    expect(rows).toContainEqual({ kind: 'option', marker: '○', text: 'A', tone: 'muted' })
    expect(rows).toContainEqual({ kind: 'option', marker: '✓', text: 'Custom · Mine', tone: 'success' })
    expect(text(rows)).toContain('Multiple choices')
    const waiting = askQuestion({ id: 'w', role: 'tool', toolName: 'ask_question', arguments: { question: 'Now?' }, running: true })
    expect(text(waiting)).toContain('⋯ Waiting for answer')
  })

  test('web_search keeps unknown fields and the provider text', () => {
    const item: Item = {
      id: 'w',
      role: 'tool',
      toolName: 'web_search',
      arguments: { queries: ['a', 'b'] },
      details: { queries: ['a', 'b'], totalResults: 0, truncated: false, future: { x: 1 } },
      hasResult: true,
      text: 'RESULTS\n  kept',
    }
    const out = text(webSearch(item))
    for (const w of ['Search · returned', 'Results: 0', 'Upstream output complete', '"future"', 'RESULTS\n  kept']) expect(out).toContain(w)
    expect(summary(item)).toBe('a +1')
  })

  test('obs_recall strips only its exact header', () => {
    const header = '[obs_recall id=o1 offset=0 next_offset=10 eof=true]\n[chunk_bytes=10 chunk_lines=1; use next_offset to continue]\n'
    const item: Item = { id: 'o', role: 'tool', toolName: 'obs_recall', arguments: { id: 'o1', offset: 0 }, details: { id: 'o1', offset: 0, nextOffset: 10, eof: true, bytes: 10, lines: 1 }, text: header + '  data  \n' }
    const rows = obsRecall(item)
    expect(rows[rows.length - 1]).toEqual({ kind: 'output', text: '  data  \n' })
    expect(text(rows)).not.toContain('Request')
    const odd = obsRecall({ ...item, text: 'x' + header })
    expect(odd[odd.length - 1]).toEqual({ kind: 'output', text: 'x' + header })
  })
})
