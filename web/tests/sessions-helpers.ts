import { mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta } from '@/protocol/types'
import * as history from '@/stores/sessionHistory'
import { previews, previewKey } from '@/stores/modelPreviews'
import type { Tab } from '@/stores/sessions'
import * as ui from '@/stores/ui'
import RouteStatus from '@/features/composer/RouteStatus.vue'
import { type FakeSocket, bootTestPage, items, snapshot } from './helpers'

export const URL = 'ws://127.0.0.1:8765/ws'

export const route = {
  routeId: 'r', backendId: 'cx', backendName: 'Codex', provider: 'codex', model: 'm', name: 'M',
  available: true, images: true, thinking: ['low', 'high'], speeds: ['normal', 'fast'],
}
export const preview = { current: { id: route.model, provider: route.provider }, models: [], thinking: '', routes: [route] }
export const routedMeta = { logicalId: 'L', activeRoute: 'r' }

export async function setup(over: Record<string, unknown> = {}, keepStorage = false, live: unknown[] = []) {
  const { connection, sessions: store, sockets, sock, pending, reply, fail: failRequest } = await bootTestPage(over, { live, keepStorage })
  if (!keepStorage && !store.activeTab.value) store.newDraft()
  const fail = (method: string, code: string, reason = '', message = code) => failRequest(method, code, reason, message)
  return { connection, store, ui, sockets, sock, reply, fail, pending }
}

// These store tests submit against a catalog already loaded by the composer.
export async function declareModels(tab: Tab, routes: ModelRoute[] = [route]) {
  const current = { id: routes[0]?.model ?? '', provider: routes[0]?.provider }
  previews.value[previewKey(tab)] = { current, models: [], thinking: '', routes }
}

export async function routeSetup(meta: Partial<SessionMeta> = {}, { keepStorage = false, cached = true } = {}) {
  const env = await setup({}, keepStorage)
  const tab = env.store.openSession({ session: 'h', logicalId: 'L', cwd: '/p' })!
  await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { logicalId: 'L', activeRoute: 'r', ...meta }))
  const submitId = () => (env.pending(Methods.SessionSubmit)?.params as { operationId: string }).operationId
  if (cached) await declareModels(tab)
  const count = () => env.sock().methods().filter(m => m === Methods.SessionSubmit).length
  return { ...env, tab, submitId, count }
}

export async function mountRouteStatus(tab: Tab) {
  return mount(RouteStatus, { props: { tab } })
}

export async function historyTab(list = items('tail'), itemBase = 1, revision = 1) {
  const env = await setup()
  const tab = env.store.openSession({ session: 'h' })!
  await env.reply(Methods.SessionSubscribe, { ...snapshot('h', revision, list), itemBase })
  const patch = () => env.sock().event('session.patch', { session: 'h', revision: tab.snapshot!.revision + 1 })
  return { ...env, ...history, tab, patch }
}

export const unsubscribed = (sock: FakeSocket) =>
  sock.sent.filter((f) => f.method === Methods.SessionUnsubscribe).map((f) => (f.params as { session: string }).session)

/** view loads a saved, idle session and views it. */
export async function view(env: Awaited<ReturnType<typeof setup>>, handle: string, over: Record<string, unknown> = {}) {
  const logicalId = 'logical-' + handle
  const tab = env.store.openSession({ session: handle, logicalId })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, items('x'), { logicalId, file: '/s/' + handle + '.jsonl', ...over }))
  return env.store.getTab(tab.id)!
}
