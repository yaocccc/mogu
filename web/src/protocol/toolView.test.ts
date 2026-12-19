import { expect, expectTypeOf, test } from 'vitest'
import { FeatureToolViews, Methods } from './types'
import type { DisplayOpen, MethodParams, MethodResults, PluginView, ToolViewParams, ToolViewResult } from './types'

test('session.toolView requires the observed epoch and only optionally offers a recording', () => {
  expect(FeatureToolViews).toBe('toolViewsV1')
  expect(Methods.SessionToolView).toBe('session.toolView')
  expectTypeOf<MethodParams['session.toolView']>().toEqualTypeOf<ToolViewParams>()
  expectTypeOf<ToolViewParams>().toEqualTypeOf<{
    session: string
    bindingEpoch: number
    item: string
    target: string
  }>()
  expectTypeOf<MethodResults['session.toolView']>().toEqualTypeOf<ToolViewResult>()
  expectTypeOf<ToolViewResult>().toEqualTypeOf<{ open: PluginView; transcript?: DisplayOpen }>()
})
