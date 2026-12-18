import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, expectTypeOf, it } from 'vitest'
import * as wire from '@/protocol/types'

/**
 * Contract test: reads the Go wire definitions (read-only) and fails when a
 * method, event, error code, reason or JSON field exists there but not in
 * src/protocol/types.ts, when an interface there has a field that its Go
 * struct lacks, or when a field's type or optionality there is not the image
 * of its Go definition. Run after every protocol change on the Go side.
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

/** Fields maps JSON field names to the declared type and whether the field may be absent. */
type Fields = Map<string, { type: string; optional: boolean }>

/**
 * goStructs maps exported struct names to their JSON fields, those of
 * embedded structs included. optional is omitempty or omitzero. It throws on
 * a struct, field, tag option or field type it cannot read, so that nothing
 * is skipped silently.
 */
export function goStructs(src: string): Map<string, Fields> {
  const code = src.replace(/\/\/.*$/gm, '')
  const scalars = new Set([...code.matchAll(/^type (\w+) (?:string|bool|u?int\d*|float\d+)\s*$/gm)].map((m) => m[1]))
  const own = new Map<string, { fields: Fields; embedded: string[] }>()
  for (const m of code.matchAll(/^type (\w+) struct \{[ \t]*\n([\s\S]*?)^\}/gm)) {
    const fields: Fields = new Map()
    const embedded: string[] = []
    for (const raw of m[2].split('\n')) {
      const line = raw.trim()
      const f = /^[A-Z]\w*\s+(\S+)\s+`json:"([^",]+)((?:,\w+)*)"`$/.exec(line)
      const e = /^(?:\w+\.)?([A-Z]\w*)$/.exec(line)
      if (f?.[2] === '-') continue
      // Any other option, such as string, changes what is written.
      if (f && /^(,omitempty|,omitzero)*$/.test(f[3])) fields.set(f[2], { type: f[1], optional: f[3] !== '' })
      else if (e) embedded.push(e[1])
      else if (f || (line && !/^[a-z]\w*(,\s*[a-z]\w*)*\s+\S+$/.test(line))) throw new Error(`cannot read Go field in ${m[1]}: ${line}`)
    }
    own.set(m[1], { fields, embedded })
  }
  // Grouped, generic, anonymous and one-line struct types are not read above.
  const structs = code.match(/\bstruct\s*\{/g)?.length ?? 0
  if (structs !== own.size) throw new Error(`read ${own.size} of ${structs} Go structs: write each as "type Name struct {" with one field per line`)
  for (const [name, s] of own) {
    for (const [json, f] of s.fields) {
      const elem = f.type.replace(/^(\*|\[\w*\]|map\[string\])+/, '')
      const local = elem.replace(/^\w+\./, '')
      if (!/^(string|bool|byte|u?int\d*|float\d+|json\.RawMessage|time\.Time)$/.test(elem) && !own.has(local) && !scalars.has(local)) throw new Error(`cannot read Go type ${f.type} of ${name}.${json}`)
    }
  }
  const all = (name: string): Fields => {
    const s = own.get(name)
    if (!s) throw new Error(`cannot read embedded Go struct ${name}`)
    return new Map([...s.embedded.flatMap((e) => [...all(e)]), ...s.fields])
  }
  return new Map([...own.keys()].filter((name) => /^[A-Z]/.test(name)).map((name) => [name, all(name)]))
}

/**
 * tsInterfaces maps interface names to their fields, inherited ones
 * included. It throws on a member that is not one field on one line.
 */
export function tsInterfaces(src: string): Map<string, Fields> {
  const decl = new Map<string, { own: Fields; parents: string[] }>()
  for (const m of src.matchAll(/^export interface (\w+)(?:\s+extends\s+([\w\s,]+?))?\s*\{([\s\S]*?)^\}/gm)) {
    const own: Fields = new Map()
    let comment = false
    for (const raw of m[3].split('\n')) {
      const opens = !comment && raw.trim().startsWith('/*')
      if (comment || opens) {
        comment = !raw.includes('*/')
        continue
      }
      const line = raw.replace(/\s*\/\/.*$/, '')
      if (!line.trim()) continue
      const f = /^ {2}(?:readonly\s+)?['"]?([\w.-]+)['"]?(\?)?\s*:\s*(.*\S)$/.exec(line)
      if (!f) throw new Error(`cannot read types.ts member in ${m[1]}, write one field per line: ${raw.trim()}`)
      own.set(f[1], { type: f[3], optional: !!f[2] })
    }
    decl.set(m[1], { own, parents: (m[2] ?? '').split(',').map((s) => s.trim()).filter(Boolean) })
  }
  const all = (name: string, seen = new Set<string>()): Fields => {
    const e = decl.get(name)
    if (!e || seen.has(name)) return new Map()
    seen.add(name)
    return new Map([...e.parents.flatMap((p) => [...all(p, seen)]), ...e.own])
  }
  return new Map([...decl.keys()].map((name) => [name, all(name)]))
}

/** tsType is the TypeScript image of a Go field type as encoding/json writes it. */
export function tsType(go: string): string {
  let m: RegExpExecArray | null
  if (go.startsWith('*')) return tsType(go.slice(1))
  if (go === '[]byte') return 'string' // base64
  if (go.startsWith('[]')) return tsType(go.slice(2)) + '[]'
  // [2]T is a pair; a named length is too long to spell out.
  if ((m = /^\[(\w+)\](.+)$/.exec(go))) return /^\d+$/.test(m[1]) ? `[${Array(Number(m[1])).fill(tsType(m[2])).join(', ')}]` : tsType(m[2]) + '[]'
  if ((m = /^map\[string\](.+)$/.exec(go))) return `Record<string, ${tsType(m[1])}>`
  if (go === 'string' || go === 'time.Time') return 'string'
  if (go === 'bool') return 'boolean'
  if (/^(u?int\d*|float\d+)$/.test(go)) return 'number'
  if (go === 'json.RawMessage') return 'JSONValue'
  return go.replace(/^\w+\./, '')
}

/**
 * differing lists every field of types.ts whose optionality or type is not
 * the image of its Go definition, and every field an interface has, declared
 * or inherited, that its Go struct lacks. Missing structs and fields are left
 * to missing().
 */
export function differing(go: string, ts: string): string[] {
  const out: string[] = []
  const ifaces = tsInterfaces(ts)
  for (const [name, fields] of goStructs(go)) {
    const iface = ifaces.get(name)
    if (!iface) continue
    for (const [json, want] of fields) {
      const have = iface.get(json)
      if (!have) continue
      if (have.optional !== want.optional) out.push(`${name}.${json}: ${want.optional ? 'omitted when empty' : 'always present'} in Go, ${have.optional ? 'optional' : 'required'} in types.ts`)
      let type = have.type
      // Go writes a nil pointer, slice or map as null unless the field is omitted.
      if (!want.optional && /^(\*|\[\]|map\[)/.test(want.type)) type = type.replace(/ \| null$/, '')
      // A union of string literals narrows a Go string.
      const narrowed = tsType(want.type) === 'string' && type.split(' | ').every((part) => part === 'string' || /^'[^']*'$/.test(part))
      if (!narrowed && type !== tsType(want.type)) out.push(`${name}.${json}: Go ${want.type}, types.ts ${have.type}`)
    }
    for (const json of iface.keys()) if (!fields.has(json)) out.push(`${name}.${json}: not in Go`)
  }
  return out
}

// Deliberate differences, each with its reason. The test compares the whole
// list: fix types.ts or record the difference here, and remove an entry once
// it no longer applies.
const DIFFERENCES = [
  // Requests name a session by file or by logical ID; the daemon reads an absent file as empty.
  'SessionOpenParams.file: always present in Go, optional in types.ts',
  'SessionsDeleteParams.file: always present in Go, optional in types.ts',
  'SessionsRenameParams.file: always present in Go, optional in types.ts',
  // Daemons that do not page the list send no total.
  'SessionsListResult.total: always present in Go, optional in types.ts',
  // Narrowed to the Behavior* constants.
  'PromptParams.behavior: Go string, types.ts Behavior',
  // Legacy field that the daemon rejects: a client must never send it.
  'DialogResponse.trustSession: Go bool, types.ts never',
]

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
    const iface = ifaces.get(name)
    if (!iface) {
      gaps.push(`struct ${name}`)
      continue
    }
    for (const f of fields.keys()) if (!iface.has(f)) gaps.push(`${name}.${f}`)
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
    expect(goStructs(go).get('Item')?.get('toolName')).toEqual({ type: 'string', optional: true })
  })

  it('has every Go constant and JSON field in types.ts', () => {
    expect(missing(go, ts, tables)).toEqual([])
  })

  it('gives every field of types.ts the type and optionality of its Go definition', () => {
    expect(differing(go, ts).sort()).toEqual([...DIFFERENCES].sort())
  })

  // A small contract that agrees: each self-check below breaks one thing in it.
  const g = [
    'type Phase string',
    '// A struct { in a comment is not a declaration.',
    'type Base struct {',
    '\tID string `json:"id"` // inherited by Row',
    '}',
    'type Row struct {',
    '\tBase',
    '\tCount  *uint64         `json:"count,omitempty"`',
    '\tTags   []string        `json:"tags"`',
    '\tKind   string          `json:"kind"`',
    '\tPhase  Phase           `json:"phase"`',
    '\tRaw    json.RawMessage `json:"raw,omitzero"`',
    '\tPairs  [][2]uint64     `json:"pairs"`',
    '\tHidden string          `json:"-"`',
    '\tcached, dirty bool',
    '}',
    'type scratch struct {',
    '\tHits int `json:"hits"`',
    '}',
  ].join('\n')
  const t = [
    'export interface Base {',
    '  id: string',
    '}',
    'export interface Extra {',
    '  more?: string',
    '}',
    'export interface Row extends Base {',
    '  /**',
    '   * count: prose in a comment is not a field',
    '   */',
    '  count?: number',
    '  tags: string[] | null',
    "  kind: 'a' | 'b' // narrowed",
    '  phase: Phase',
    '  raw?: JSONValue',
    '  pairs: [number, number][]',
    '}',
  ].join('\n')

  it('reports each kind of field difference (self-check)', () => {
    expect(differing(g, t)).toEqual([])
    expect(missing(g, t, tables)).toEqual([])
    expect(differing(g, t.replace('count?: number', 'count: number'))).toEqual(['Row.count: omitted when empty in Go, required in types.ts'])
    expect(differing(g, t.replace('tags: string[] | null', 'tags?: string[]'))).toEqual(['Row.tags: always present in Go, optional in types.ts'])
    expect(differing(g, t.replace('count?: number', 'count?: number | null'))).toEqual(['Row.count: Go *uint64, types.ts number | null'])
    expect(differing(g, t.replace("'a' | 'b'", "'a' | 1"))).toEqual(["Row.kind: Go string, types.ts 'a' | 1"])
    expect(differing(g, t.replace('[number, number][]', 'number[]'))).toEqual(['Row.pairs: Go [][2]uint64, types.ts number[]'])
    expect(differing(g, t.replace('phase: Phase', 'phase: string'))).toEqual(['Row.phase: Go Phase, types.ts string'])
    expect(differing(g, t.replace('  raw?', '  gone?: string\n  raw?'))).toEqual(['Row.gone: not in Go'])
    expect(differing(g, t.replace('extends Base', 'extends Base, Extra'))).toEqual(['Row.more: not in Go'])
    expect(differing(g, t.replace('id: string', 'id: number'))).toEqual(['Base.id: Go string, types.ts number', 'Row.id: Go string, types.ts number'])
    expect(missing(g, t.replace('  id: string\n', ''), tables)).toEqual(['Base.id', 'Row.id'])
  })

  it('refuses a declaration it cannot read instead of skipping it (self-check)', () => {
    expect(() => goStructs(g.replace(' `json:"kind"`', ''))).toThrow('cannot read Go field in Row: Kind   string')
    expect(() => goStructs(g.replace('json:"count,omitempty"', 'json:"count,omitempty,string"'))).toThrow('cannot read Go field in Row: Count')
    expect(() => goStructs(g.replace('\tBase\n', '\tsync.Mutex\n'))).toThrow('cannot read embedded Go struct Mutex')
    expect(() => goStructs(g.replace('Kind   string', 'Kind   other.Kind'))).toThrow('cannot read Go type other.Kind of Row.kind')
    expect(() => goStructs(g.replace('Tags   []string', 'Tags   Labels') + '\ntype Labels []string')).toThrow('cannot read Go type Labels of Row.tags')
    expect(() => goStructs(g + '\ntype (\n\tGrouped struct {\n\t\tID string `json:"id"`\n\t}\n)')).toThrow('read 3 of 4 Go structs')
    expect(() => goStructs(g + '\ntype Tiny struct{ ID string `json:"id"` }')).toThrow('read 3 of 4 Go structs')
    expect(() => tsInterfaces(t.replace('count?: number', 'count?: number\n    | string'))).toThrow('cannot read types.ts member in Row')
    expect(() => tsInterfaces(t.replace('  raw?', '    ghost?: string\n  raw?'))).toThrow('cannot read types.ts member in Row')
    expect(() => tsInterfaces(t.replace('  raw?', '  [key: string]: unknown\n  raw?'))).toThrow('cannot read types.ts member in Row')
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
