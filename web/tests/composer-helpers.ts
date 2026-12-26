import { expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import * as ext from '@/ext'
import { installFeatures } from '@/features'
import { resetAllTestStores } from '@/lib/testReset'
import { Methods } from '@/protocol/types'
import type { ModelRoute, SessionMeta, SubmitParams } from '@/protocol/types'
import * as prefs from '@/stores/prefs'
import * as routesStore from '@/stores/routes'
import { ui } from '@/stores/ui'
import { flush, info, loadPageStores, meta, resetTestPage, scriptedSockets, snapshot, startTestDaemon, trackRequests } from './helpers'
import * as actions from '@/features/composer/actions'
import Composer from '@/features/composer/Composer.vue'
import HeaderStatus from '@/features/composer/HeaderStatus.vue'
import { MAX_IMAGE_BYTES } from '@/features/composer/images'
import ModelControls from '@/features/composer/ModelControls.vue'
import * as state from '@/features/composer/state'

export { flush, info, meta, prefs, resetTestPage, routesStore, snapshot, startTestDaemon, ui, MAX_IMAGE_BYTES }

export const wrappers: VueWrapper[] = []

export function cleanupComposer() {
  while (wrappers.length) wrappers.pop()!.unmount()
  vi.useRealTimers()
}

// Fresh page singletons per test without reloading modules.
export async function setup(keepLocal = false, plugins?: string[]) {
  while (wrappers.length) wrappers.pop()!.unmount()
  resetAllTestStores(() => {
    if (!keepLocal) localStorage.clear()
    sessionStorage.clear()
  })
  const { connection, daemonStore, workspace, sessions: store } = await loadPageStores()
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  store.installSessionStore()
  installFeatures()
  const { sock } = scriptedSockets(connection.setSocketFactory)
  await startTestDaemon(connection, sock, plugins && { pluginCommands: plugins })
  await flush()
  const { pending, reply, fail } = trackRequests(sock)
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  if (!keepLocal) store.newDraft()
  return { connection, daemonStore, store, ext, state, actions, Composer, ModelControls, HeaderStatus, sock, reply, fail, pending }
}

export type Env = Awaited<ReturnType<typeof setup>>

export const firstRoute: ModelRoute = {
  routeId: 'r1', backendId: 'pi', backendName: 'Pi', provider: 'test', model: 'fixture-model',
  name: 'One', available: true, images: true, thinking: ['high', 'off', 'medium'],
}
export const secondRoute = { ...firstRoute, routeId: 'r2', model: 'fixture-second', name: 'Two' }
export const catalog = { routes: [firstRoute, secondRoute] }
export const routed = { logicalId: 'L', activeRoute: firstRoute.routeId }

export async function acceptSubmit(env: Env) {
  const params = env.pending(Methods.SessionSubmit)!.params as SubmitParams
  expect(params.operationId).toBeTruthy()
  await env.reply(Methods.SessionSubmit, { operationId: params.operationId, logicalId: routed.logicalId, state: 'accepted' })
  return params
}

export async function liveTab(env: Env, handle: string, over: Partial<SessionMeta> = {}) {
  const tab = env.store.openSession({ session: handle })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, [], over))
  env.store.activate(tab.id)
  return env.store.getTab(tab.id)!
}

export function click(selector: string) {
  const el = document.querySelector(selector) as HTMLElement | null
  if (!el) throw new Error('missing ' + selector)
  el.click()
}
export function slider() {
  return document.querySelector<HTMLInputElement>('[data-testid="thinking-levels"] input[type="range"]')!
}
export function slide(index: number, commit = true) {
  const input = slider()
  input.focus()
  input.value = String(index)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  if (commit) input.dispatchEvent(new Event('change', { bubbles: true }))
}
export function mountComposer(env: Env, tab: unknown) {
  const w = mount(env.Composer, { props: { tab: tab as never }, attachTo: document.body })
  wrappers.push(w)
  return w
}

export async function type(w: VueWrapper, text: string) {
  const ta = w.get('textarea')
  await ta.setValue(text)
  const el = ta.element as HTMLTextAreaElement
  el.setSelectionRange(text.length, text.length)
  await ta.trigger('keyup')
  await flush()
}
