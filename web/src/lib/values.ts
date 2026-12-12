/** Readers for untrusted JSON. Missing and malformed values use the same defaults. */
export type Obj = Record<string, unknown>
export const obj = (v: unknown): Obj | null =>
  typeof v === 'object' && v !== null && !Array.isArray(v) ? v as Obj : null
export const arr = (v: unknown): unknown[] => Array.isArray(v) ? v : []
export const str = (v: unknown) => typeof v === 'string' ? v : ''
export const finite = (v: unknown) => typeof v === 'number' && Number.isFinite(v) ? v : undefined

export function parseJSON(text?: string | null): unknown {
  try {
    return JSON.parse(text ?? '')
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
