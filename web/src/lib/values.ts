/** Readers for untrusted JSON. Missing and malformed values use the same defaults. */
export type Obj = Record<string, unknown>
export const obj = (v: unknown): Obj | null =>
  typeof v === 'object' && v !== null && !Array.isArray(v) ? v as Obj : null
export const arr = (v: unknown): unknown[] => Array.isArray(v) ? v : []
export const str = (v: unknown) => typeof v === 'string' ? v : ''
export const finite = (v: unknown) => typeof v === 'number' && Number.isFinite(v) ? v : undefined

// The parser's source is the only lossless spelling of an unsafe JSON
// integer. Keep it as a JSON number (not a quoted string) on stringify.
// Most frames need no reviver; avoid walking their entire object graphs.
const rawJSON = (JSON as JSON & { rawJSON?: (text: string) => object }).rawJSON
export function parseJSON(text?: string | null): unknown {
  try {
    if (!text || !rawJSON || !/\d{16}/.test(text)) return JSON.parse(text ?? '')
    return JSON.parse(text, (_key, value, context?: { source?: string }) =>
      typeof value === 'number' && !Number.isSafeInteger(value) && context?.source && /^-?\d+$/.test(context.source)
        ? rawJSON(context.source) : value)
  } catch {
    return undefined
  }
}

/** Wrapper used by both forms of a codemode call, preserving cut previews verbatim. */
export function callArgs(value: unknown): string {
  if (typeof value === 'string') return value
  try {
    return JSON.stringify(value) ?? ''
  } catch {
    return ''
  }
}
