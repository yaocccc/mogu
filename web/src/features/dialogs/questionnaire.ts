/**
 * The ask-question questionnaire: an input dialog titled
 * "pi-goui:ask-question:v1" whose placeholder is {questions, review}. The
 * flow and the encoded reply follow internal/tui/questionnaire.go (ported
 * from pi-goui internal/extensions/hostui, MIT, Copyright (c) 2026
 * cavaldos): the reply value must be byte-for-byte what the TUI sends.
 */

import { obj, parseJSON, type Obj } from '@/lib/values'

export const ASK_QUESTION_TITLE = 'pi-goui:ask-question:v1'

export interface Question {
  question: string
  label: string
  options: string[]
  multiSelect: boolean
}

export interface Answer {
  answers: string[]
  customAnswers: string[]
  wasCustom: boolean
  completed: boolean
}

/** A note shown after the question text (translated by the view). */
export type QuestionNote = '' | 'submit-first' | 'choose-one'

// encoding/json matches keys case-insensitively when there is no exact match.
function field(o: Obj, name: string): unknown {
  if (Object.hasOwn(o, name)) return o[name]
  const lower = name.toLowerCase()
  for (const k of Object.keys(o)) if (k.toLowerCase() === lower) return o[k]
  return undefined
}

/** goJSON is JSON.stringify with encoding/json's HTML-safe escaping. */
export function goJSON(v: unknown): string {
  return JSON.stringify(v).replace(/[<>&\u2028\u2029]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'))
}

/** parseQuestions decodes a placeholder like parseQuestionnaire; null when it is not one. */
export function parseQuestions(payload: string | undefined | null): { questions: Question[]; review: boolean } | null {
  const raw = obj(parseJSON(payload))
  if (!raw) return null
  const list = field(raw, 'questions')
  const review = field(raw, 'review') ?? false
  if (!Array.isArray(list) || !list.length || typeof review !== 'boolean') return null
  const questions: Question[] = []
  for (const value of list) {
    const o = obj(value)
    if (!o) return null
    const question = field(o, 'question')
    const label = field(o, 'label') ?? ''
    const multiSelect = field(o, 'multiSelect') ?? false
    const options = field(o, 'options') ?? []
    if (typeof question !== 'string' || !question.trim() || typeof label !== 'string' || typeof multiSelect !== 'boolean') return null
    if (!Array.isArray(options) || !options.every(v => v == null || typeof v === 'string')) return null
    questions.push({ question, label, options: options.map(v => v ?? ''), multiSelect })
  }
  return { questions, review }
}

/**
 * Questionnaire is the state of one questionnaire dialog. `active` is a
 * question index, or questions.length for the review page; `selected` is
 * the highlighted row of the current page (see rows()).
 */
export class Questionnaire {
  answers: Answer[]
  active = 0
  selected = 0
  /** Typing a custom answer for the active question. */
  input = false
  note: QuestionNote = ''

  constructor(readonly questions: Question[], readonly review: boolean) {
    this.answers = questions.map(() => ({ answers: [], customAnswers: [], wasCustom: false, completed: false }))
  }

  static parse(payload: string | undefined | null): Questionnaire | null {
    const p = parseQuestions(payload)
    return p ? new Questionnaire(p.questions, p.review) : null
  }

  /** hasReview: a review page follows the questions. */
  get hasReview(): boolean {
    return this.review || this.questions.length > 1
  }

  get onReview(): boolean {
    return this.active === this.questions.length
  }

  get current(): Question | null {
    return this.questions[this.active] ?? null
  }

  multi(): boolean {
    return !!this.current?.multiSelect
  }

  /** inputRow is the row of "Type your own…" on a question page. */
  inputRow(): number {
    const q = this.current
    if (!q) return -1
    return q.options.length + (q.multiSelect ? this.answers[this.active].customAnswers.length : 0)
  }

  /** rows counts the rows of the page: options, checked custom answers and the custom row; or questions and Submit. */
  rows(): number {
    return this.onReview ? this.questions.length + 1 : this.inputRow() + 1
  }

  move(delta: number): void {
    this.selected = Math.min(this.rows() - 1, Math.max(0, this.selected + delta))
  }

  /** go switches to a question (or the review page) by index. */
  go(index: number): void {
    const count = this.questions.length + (this.hasReview ? 1 : 0)
    if (index < 0 || index >= count) return
    this.active = index
    this.note = ''
    this.input = false
    this.selected = 0
  }

  /** step moves left or right between pages, wrapping around (←/→). */
  step(delta: number): void {
    const count = this.questions.length + (this.hasReview ? 1 : 0)
    this.go((this.active + delta + count) % count)
  }

  /** openInput starts typing a custom answer. */
  openInput(): void {
    if (this.onReview) return
    this.input = true
  }

  cancelInput(): void {
    this.input = false
  }

  /** toggle checks or unchecks the selected row of a multiple-choice question (Space). */
  toggle(): void {
    const x = this.current
    if (!x?.multiSelect) return
    if (this.selected === this.inputRow()) {
      this.input = true
      return
    }
    const a = this.answers[this.active]
    const drop = (v: string) => {
      a.answers = a.answers.filter((s) => s !== v)
      a.customAnswers = a.customAnswers.filter((s) => s !== v)
    }
    if (this.selected >= x.options.length) drop(a.customAnswers[this.selected - x.options.length])
    else {
      const v = x.options[this.selected]
      if (a.answers.includes(v)) drop(v)
      else a.answers = [...a.answers, v]
    }
    a.completed = false
    this.selected = Math.min(this.selected, this.rows() - 1)
  }

  /**
   * submit is Enter (questSubmit): choose the selected row, save the typed
   * answer (`text`), submit a question or finish on the review page. It
   * returns the encoded reply when the questionnaire is complete.
   */
  submit(text = ''): string | null {
    this.note = ''
    const n = this.questions.length
    if (this.onReview) {
      const jump = this.selected < n
      const i = jump ? this.selected : this.answers.findIndex(a => !a.completed)
      if (i < 0) return this.encode()
      this.active = i
      this.selected = 0
      if (!jump) this.note = 'submit-first'
      return null
    }
    const x = this.questions[this.active]
    const a = this.answers[this.active]
    if (this.input) {
      const v = text.trim()
      if (v === '') return null
      if (!x.multiSelect) {
        a.answers = []
        a.customAnswers = []
      }
      if (!a.answers.includes(v)) {
        a.answers = [...a.answers, v]
        a.customAnswers = [...a.customAnswers, v]
      }
      this.input = false
      if (x.multiSelect) {
        this.selected = 0
        a.completed = false
        return null
      }
    } else if (this.selected === this.inputRow()) {
      this.input = true
      return null
    } else if (!x.multiSelect) {
      a.answers = [x.options[this.selected]]
      a.customAnswers = []
    }
    if (a.answers.length === 0) {
      this.note = 'choose-one'
      return null
    }
    a.completed = true
    a.wasCustom = a.customAnswers.length > 0 && a.customAnswers.length === a.answers.length
    if (n === 1 && !this.review) return this.encode()
    // Visit unfinished questions after the current one, wrapping at the end.
    let next = this.answers.findIndex((a, i) => i > this.active && !a.completed)
    if (next < 0) next = this.answers.findIndex(a => !a.completed)
    if (next < 0) next = n
    this.active = next
    this.selected = next === n ? next : 0
    return null
  }

  /** choose selects a row and submits it (a click on a row). */
  choose(row: number, text = ''): string | null {
    this.selected = row
    return this.submit(text)
  }

  /** submitQuestion submits a multiple-choice question as it is (its Submit button). */
  submitQuestion(): string | null {
    if (!this.multi() || this.input) return this.submit()
    this.selected = -1 // neither an option nor the custom row
    const out = this.submit()
    if (this.selected < 0) this.selected = 0
    return out
  }

  /** encode is the reply value (questionnaire.encode in the TUI). */
  encode(): string {
    return goJSON({
      answers: this.answers.map((a) => ({
        answers: a.answers,
        ...(a.customAnswers.length ? { customAnswers: a.customAnswers } : {}),
        wasCustom: a.wasCustom,
        completed: a.completed,
      })),
      cancelled: false,
    })
  }
}
