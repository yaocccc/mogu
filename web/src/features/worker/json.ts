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

/** Read one value at an absolute offset, preserving number literals and the end offset. */
export function parseAt(s: string, at: number): { value: JValue; end: number } | null {
  // Sticky matching cannot skip malformed input. JSON.parse validates string escapes.
  const token = /[ \t\r\n]*("(?:[^"\\\x00-\x1f]|\\.)*"|-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null|[[\]{}:,])/y
  token.lastIndex = at
  function next(): string {
    const match = token.exec(s)
    if (!match) throw new SyntaxError()
    return match[1]
  }
  function read(raw: string, depth: number): JValue {
    if (depth > 512) throw new SyntaxError()
    if (raw !== '{' && raw !== '[') {
      if (/^-?\d/.test(raw)) return new RawNumber(raw)
      return JSON.parse(raw)
    }
    const array = raw === '['
    const end = array ? ']' : '}'
    const list: JValue[] = []
    const entries: [string, JValue][] = []
    let part = next()
    if (part === end) return array ? [] : {}
    for (;;) {
      if (array) list.push(read(part, depth + 1))
      else {
        if (part[0] !== '"' || next() !== ':') throw new SyntaxError()
        entries.push([JSON.parse(part), read(next(), depth + 1)])
      }
      const separator = next()
      // fromEntries gives duplicate keys their last value and treats __proto__ as data.
      if (separator === end) return array ? list : Object.fromEntries(entries)
      if (separator !== ',') throw new SyntaxError()
      part = next()
    }
  }
  try {
    if (at < 0 || !Number.isInteger(at)) return null
    return { value: read(next(), 0), end: token.lastIndex }
  } catch {
    return null
  }
}

export const parseFirst = (s: string) => parseAt(s, 0)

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
