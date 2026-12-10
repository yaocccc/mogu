/**
 * A small lossless JSON reader for Worker contracts and reports. Numbers keep
 * their source text (RawNumber), so values beyond 2^53 survive formatting,
 * and parseFirst reports where the first value ends, like Go's
 * json.Decoder.InputOffset. Objects are plain records; writeJSON sorts their
 * keys and indents by two spaces, matching Go's json.MarshalIndent of a map.
 */

export class RawNumber {
  constructor(readonly raw: string) {}
  toString(): string {
    return this.raw
  }
}

export type JValue = null | boolean | string | RawNumber | JValue[] | { [key: string]: JValue }

export function isObject(v: unknown): v is { [key: string]: JValue } {
  return typeof v === 'object' && v !== null && !Array.isArray(v) && !(v instanceof RawNumber)
}

class Reader {
  i = 0
  constructor(readonly s: string) {}

  ws(): void {
    while (this.i < this.s.length && ' \t\n\r'.includes(this.s[this.i])) this.i++
  }

  fail(): never {
    throw new SyntaxError('invalid JSON at ' + this.i)
  }

  value(depth = 0): JValue {
    if (depth > 512) this.fail()
    this.ws()
    const c = this.s[this.i]
    if (c === '{') return this.object(depth)
    if (c === '[') return this.array(depth)
    if (c === '"') return this.string()
    if (c === 't' && this.s.startsWith('true', this.i)) return (this.i += 4), true
    if (c === 'f' && this.s.startsWith('false', this.i)) return (this.i += 5), false
    if (c === 'n' && this.s.startsWith('null', this.i)) return (this.i += 4), null
    return this.number()
  }

  object(depth: number): JValue {
    const out: { [key: string]: JValue } = {}
    this.i++
    this.ws()
    if (this.s[this.i] === '}') return this.i++, out
    for (;;) {
      this.ws()
      if (this.s[this.i] !== '"') this.fail()
      const key = this.string()
      this.ws()
      if (this.s[this.i++] !== ':') this.fail()
      // Like Go, a repeated key keeps the last value.
      Object.defineProperty(out, key, { value: this.value(depth + 1), enumerable: true, writable: true, configurable: true })
      this.ws()
      const c = this.s[this.i++]
      if (c === '}') return out
      if (c !== ',') this.fail()
    }
  }

  array(depth: number): JValue {
    const out: JValue[] = []
    this.i++
    this.ws()
    if (this.s[this.i] === ']') return this.i++, out
    for (;;) {
      out.push(this.value(depth + 1))
      this.ws()
      const c = this.s[this.i++]
      if (c === ']') return out
      if (c !== ',') this.fail()
    }
  }

  string(): string {
    const start = this.i
    this.i++
    for (;;) {
      const c = this.s[this.i]
      if (c === undefined || c < ' ') this.fail()
      if (c === '"') break
      if (c === '\\') this.i++
      this.i++
    }
    this.i++
    return JSON.parse(this.s.slice(start, this.i)) as string
  }

  number(): RawNumber {
    const m = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(this.s.slice(this.i))
    if (!m) this.fail()
    this.i += m[0].length
    return new RawNumber(m[0])
  }
}

/** parseFirst reads the first JSON value of s; end is the offset after it. */
export function parseFirst(s: string): { value: JValue; end: number } | null {
  const r = new Reader(s)
  try {
    const value = r.value()
    return { value, end: r.i }
  } catch {
    return null
  }
}

/** parseAt reads the JSON value starting at offset at; end is absolute. */
export function parseAt(s: string, at: number): { value: JValue; end: number } | null {
  const r = new Reader(s)
  r.i = at
  try {
    const value = r.value()
    return { value, end: r.i }
  } catch {
    return null
  }
}

/** parseOnly reads s as exactly one JSON value (whitespace around allowed). */
export function parseOnly(s: string): JValue | undefined {
  const first = parseFirst(s)
  if (!first || s.slice(first.end).trim() !== '') return undefined
  return first.value
}

/** writeJSON formats v like Go's json.MarshalIndent(v, "", "  "). */
export function writeJSON(v: JValue | undefined, indent = ''): string {
  if (v === undefined || v === null) return 'null'
  if (v instanceof RawNumber) return v.raw
  if (typeof v === 'string') return JSON.stringify(v)
  if (typeof v === 'boolean') return String(v)
  const inner = indent + '  '
  if (Array.isArray(v)) {
    if (!v.length) return '[]'
    return '[\n' + v.map((x) => inner + writeJSON(x, inner)).join(',\n') + '\n' + indent + ']'
  }
  const keys = Object.keys(v).sort()
  if (!keys.length) return '{}'
  return '{\n' + keys.map((k) => inner + JSON.stringify(k) + ': ' + writeJSON(v[k], inner)).join(',\n') + '\n' + indent + '}'
}

/** fromPlain converts an already parsed value (Item.details) to a JValue. */
export function fromPlain(v: unknown): JValue {
  if (v === null || v === undefined) return null
  if (typeof v === 'number') return new RawNumber(Number.isFinite(v) ? String(v) : '0')
  if (typeof v === 'string' || typeof v === 'boolean') return v
  if (Array.isArray(v)) return v.map(fromPlain)
  if (typeof v === 'object') {
    const out: { [key: string]: JValue } = {}
    for (const [k, x] of Object.entries(v as Record<string, unknown>)) out[k] = fromPlain(x)
    return out
  }
  return String(v)
}
