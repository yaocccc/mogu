import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, expectTypeOf, it } from 'vitest'
import * as wire from '@/protocol/types'

/**
 * Contract test: reads the Go wire definitions (read-only) and fails when a
 * method, event, error code, reason or JSON field exists there but not in
 * src/protocol/types.ts. Run after every protocol change on the Go side.
 */
// Vitest runs from web/ (npm test); the Go sources are one level up.
const WEB = process.cwd()
const ROOT = join(WEB, '..')
const TYPES = join(WEB, 'src/protocol/types.ts')

function goSources(): string {
  const view = join(ROOT, 'internal/view')
  const files = [join(ROOT, 'internal/proto/proto.go'), join(ROOT, 'internal/proto/routes.go'), ...readdirSync(view).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).map((f) => join(view, f))]
  return files.map((f) => readFileSync(f, 'utf8')).join('\n')
}

/** goConsts returns string constants whose names start with one of the prefixes. */
export function goConsts(src: string, prefix: string): Map<string, string> {
  const out = new Map<string, string>()
  const re = new RegExp('^\\s*(' + prefix + '\\w*)\\s+(?:\\w+\\s+)?=\\s*"([^"]*)"', 'gm')
  for (const m of src.matchAll(re)) out.set(m[1], m[2])
  return out
}

/** goStructs maps exported struct names to their JSON field names. */
export function goStructs(src: string): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const m of src.matchAll(/^type ([A-Z]\w*) struct \{([\s\S]*?)^\}/gm)) {
    const fields: string[] = []
    for (const f of m[2].matchAll(/json:"([^",]*)[^"]*"/g)) if (f[1] && f[1] !== '-') fields.push(f[1])
    out.set(m[1], fields)
  }
  return out
}

/** tsInterfaces maps interface names to their fields, including inherited ones. */
export function tsInterfaces(src: string): Map<string, Set<string>> {
  const own = new Map<string, { fields: string[]; parents: string[] }>()
  for (const m of src.matchAll(/^export interface (\w+)(?:\s+extends\s+([\w\s,]+?))?\s*\{([\s\S]*?)^\}/gm)) {
    const fields = [...m[3].matchAll(/^ {2}(?:readonly\s+)?['"]?([\w.-]+)['"]?\??\s*:/gm)].map((f) => f[1])
    own.set(m[1], { fields, parents: (m[2] ?? '').split(',').map((s) => s.trim()).filter(Boolean) })
  }
  const out = new Map<string, Set<string>>()
  const resolve = (name: string, seen = new Set<string>()): Set<string> => {
    const e = own.get(name)
    if (!e || seen.has(name)) return new Set()
    seen.add(name)
    const all = new Set(e.fields)
    for (const p of e.parents) for (const f of resolve(p, seen)) all.add(f)
    return all
  }
  for (const name of own.keys()) out.set(name, resolve(name))
  return out
}

/** missing compares Go and TS and lists every gap as text. */
export function missing(go: string, ts: string, values: Record<string, Record<string, string>>): string[] {
  const gaps: string[] = []
  const groups: [string, Record<string, string>][] = [
    ['Method', values.Methods],
    ['Event', values.Events],
    ['Code', values.Codes],
    ['Phase', values.Phases],
    ['Status', values.Statuses],
    ['Behavior', values.Behaviors],
    ['WorkerTranscript', values.WorkerTranscriptReasons],
    ['Fork', values.ForkReasons],
    ['Notice', values.NoticeCodes],
  ]
  for (const [prefix, table] of groups) {
    const have = new Set(Object.values(table))
    for (const [name, value] of goConsts(go, prefix)) if (!have.has(value)) gaps.push(`${name} = "${value}"`)
  }
  const ifaces = tsInterfaces(ts)
  for (const [name, fields] of goStructs(go)) {
    const tsFields = ifaces.get(name)
    if (!tsFields) {
      gaps.push(`struct ${name}`)
      continue
    }
    for (const f of fields) if (!tsFields.has(f)) gaps.push(`${name}.${f}`)
  }
  return gaps
}

const tables = {
  Methods: wire.Methods,
  Events: wire.Events,
  Codes: wire.Codes,
  Phases: wire.Phases,
  Statuses: wire.Statuses,
  Behaviors: wire.Behaviors,
  WorkerTranscriptReasons: wire.WorkerTranscriptReasons,
  ForkReasons: wire.ForkReasons,
  NoticeCodes: wire.NoticeCodes,
} as unknown as Record<string, Record<string, string>>

describe('wire contract with the Go definitions', () => {
  const go = goSources()
  const ts = readFileSync(TYPES, 'utf8')

  it('parses the Go sources', () => {
    expect(goConsts(go, 'Method').size).toBeGreaterThan(30)
    expect(goStructs(go).get('Item')).toContain('toolName')
  })

  it('has every Go constant and JSON field in types.ts', () => {
    expect(missing(go, ts, tables)).toEqual([])
  })

  it('checks route fields on their own DTO, not a namesake on another DTO', () => {
    const broken = ts.replace(/(export interface OperationStatus \{[^}]+?)  routeId\?: string/, '$1')
    expect(missing(go, broken, tables)).toEqual(['OperationStatus.routeId'])
  })

  it('maps session.submit to SubmitParams and OperationStatus', () => {
    expectTypeOf<wire.MethodParams['session.submit']>().toEqualTypeOf<wire.SubmitParams>()
    expectTypeOf<wire.MethodResults['session.submit']>().toEqualTypeOf<wire.OperationStatus>()

    // vue-tsc also checks that a routed submission and its queued reply still fit.
    const input = {
      session: 'live', routeId: 'opaque', expectedSelectionVersion: 4, operationId: 'attempt', intent: 'next', text: 'example',
    } satisfies wire.MethodParams['session.submit']
    const result = {
      operationId: input.operationId, logicalId: 'logical', state: 'queued', seq: 2, routeId: input.routeId,
    } satisfies wire.MethodResults['session.submit']
    void result
  })

  it('protocol version matches', () => {
    const m = /\bVersion\s*=\s*(\d+)/.exec(go)
    expect(Number(m?.[1])).toBe(wire.PROTOCOL_VERSION)
  })

  it('detects a Go addition that types.ts lacks (self-check)', () => {
    const added =
      go +
      '\nconst (\n\tMethodFooBar = "foo.bar"\n\tCodeTooMany = "too_many"\n)\n' +
      'type Brand struct {\n\tName string `json:"name"`\n}\n'
    const withField = added.replace('type Item struct {', 'type Item struct {\n\tFancy string `json:"fancy,omitempty"`')
    expect(missing(withField, ts, tables)).toEqual(expect.arrayContaining(['MethodFooBar = "foo.bar"', 'CodeTooMany = "too_many"', 'struct Brand', 'Item.fancy']))
  })
})
