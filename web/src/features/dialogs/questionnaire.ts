/**
 * The ask-question questionnaire: an input dialog titled
 * "pi-goui:ask-question:v1" whose placeholder is {questions, review}. The
 * flow and the encoded reply follow internal/tui/questionnaire.go (ported
 * from pi-goui internal/extensions/hostui, MIT, Copyright (c) 2026
 * cavaldos): the reply value must be byte-for-byte what the TUI sends.
 */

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

type JSONObject = Record<string, unknown>

// encoding/json matches keys case-insensitively when there is no exact match.
function field(o: JSONObject, name: string): unknown {
  if (Object.prototype.hasOwnProperty.call(o, name)) return o[name]
  const lower = name.toLowerCase()
  for (const k of Object.keys(o)) if (k.toLowerCase() === lower) return o[k]
  return undefined
}

class Invalid extends Error {}

function str(v: unknown): string {
  if (v === undefined || v === null) return ''
  if (typeof v !== 'string') throw new Invalid()
  return v
}

function bool(v: unknown): boolean {
  if (v === undefined || v === null) return false
  if (typeof v !== 'boolean') throw new Invalid()
  return v
}

function strings(v: unknown): string[] {
  if (v === undefined || v === null) return []
  if (!Array.isArray(v)) throw new Invalid()
  return v.map(str)
}

/** goJSON is JSON.stringify with encoding/json's HTML-safe escaping. */
export function goJSON(v: unknown): string {
  return JSON.stringify(v).replace(/[<>&\u2028\u2029]/g, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'))
}

/** parseQuestions decodes a placeholder like parseQuestionnaire; null when it is not one. */
export function parseQuestions(payload: string | undefined | null): { questions: Question[]; review: boolean } | null {
  let raw: unknown
  try {
    raw = JSON.parse(payload ?? '')
  } catch {
    return null
  }
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return null
  try {
    const list = field(raw as JSONObject, 'questions')
    const review = bool(field(raw as JSONObject, 'review'))
    if (list !== undefined && list !== null && !Array.isArray(list)) return null
    const questions = ((list as unknown[] | null | undefined) ?? []).map((x): Question => {
      if (x === null) return { question: '', label: '', options: [], multiSelect: false }
      if (typeof x !== 'object' || Array.isArray(x)) throw new Invalid()
      const o = x as JSONObject
      return { question: str(field(o, 'question')), label: str(field(o, 'label')), options: strings(field(o, 'options')), multiSelect: bool(field(o, 'multiSelect')) }
    })
    if (questions.length === 0 || questions.some((q) => q.question.trim() === '')) return null
    return { questions, review }
  } catch (e) {
    if (e instanceof Invalid) return null
    throw e
  }
}

/**
 * Questionnaire is the state of one questionnaire dialog. `active` is a
 * question index, or questions.length for the review page; `selected` is
 * the highlighted row of the current page (see rows()).
 */
export class Questionnaire {
  readonly questions: Question[]
  readonly review: boolean
  answers: Answer[]
  active = 0
  selected = 0
  /** Typing a custom answer for the active question. */
  input = false
  note: QuestionNote = ''

  constructor(questions: Question[], review: boolean) {
    this.questions = questions
    this.review = review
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
      if (this.selected < n) {
        this.active = this.selected
        this.selected = 0
        return null
      }
      const i = this.answers.findIndex((a) => !a.completed)
      if (i >= 0) {
        this.active = i
        this.selected = 0
        this.note = 'submit-first'
        return null
      }
      return this.encode()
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
    let next = n
    for (let i = 1; i <= n; i++) {
      const j = (this.active + i) % n
      if (!this.answers[j].completed) {
        next = j
        break
      }
    }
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
