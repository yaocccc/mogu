import { describe, expect, it } from 'vitest'
import { goJSON, parseQuestions, Questionnaire } from '../questionnaire'

// Exact replies of internal/tui/questionnaire.go encode(), produced with
// Go's encoding/json (HTML-safe escaping, customAnswers omitted when empty).
const TUI_VECTOR =
  '{"answers":[{"answers":["blue"],"wasCustom":false,"completed":true},{"answers":["cat","hamster"],"customAnswers":["hamster"],"wasCustom":false,"completed":true}],"cancelled":false}'
const ODD = '<b>&\u2028"x"\n颜色 😀'
const ODD_VECTOR =
  '{"answers":[{"answers":["\\u003cb\\u003e\\u0026\\u2028\\"x\\"\\n颜色 😀"],"customAnswers":["\\u003cb\\u003e\\u0026\\u2028\\"x\\"\\n颜色 😀"],"wasCustom":true,"completed":true}],"cancelled":false}'
const CONTROL_VECTOR = '{"answers":[{"answers":["a\\tb\\u0001\\u001f\\b\\f\\r\u007f"],"wasCustom":false,"completed":true}],"cancelled":false}'

const fixture = JSON.stringify({
  review: false,
  questions: [
    { label: 'Color', question: 'Favourite colour?', options: ['red', 'blue'] },
    { label: 'Pets', question: 'Which pets?', options: ['cat', 'dog'], multiSelect: true },
  ],
})

describe('questionnaire', () => {
  it('encodes the TUI test flow byte for byte', () => {
    const q = Questionnaire.parse(fixture)!
    expect(q.hasReview).toBe(true) // two questions always get a review page
    // TUI: Down, Enter → blue; the next question opens.
    q.move(1)
    expect(q.submit()).toBeNull()
    expect(q.active).toBe(1)
    // Space on cat, move to the custom row, Enter, type hamster, Enter.
    q.toggle()
    q.move(1)
    q.move(1)
    expect(q.selected).toBe(q.inputRow())
    expect(q.submit()).toBeNull()
    expect(q.input).toBe(true)
    expect(q.submit('  hamster ')).toBeNull()
    expect(q.input).toBe(false)
    expect(q.answers[1]).toMatchObject({ answers: ['cat', 'hamster'], customAnswers: ['hamster'], completed: false })
    // Enter on a row submits the multiple-choice question; the review page opens with Submit selected.
    expect(q.submit()).toBeNull()
    expect(q.onReview).toBe(true)
    expect(q.selected).toBe(2)
    expect(q.submit()).toBe(TUI_VECTOR)
  })

  it('escapes like encoding/json', () => {
    expect(goJSON({ a: '<&>\u2029' })).toBe('{"a":"\\u003c\\u0026\\u003e\\u2029"}')
    const q = Questionnaire.parse(JSON.stringify({ questions: [{ question: 'Q?', options: [] }] }))!
    expect(q.hasReview).toBe(false)
    expect(q.inputRow()).toBe(0)
    expect(q.submit()).toBeNull() // the custom row opens the field
    expect(q.submit(ODD)).toBe(ODD_VECTOR) // one question without review finishes at once
    const c = Questionnaire.parse(JSON.stringify({ questions: [{ question: 'Q?', options: ['a\tb\u0001\u001f\b\f\r\u007f'] }] }))!
    expect(c.submit()).toBe(CONTROL_VECTOR)
  })

  it('asks to submit every question before finishing and to choose at least one', () => {
    const q = Questionnaire.parse(fixture)!
    q.go(2)
    expect(q.onReview).toBe(true)
    q.selected = 2
    expect(q.submit()).toBeNull()
    expect(q.active).toBe(0)
    expect(q.note).toBe('submit-first')
    q.go(1)
    expect(q.submitQuestion()).toBeNull()
    expect(q.note).toBe('choose-one')
    expect(q.selected).toBe(0)
    // Unchecking resets completion; checking again and submitting completes it.
    q.toggle()
    expect(q.submitQuestion()).toBeNull()
    expect(q.answers[1].completed).toBe(true)
    q.go(1)
    q.toggle() // uncheck cat
    expect(q.answers[1]).toMatchObject({ answers: [], completed: false })
  })

  it('replaces a single-choice custom answer and marks it custom', () => {
    const q = Questionnaire.parse(JSON.stringify({ review: true, questions: [{ question: 'Pick', options: ['x'] }] }))!
    expect(q.hasReview).toBe(true)
    q.selected = 1
    q.submit()
    q.submit('mine')
    expect(q.answers[0]).toMatchObject({ answers: ['mine'], customAnswers: ['mine'], wasCustom: true, completed: true })
    expect(q.onReview).toBe(true)
    q.choose(0) // back to the question from the review page
    expect(q.active).toBe(0)
    q.choose(0) // choosing an option drops the custom answer
    expect(q.answers[0]).toMatchObject({ answers: ['x'], customAnswers: [], wasCustom: false })
    expect(q.encode()).toBe('{"answers":[{"answers":["x"],"wasCustom":false,"completed":true}],"cancelled":false}')
  })

  it('wraps between pages with ←/→ and removes a checked custom answer', () => {
    const q = Questionnaire.parse(fixture)!
    q.step(-1)
    expect(q.onReview).toBe(true)
    q.step(1)
    expect(q.active).toBe(0)
    q.go(1)
    q.selected = q.inputRow()
    q.submit()
    q.submit('fish')
    expect(q.rows()).toBe(4) // cat, dog, fish, custom row
    q.selected = 2
    q.toggle()
    expect(q.answers[1]).toMatchObject({ answers: [], customAnswers: [] })
  })

  it('falls back on anything that is not a questionnaire', () => {
    for (const bad of [
      '{',
      '',
      'null',
      '[]',
      '"x"',
      '{}',
      '{"questions":[]}',
      '{"questions":[{"question":"  "}]}',
      '{"questions":[null]}',
      '{"questions":[{"question":"Q","options":"a"}]}',
      '{"questions":[{"question":"Q","options":[1]}]}',
      '{"questions":[{"question":"Q","multiSelect":"yes"}]}',
      '{"questions":[{"question":"Q"}],"review":1}',
      '{"questions":{"question":"Q"}}',
    ]) {
      expect(parseQuestions(bad), bad).toBeNull()
    }
    // Like encoding/json: unknown fields are ignored, keys match without case, null is empty.
    const ok = parseQuestions('{"Questions":[{"QUESTION":"Q","options":null,"extra":1,"label":null}],"review":null}')
    expect(ok).toEqual({ questions: [{ question: 'Q', label: '', options: [], multiSelect: false }], review: false })
  })
})
