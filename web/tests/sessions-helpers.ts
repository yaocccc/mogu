import { afterEach, beforeEach, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta } from '@/protocol/types'
import { bootTestPage, snapshot } from './helpers'
import type { Tab } from '@/stores/sessions'

// Page stores share a daemon URL. Discard their debounced writes between tests,
// but keep the same clock across every page (including reloads) in one test.
beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

export const URL = 'ws://127.0.0.1:8765/ws'

// Fresh store modules per test: the stores are page singletons.
export async function setup(over: Record<string, unknown> = {}, keepStorage = false, live: unknown[] = []) {
  const { connection, sessions: store, sockets, sock, pending, reply, fail: failRequest } = await bootTestPage(over, { live, keepStorage })
  if (!keepStorage && !store.activeTab.value) store.newDraft()
  const ui = await import('@/stores/ui')
  const fail = (method: string, code: string, reason = '', message = code) => failRequest(method, code, reason, message)
  return { connection, store, ui, sockets, sock, reply, fail, pending }
}

export const route = { routeId: 'r', backendId: 'cx', backendName: 'Codex', provider: 'codex', model: 'm', name: 'M', available: true, images: true, thinking: ['low', 'high'], speeds: ['normal', 'fast'] }
export const preview = { current: { id: route.model, provider: route.provider }, models: [], thinking: '', routes: [route] }
export const routedMeta = { logicalId: 'L', activeRoute: 'r' }

// These store tests submit against a catalog already loaded by the composer.
export async function declareModels(tab: Tab, routes: ModelRoute[] = [route]) {
  const { previews, previewKey } = await import('@/stores/modelPreviews')
  const current = { id: routes[0]?.model ?? '', provider: routes[0]?.provider }
  previews.value[previewKey(tab)] = { current, models: [], thinking: '', routes }
}

export async function routeSetup(meta: Partial<SessionMeta> = {}, { keepStorage = false, cached = true } = {}) {
  const env = await setup({},keepStorage)
  const tab = env.store.openSession({session:'h',logicalId:'L',cwd:'/p'})!
  await env.reply(Methods.SessionSubscribe, snapshot('h',1,[],{logicalId:'L', activeRoute:'r', ...meta}))
  const submitId = () => (env.pending(Methods.SessionSubmit)?.params as {operationId:string}).operationId
  if (cached) await declareModels(tab)
  const count = () => env.sock().methods().filter(m=>m===Methods.SessionSubmit).length
  return {...env,tab,submitId,count}
}

export async function mountRouteStatus(tab: Tab) {
  const {mount} = await import('@vue/test-utils')
  const {default:Status} = await import('@/features/composer/RouteStatus.vue')
  return mount(Status,{props:{tab}})
}
