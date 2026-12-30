// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, expectTypeOf, it } from 'vitest'
import * as wire from '@/protocol/types'

/**
 * Web-side wire contract check: verifies exported constants and RPC payload
 * mappings against internal/proto/{proto,routes}.go and internal/view/*.go.
 * Full Go AST <-> web/src/protocol/types.generated.ts struct parity is
 * enforced by internal/proto/gen_ts_test.go (`go generate ./internal/proto`).
 */
const ROOT = join(process.cwd(), '..')

function goSources(): string {
  const view = join(ROOT, 'internal/view')
  const files = [
    join(ROOT, 'internal/proto/proto.go'),
    join(ROOT, 'internal/proto/routes.go'),
    ...readdirSync(view).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go')).map((f) => join(view, f)),
  ]
  return files.map((f) => readFileSync(f, 'utf8')).join('\n')
}

function goConsts(src: string, prefix: string): Record<string, string> {
  const out: Record<string, string> = {}
  const re = new RegExp('^\\s*' + prefix + '(\\w+)\\s+(?:\\w+\\s+)?=\\s*"([^"]*)"', 'gm')
  for (const m of src.matchAll(re)) out[m[1]] = m[2]
  return out
}

describe('wire contract with the Go definitions', () => {
  const go = goSources()

  it('matches all Go protocol constants and version', () => {
    const version = /\bVersion\s*=\s*(\d+)/.exec(go)
    expect(Number(version?.[1])).toBe(wire.PROTOCOL_VERSION)
    expect(wire.Methods).toEqual(goConsts(go, 'Method'))
    expect(wire.Events).toEqual(goConsts(go, 'Event'))
    expect(wire.Codes).toEqual(goConsts(go, 'Code'))
    expect(wire.Phases).toEqual(goConsts(go, 'Phase'))
    expect(wire.Statuses).toEqual(goConsts(go, 'Status'))
    expect(wire.ForkReasons).toEqual(goConsts(go, 'Fork'))
    expect(wire.HandoffReasons).toEqual(goConsts(go, 'Handoff'))
    expect(wire.NoticeCodes).toEqual(goConsts(go, 'Notice'))
  })

  it('removes dashboard subscriptions from RPC', () => {
    expect(Object.values(wire.Methods)).not.toContain('dashboard.subscribe')
    expect(Object.values(wire.Methods)).not.toContain('dashboard.unsubscribe')
    expect(Object.values(wire.Events)).not.toContain('dashboard.changed')
  })

  it('requires the preview receipt for grouped deletion', () => {
    expectTypeOf<wire.SessionsDeleteParams['deleteSubagents']>().toEqualTypeOf<string | undefined>()
    expectTypeOf<Extract<keyof wire.SessionsDeleteParams, 'keepSubagents'>>().toEqualTypeOf<never>()
  })

  it('exposes indexName, nativeName and title without name on SessionInfo and SessionSummary in RPC v17', () => {
    expect(wire.PROTOCOL_VERSION).toBe(17)
    type Naming = { indexName: string; nativeName: string; title: string }
    expectTypeOf<Pick<wire.SessionInfo, keyof Naming>>().toEqualTypeOf<Naming>()
    expectTypeOf<Pick<wire.SessionMeta, keyof Naming>>().toEqualTypeOf<Naming>()
    expectTypeOf<Pick<wire.SessionSummary, keyof Naming>>().toEqualTypeOf<Naming>()
    expectTypeOf<Extract<keyof wire.SessionInfo | keyof wire.SessionMeta | keyof wire.SessionSummary, 'name'>>().toEqualTypeOf<never>()
    expectTypeOf<wire.SessionSummary['firstMessage']>().toEqualTypeOf<string | undefined>()
    expectTypeOf<wire.SessionsRenameParams['name']>().toEqualTypeOf<string>()
    expectTypeOf<wire.SessionForked['name']>().toEqualTypeOf<string>()
  })

  it('removes plugin sidebar actions and exposes standalone quota footer and plugin summaries in RPC v17', () => {
    expect(Object.values(wire.Methods)).not.toContain('plugins.act')
    expect(Object.values(wire.Events)).not.toContain('plugins.sidebarChanged')
    expect(Object.values(wire.Events)).toContain('usage.footerChanged')
    expectTypeOf<wire.EventPayloads['usage.footerChanged']>().toEqualTypeOf<wire.UsageFooter>()
    expectTypeOf<wire.DaemonInfo['quotaFooter']>().toEqualTypeOf<wire.QuotaFooter | undefined>()
    expectTypeOf<wire.DaemonInfo['pluginSummaries']>().toEqualTypeOf<wire.PluginSummary[] | undefined>()
    expectTypeOf<wire.PluginsChanged['summaries']>().toEqualTypeOf<wire.PluginSummary[] | undefined>()
    expectTypeOf<Extract<keyof wire.DaemonInfo, 'pluginSidebar' | 'pluginFooter' | 'pluginWidgets'>>().toEqualTypeOf<never>()
    expectTypeOf<Extract<keyof wire.QuotaFooter, 'variant' | 'popover' | 'titleZh'>>().toEqualTypeOf<never>()
    expectTypeOf<Extract<keyof wire.PluginSummary, 'kind' | 'titleZh'>>().toEqualTypeOf<never>()
    expectTypeOf<Extract<keyof wire.DisplayAction, 'icon'>>().toEqualTypeOf<never>()
    expectTypeOf<Extract<keyof wire.DisplayRow, 'actions'>>().toEqualTypeOf<never>()
  })

  it('excludes daemon input queues', () => {
    expect(Object.values(wire.Methods)).not.toContain('session.cancelPending')
    expect(Object.values(wire.Methods)).not.toContain('session.resumePending')
    expectTypeOf<Extract<keyof wire.SubmitParams | keyof wire.OperationStatus, 'intent'>>().toEqualTypeOf<never>()
    expectTypeOf<Extract<keyof wire.SessionMeta, 'intents' | 'queuePaused' | 'queuedPreviews'>>().toEqualTypeOf<never>()
  })

  it('exposes delegation separately from fork ancestry in both session lists', () => {
    type Links = { parentLogicalId?: string; delegatedBy?: string }
    expectTypeOf<Pick<wire.SessionInfo, keyof Links>>().toEqualTypeOf<Links>()
    expectTypeOf<Pick<wire.SessionSummary, keyof Links>>().toEqualTypeOf<Links>()
  })

  it('exposes optional non-delivery proof on errors and receipts', () => {
    type Proof = { notDelivered?: boolean }
    expectTypeOf<Pick<wire.Error, 'notDelivered'>>().toEqualTypeOf<Proof>()
    expectTypeOf<Pick<wire.OperationStatus, 'notDelivered'>>().toEqualTypeOf<Proof>()
    for (const name of ['Error', 'OperationStatus']) {
      const fields = go.split(`type ${name} struct {`)[1]?.split('\n}')[0]
      expect(fields).toMatch(/\bNotDelivered\s+bool\s+`json:"notDelivered,omitempty"`/)
    }
  })

  it('maps session.submit and session.handoff RPC types', () => {
    expectTypeOf<wire.MethodParams['session.submit']>().toEqualTypeOf<wire.SubmitParams>()
    expectTypeOf<wire.MethodResults['session.submit']>().toEqualTypeOf<wire.OperationStatus>()
    expectTypeOf<wire.MethodParams['session.handoff']>().toEqualTypeOf<wire.SessionHandoffParams>()
    expectTypeOf<wire.MethodResults['session.handoff']>().toEqualTypeOf<wire.SessionHandoffResult>()
    expectTypeOf<keyof wire.EventPayloads>().toEqualTypeOf<wire.EventName>()

    const input = {
      session: 'live', routeId: 'opaque', operationId: 'attempt', text: 'example',
    } satisfies wire.MethodParams['session.submit']
    const result = {
      operationId: input.operationId, logicalId: 'logical', state: 'accepted', seq: 2, routeId: input.routeId,
    } satisfies wire.MethodResults['session.submit']
    void result
  })
})
